#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# Validate install-time exports against authored values before AICR removes them.
set -euo pipefail
fail() { printf 'NVKR-E-INVALID-CATALOG: %s\n' "$*" >&2; exit 16; }
[[ $# -eq 3 ]] || fail 'usage: check-management-dynamic-paths.sh CONFIG DATA RESOLVED_RECIPE'
for tool in jq yq; do
  command -v "$tool" >/dev/null || fail "required tool is missing: $tool"
done
case "$(yq --version)" in
  *mikefarah/yq*'version v4.'*) ;;
  *) fail 'Mike Farah yq v4 is required' ;;
esac
scratch=$(mktemp -d "${TMPDIR:-/tmp}/nvkr-management-dynamic.XXXXXXXX")
yq -o=json -I=0 '.' "$1" > "$scratch/config.json" || fail 'cannot parse config'
yq -o=json -I=0 '.' "$3" > "$scratch/recipe.json" || fail 'cannot parse resolved recipe'
jq -se 'length == 1 and (.[0].spec.bundle.deployment.dynamic // [] |
  type == "array" and all(.[]; type == "string" and
    test("^[a-z][a-z0-9-]*:[A-Za-z0-9_-]+(\\.[A-Za-z0-9_-]+)*$")) and
  length == (unique | length))' "$scratch/config.json" >/dev/null || fail 'invalid or duplicate dynamic path'
jq -se 'length == 1 and (.[0].componentRefs | type == "array" and
  (map(.name) | length == (unique | length)))' "$scratch/recipe.json" >/dev/null || fail 'invalid resolved components'
jq -r '.spec.bundle.deployment.dynamic // [] | .[]' "$scratch/config.json" > "$scratch/paths"
while IFS= read -r declaration; do
  component=${declaration%%:*}
  value_path=${declaration#*:}
  values_file=$(jq -er --arg component "$component" '
    [.componentRefs[] | select(.name == $component)] |
    if length == 1 and (.[0].valuesFile | type == "string") then .[0].valuesFile
    else error("dynamic component must select one values file") end
  ' "$scratch/recipe.json") || fail "dynamic component is not selected: $component"
  case "$values_file" in
    components/*.yaml) ;;
    *) fail "dynamic component has an unsupported values path: $component" ;;
  esac
  case "/$values_file/" in
    */../*|*/./*|*//*) fail 'unsafe values path' ;;
  esac
  if ! yq -o=json -I=0 '.' "$2/$values_file" | jq -se --arg path "$value_path" '
    length == 1 and (.[0] | any(paths; . == ($path | split("."))))
  ' >/dev/null; then
    fail "dynamic path does not exist in authored values: $declaration"
  fi
done < "$scratch/paths"
