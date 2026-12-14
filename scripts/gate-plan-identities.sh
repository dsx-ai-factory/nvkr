#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# Compare frozen Plans, never execute the baseline's code or consult its index.
set -euo pipefail
fail() { printf 'NVKR-E-PIPELINE-DRIFT: Plan identity report: %s\n' "$*" >&2; exit 1; }
[ "$#" -eq 1 ] || fail 'expected the event base SHA (empty when unavailable)'
base=$1
if [ -n "$base" ]; then
  [[ "$base" =~ ^[0-9a-f]{40}$ ]] || fail 'invalid event base SHA'
fi
root=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd -P)
if command -v timeout >/dev/null; then timer=timeout
elif command -v gtimeout >/dev/null; then timer=gtimeout
else fail 'timeout or gtimeout is required'; fi
scratch=$(mktemp -d "${RUNNER_TEMP:-${TMPDIR:-/tmp}}/nvkr-plan-identities.XXXXXX")
before_root=$scratch/before
mkdir "$before_root"
before='[]'
baseline_unavailable=''
if [ -n "$base" ] && [ "$base" != 0000000000000000000000000000000000000000 ]; then
  if ! git -C "$root" cat-file -e "$base^{commit}" 2>/dev/null; then
    "$timer" --kill-after=10s 120 git -C "$root" -c credential.helper= fetch --no-tags --depth=1 origin "$base" || fail 'cannot fetch event base'
  fi
  if git -C "$root" cat-file -e "$base:inputs/policies/maintained-generation.json" 2>/dev/null; then
    git -C "$root" archive "$base" .github inputs/policies/maintained-generation.json |
      tar -xf - -C "$before_root" || fail 'cannot read event base snapshot'
  else
    baseline_unavailable='unavailable (baseline predates inventory)'
  fi
else
  base='unavailable (event has no baseline)'
  baseline_unavailable='unavailable (no baseline)'
fi
bundle_names() {
  jq -sce '
    if length == 1 and (.[0] | type == "array" and length > 0 and length <= 64 and
      all(.[]; .bundle | type == "string" and test("^nvkr-[a-z0-9-]+\\z")))
    then .[0] | map(.bundle) | if . == (sort | unique) then . else error("unordered or duplicate bundles") end
    else error("invalid maintained bundle inventory") end
  ' "$1/inputs/policies/maintained-generation.json"
}
after=$(bundle_names "$root") || fail 'invalid current inventory'
if [ -z "$baseline_unavailable" ]; then
  before=$(bundle_names "$before_root") || fail 'invalid baseline inventory'
fi
bundles=$(jq -nr --argjson before "$before" --argjson after "$after" '$before + $after | unique[]')
identity() {
  "$timer" --kill-after=10s 60 "$root/bin/nvkr-exec" run graph --plan "$1/.github/$2/plan.json" --view artifacts --format json |
    jq -ser 'if length == 1 and .[0].authority == "description-only" then .[0].planDigest |
      select(type == "string" and test("^sha256:[0-9a-f]{64}\\z")) else error("invalid Plan identity view") end'
}
head=$(git -C "$root" rev-parse HEAD)
printf '## Maintained Plan identities\n\nBefore commit: `%s`\n\nChecked-out commit: `%s`\n\n' "$base" "$head"
printf 'The checked-out commit may be a synthetic pull-request or merge-group commit.\n\n'
printf 'Digests are recomputed by the current reader. Unreadable Plans are unavailable, never unchanged.\n\n'
printf 'This report is informational and does not change the generated-file drift verdict.\n\n'
printf '| Bundle | Before | After |\n|---|---|---|\n'
status=0
while IFS= read -r bundle; do
  old='not maintained'
  new='not maintained'
  if [ -n "$baseline_unavailable" ]; then
    old=$baseline_unavailable
  elif jq -e --arg name "$bundle" 'index($name) != null' <<<"$before" >/dev/null; then
    if ! old=$(identity "$before_root" "$bundle"); then old='unavailable (read failed)'; fi
  fi
  if jq -e --arg name "$bundle" 'index($name) != null' <<<"$after" >/dev/null; then
    if ! new=$(identity "$root" "$bundle"); then new='unavailable (read failed)'; status=1; fi
  fi
  printf '| `%s` | `%s` | `%s` |\n' "$bundle" "$old" "$new"
done <<<"$bundles"
[ "$status" -eq 0 ] || fail 'one or more Plans could not be read'
