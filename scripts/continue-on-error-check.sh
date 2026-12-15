#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail

# Use the PR merge result, not the fork tip: it includes the base's changes.
# For a local check compare the working copy with HEAD or an explicit base.
base=${1:-HEAD}
gate=.github/workflows/merge-gate.yaml
trap 'echo "[NVKR-E-GATE-UNMET] could not compare report-only steps" >&2' ERR

# actionlint validates the workflow. Keep report-only controls in the gate's
# literal block style so an expression, alias or inline map cannot silently
# evade the count. Local actions would need their own comparison.
count() {
  jq -Rn '
    [inputs | select(test("^\\s*#") | not)
      | if test("(^|[ {,])[\u0027\"]?uses[\u0027\"]?\\s*:\\s*[\u0027\"]?\\./")
        then error("local gate calls need a report-only check") else . end
      | select(test("(^|[ {,])[\u0027\"]?continue-on-error[\u0027\"]?\\s*:"; "i"))
      | if test("^\\s*(-\\s+)?continue-on-error\\s*:\\s*(true|false)\\s*(#.*)?$"; "i")
        then select(test(":\\s*true"; "i"))
        else error("use a literal boolean on a separate continue-on-error line") end]
    | length'
}

before=$(git show "$base:$gate" | count)
after=$(count < "$gate")
limit=$(jq -er '.rules.merge_gate_continue_on_error_max.value |
  select(type == "number" and . >= 0 and floor == .)' .github/project-metrics/thresholds.json)
echo "$gate: report-only steps $before -> $after"
if (( after > before || after > limit )); then
  echo "::error file=$gate::[NVKR-E-GATE-UNMET] Make the new check blocking or move it outside Merge Gate." >&2
  exit 1
fi
