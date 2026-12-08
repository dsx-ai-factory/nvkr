#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# AICR composes inventory versions over catalog defaults. This catalog requires
# the exact versions whose values interfaces and Helm renders were checked.
set -euo pipefail
fail() { printf 'NVKR-E-INVALID-CATALOG: %s\n' "$*" >&2; exit 16; }
[[ $# -eq 2 ]] || fail 'usage: check-management-chart-versions.sh DATA INVENTORY'
for tool in jq yq; do
  command -v "$tool" >/dev/null || fail "required tool is missing: $tool"
done
case "$(yq --version)" in
  *mikefarah/yq*'version v4.'*) ;;
  *) fail 'Mike Farah yq v4 is required' ;;
esac
scratch=$(mktemp -d "${TMPDIR:-/tmp}/nvkr-management-versions.XXXXXXXX")
yq -o=json -I=0 '.' "$1/registry.yaml" > "$scratch/registry.json" || fail 'cannot parse component registry'
yq -o=json -I=0 '.' "$1/artifacts/bindings.yaml" > "$scratch/bindings.json" || fail 'cannot parse bindings'
yq -o=json -I=0 '.' "$2" > "$scratch/inventory.json" || fail 'cannot parse inventory'
if ! jq -ne --slurpfile registry "$scratch/registry.json" \
  --slurpfile bindings "$scratch/bindings.json" --slurpfile inventory "$scratch/inventory.json" '
  if ([$registry, $bindings, $inventory] | all(.[]; length == 1)) then .
  else error("expected single documents") end |
  ($registry[0].components | map({key: .name, value: .helm.defaultVersion}) | from_entries) as $versions |
  all($inventory[0].artifacts[] | select(.type == "chart");
    . as $artifact | $bindings[0].charts[$artifact.name].component as $component |
    ($component | type == "string") and
    ($versions[$component] | type == "string" and length > 0) and
    $artifact.version == $versions[$component])
' >/dev/null; then
  fail 'inventory chart version differs from the checked catalog version'
fi
shopt -s nullglob
overlays=("$1"/overlays/*.yaml "$1"/mixins/*.yaml)
[[ ${#overlays[@]} -gt 0 ]] || fail 'catalog has no overlays or mixins'
for overlay in "${overlays[@]}"; do
  if ! yq -o=json -I=0 '.' "$overlay" | jq -se --slurpfile registry "$scratch/registry.json" '
    ($registry[0].components | map({key: .name, value: .helm.defaultVersion}) | from_entries) as $versions |
    length == 1 and all(.[0].spec.componentRefs[]? | select(.type == "Helm" or has("version"));
      (.version | type == "string" and length > 0) and .version == $versions[.name])
  ' >/dev/null; then
    fail "overlay must use the exact checked chart version: $overlay"
  fi
done
