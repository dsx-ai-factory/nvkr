#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# Compare Helm-rendered image fields with a previously AICR-validated inventory.
# This is a catalog diagnostic, not publisher authentication or install evidence.
set -euo pipefail

fail() { printf 'NVKR-E-INVALID-CATALOG: %s\n' "$*" >&2; exit 16; }
temporal_exception=false
if [[ ${1:-} == --allow-temporal-0.74.0-tags ]]; then
  temporal_exception=true
  shift
fi
[[ $# -ge 2 ]] || fail 'usage: check-management-rendered-images.sh [--allow-temporal-0.74.0-tags] INVENTORY RENDERED_YAML...'
for tool in jq yq; do
  command -v "$tool" >/dev/null || fail "required tool is missing: $tool"
done
case "$(yq --version)" in
  *mikefarah/yq*'version v4.'*) ;;
  *) fail 'Mike Farah yq v4 is required' ;;
esac

# Retain only the parsed inventory in a private scratch directory. Do not copy or
# log rendered Secret objects. The caller owns its rendered manifest files.
scratch=$(mktemp -d "${TMPDIR:-/tmp}/nvkr-management-images.XXXXXXXX")
yq -o=json -I=0 '.' "$1" > "$scratch/inventory.json" || fail 'cannot parse inventory'
shift
jq -se '
  length == 1 and
  (.[0] | .apiVersion == "aicr.run/v1beta1" and .kind == "ArtifactInventory" and
    (.artifacts | type == "array") and
    all(.artifacts[]; .type == "chart" or .type == "image") and
    ([.artifacts[].name] | length == (unique | length)) and
    all(.artifacts[] | select(.type == "image");
      (.name | type == "string" and length > 0) and
      (.reference | type == "string" and test("^oci://[^/@]+/[^@ :]+$")) and
      (.manifestDigest | type == "string" and test("^sha256:[0-9a-f]{64}$")) and
      (has("platform") | not)))
' "$scratch/inventory.json" >/dev/null || fail 'inventory must supply unique image-index identities'

# Temporary product exception: https://github.com/dsx-ai-factory/nvkr/issues/644.
# Require the exact chart archive, not just an opt-in or a matching version string.
if [[ $temporal_exception == true ]]; then
  jq -e 'any(.artifacts[];
    .name == "temporal" and .type == "chart" and .version == "0.74.0" and
    .archiveDigest == "sha256:14a8efe1cc92c91befac151db91f20f9a13962788e9d710c86655add6d966d37")' \
    "$scratch/inventory.json" >/dev/null || fail 'Temporal exception requires the pinned temporal 0.74.0 chart archive'
fi

for rendered in "$@"; do
  # Walk image fields in pod templates, init containers and operator resources.
  # CRD schemas describe image properties; they do not instantiate containers.
  # Shell snippets and arbitrary strings inside ConfigMaps are not Kubernetes
  # image fields; the chart-specific checks must account for those separately.
  if ! yq -o=json -I=0 '.' "$rendered" | jq -se --argjson temporalException "$temporal_exception" --slurpfile inventory "$scratch/inventory.json" '
    ($inventory[0].artifacts | map(select(.type == "image") |
      (.reference | ltrimstr("oci://")) + "@" + .manifestDigest) | unique) as $allowed |
    if length == 0 or all(.[]; . == null) then error("empty Helm render") else . end |
    if any(.[] | select(. != null);
      type != "object" or (.apiVersion | type != "string") or (.kind | type != "string"))
    then error("rendered document is not a Kubernetes resource") else . end |
    [.[] | select(. != null and .kind != "Secret" and .kind != "CustomResourceDefinition" and .kind != "ConfigMap") |
      (if $temporalException and .metadata.labels["helm.sh/chart"] == "temporal-0.74.0"
       then ["temporalio/server:1.30.3", "temporalio/admin-tools:1.30.3", "temporalio/ui:2.48.1"]
       else [] end) as $exceptions |
      .. | objects |
      ((if has("image") then .image else empty end),
       (.args? // empty | arrays | .[] | strings |
        select(startswith("--acme-http01-solver-image=")) |
        ltrimstr("--acme-http01-solver-image="))) |
      select(. as $image | $exceptions | index($image) | not)] |
    if any(.[]; type != "string") then error("non-string rendered image field") else . end |
    # A tag alongside a digest does not select different image bytes. Strip
    # only a syntactically valid tag immediately before the digest separator;
    # registry ports and repository names remain part of the exact comparison.
    map(sub(":[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}@sha256:"; "@sha256:")) |
    unique |
    map(select(. as $image | $allowed | index($image) | not)) as $unbound |
    if ($unbound | length) == 0 then true
    else error("rendered image fields are not inventory-bound (" + ($unbound | length | tostring) + " distinct values)")
    end
  ' >/dev/null; then
    fail "rendered-image coverage failed: $rendered"
  fi
done
