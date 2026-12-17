#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail

# Use the PR merge result, not the fork tip: it includes the base's changes.
# For a local check compare the working copy with HEAD or an explicit base.
base=${1:-HEAD}
gate=.github/workflows/merge-gate.yaml
fail() {
  echo "::error file=$gate::[NVKR-E-GATE-UNMET] $1" >&2
  exit 1
}

# A new branch has no previous commit. Apply the configured ceiling there
# and on manual dispatch. Never substitute HEAD for a missing event base.
if [[ ${GITHUB_ACTIONS:-} == true && ${GITHUB_EVENT_NAME:-} != workflow_dispatch ]]; then
  if [[ ! $base =~ ^[0-9a-f]{40}$ ]]; then
    fail "missing or invalid event base"
  fi
  if [[ $GITHUB_EVENT_NAME == push && $base =~ ^0{40}$ ]]; then
    base=HEAD
  elif ! git cat-file -e "$base^{commit}" 2>/dev/null; then
    # Reruns and merge groups can have a base outside the shallow checkout.
    timeout --kill-after=10s 60 git -c credential.helper= fetch --no-tags --depth=1 origin "$base" ||
      fail "could not fetch the event base"
  fi
fi

# actionlint validates the workflow. Count parsed nodes of every map kind,
# whatever their tag and key case, so anchors are expanded and script text is
# ignored. Merge keys are rejected because exploding an inline one drops it.
# Local actions would need their own comparison, and an expression could hide
# a report-only step.
count() {
  local out enabled invalid local_actions
  command -v yq >/dev/null || { echo "Mike Farah yq v4 is required" >&2; return 1; }
  out=$(yq '([.. | select(kind == "map") | keys[] | select(. == "<<")] | length) as $merges
    | explode(.) | [.. | select(kind == "map") | to_entries[] | .key |= downcase] as $entries
    | [([$entries[] | select(.key == "continue-on-error") | .value
          | select(tag == "!!bool") | select(to_string | downcase == "true")] | length),
       $merges + ([$entries[] | select(.key == "continue-on-error") | .value
          | select(tag != "!!bool" or (to_string | downcase | test("^(true|false)$") | not))] | length),
       ([$entries[] | select(.key == "uses") | .value | select(tag != "!!str" or test("^\\s*\\./"))] | length)]
    | @tsv' -) || return 1
  # One line per YAML document; GitHub reads a workflow as one document.
  [[ $out =~ ^[0-9]+$'\t'[0-9]+$'\t'[0-9]+$ ]] || { echo "use a single YAML document" >&2; return 1; }
  read -r enabled invalid local_actions <<< "$out"
  if (( local_actions > 0 )); then
    echo "use an external action in the merge gate" >&2
    return 1
  elif (( invalid > 0 )); then
    echo "use a literal boolean for continue-on-error and no merge keys" >&2
    return 1
  fi
  echo "$enabled"
}

before=$(git show "$base:$gate" | count) || fail "could not read report-only steps at the base"
after=$(count < "$gate") || fail "unsupported Merge Gate syntax; see the diagnostic above"
limit=$(jq -er '.rules.merge_gate_continue_on_error_max.value |
  select(type == "number" and . >= 0 and floor == .)' .github/project-metrics/thresholds.json) ||
  fail "invalid report-only step ceiling"
[[ $limit =~ ^(0|[1-9][0-9]{0,8})$ ]] || fail "report-only step ceiling must be a plain decimal integer below 10^9"
echo "$gate: report-only steps $before -> $after"
if (( after > before )); then
  fail "Make the new check blocking or move it outside Merge Gate."
elif (( after != limit )); then
  fail "Set merge_gate_continue_on_error_max to the remaining count ($after) in thresholds.json."
fi
