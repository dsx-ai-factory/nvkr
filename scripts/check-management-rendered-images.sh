#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# Compare Helm-rendered image fields with a previously AICR-validated inventory.
# This is a catalog diagnostic, not publisher authentication or install evidence.
set -euo pipefail

fail() { printf 'NVKR-E-INVALID-CATALOG: %s\n' "$*" >&2; exit 16; }
[[ $# -ge 2 ]] || fail 'usage: check-management-rendered-images.sh INVENTORY RENDERED_YAML...'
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

for rendered in "$@"; do
  # Walk image fields in pod templates, init containers and operator resources.
  # Shell snippets and arbitrary strings inside ConfigMaps are not Kubernetes
  # image fields; the chart-specific checks must account for those separately.
  if ! yq -o=json -I=0 '.' "$rendered" | jq -se --slurpfile inventory "$scratch/inventory.json" '
    ($inventory[0].artifacts | map(select(.type == "image") |
      (.reference | ltrimstr("oci://")) + "@" + .manifestDigest) | unique) as $allowed |
    if length == 0 or all(.[]; . == null) then error("empty Helm render") else . end |
    if any(.[] | select(. != null);
      type != "object" or (.apiVersion | type != "string") or (.kind | type != "string"))
    then error("rendered document is not a Kubernetes resource") else . end |
    [.[] | select(. != null and .kind != "Secret") | .. | objects | select(has("image")) | .image] |
    if any(.[]; type != "string") then error("non-string rendered image field") else . end |
    unique |
    map(select(. as $image | $allowed | index($image) | not)) as $unbound |
    if ($unbound | length) == 0 then true
    else error("rendered image fields are not inventory-bound (" + ($unbound | length | tostring) + " distinct values)")
    end
  ' >/dev/null; then
    fail "rendered-image coverage failed: $rendered"
  fi
done
