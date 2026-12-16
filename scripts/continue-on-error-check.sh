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

# actionlint validates the workflow. Keep report-only controls in the gate's
# literal block style so an expression, anchor, alias or inline map cannot
# silently evade the count. An alias can repeat a step without its key line.
# Local actions would need their own comparison.
count() {
  jq -Rn '
    [inputs | if test("\r") then error("use LF line endings in the merge gate") else . end
      | select(test("^\\s*#") | not)
      | if test("(^|[\\s{,])\"[^\"\\\\]*\\\\[^\"]*\"\\s*:")
        then error("use unescaped keys in the merge gate")
        elif test("(^\\s*(-\\s+)*|\\s-\\s+|[:?]\\s+|[\u0027\"]:\\s*|[,\\[{]\\s*)[&*]\\S") or test("<<\\s*:")
        then error("use no YAML anchors, aliases or merge keys in the merge gate; quote a value that starts with \u0026 or *")
        elif test("(^|[\\s{,])[\u0027\"]?uses[\u0027\"]?\\s*:\\s*([>|]|[\u0027\"]?\\./|$)"; "i")
        then error("use a single-line external action in the merge gate") else . end
      | select(test("(^|[\\s{,])[\u0027\"]?continue-on-error([\\s:\u0027\"]|$)"; "i"))
      | if test("^\\s*(-\\s+)?continue-on-error\\s*:\\s*(true|false)\\s*(#.*)?$"; "i")
        then select(test(":\\s*true"; "i"))
        else error("use a literal boolean on a separate continue-on-error line") end]
    | length'
}

before=$(git show "$base:$gate" | count) || fail "could not read report-only steps at the base"
after=$(count < "$gate") || fail "unsupported Merge Gate syntax; see the diagnostic above"
limit=$(jq -er '.rules.merge_gate_continue_on_error_max.value |
  select(type == "number" and . >= 0 and floor == .)' .github/project-metrics/thresholds.json) ||
  fail "invalid report-only step ceiling"
echo "$gate: report-only steps $before -> $after"
if (( after > before )); then
  fail "Make the new check blocking or move it outside Merge Gate."
elif (( after != limit )); then
  fail "Set merge_gate_continue_on_error_max to the remaining count ($after) in thresholds.json."
fi
