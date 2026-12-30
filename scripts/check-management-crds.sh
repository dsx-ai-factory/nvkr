#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# Check the combined chart renders before attesting retained CRD ownership.
# Chart-specific checks own retention settings and the expected CRD names.
set -euo pipefail
fail() { printf 'NVKR-E-INVALID-CATALOG: %s\n' "$*" >&2; exit 16; }
[[ $# -gt 0 ]] || fail 'usage: check-management-crds.sh RENDERED_YAML...'
for tool in jq yq; do
  command -v "$tool" >/dev/null || fail "required tool is missing: $tool"
done
case "$(yq --version)" in
  *mikefarah/yq*'version v4.'*) ;;
  *) fail 'Mike Farah yq v4 is required' ;;
esac
scratch=$(mktemp -d "${TMPDIR:-/tmp}/nvkr-management-crds.XXXXXXXX")
# Keep only CRD identities and conversion strategies; do not retain Secrets.
for rendered in "$@"; do
  if ! yq -o=json -I=0 '.' "$rendered" | jq -se '
    if length == 0 or all(.[]; . == null) then error("empty Helm render") else . end |
    if any(.[] | select(. != null);
      type != "object" or (.apiVersion | type != "string") or (.kind | type != "string"))
    then error("rendered document is not a Kubernetes resource") else . end |
    if any(.[]; .kind == "List") then error("Kubernetes Lists are unsupported") else . end |
    [.[] | select(.kind == "CustomResourceDefinition") |
      {name: .metadata.name, apiVersion: .apiVersion,
       conversion: (.spec.conversion.strategy // "None")}] |
    if all(.[]; .apiVersion == "apiextensions.k8s.io/v1" and
      (.name | type == "string" and length > 0) and .conversion == "None")
    then . else error("invalid CRD identity or conversion strategy") end
  ' >> "$scratch/crds.json"; then
    fail "invalid CRD ownership render: $rendered"
  fi
done
jq -se 'add | map(.name) | length == (unique | length)' "$scratch/crds.json" >/dev/null ||
  fail 'CRD ownership conflict across rendered charts'
