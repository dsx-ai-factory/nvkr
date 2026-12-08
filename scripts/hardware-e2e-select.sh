#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# Select the targets of a generated validation plan that one hardware E2E dispatch runs (ADR-18, ADR-32).
# `nvkr release validation-plan` plans every stream the planner's policy names, including streams this
# workflow holds no credentials for, so the dispatch names the target ids it wants and this script keeps
# exactly those. It changes nothing else in the plan: every kept target has the content the planner produced,
# and the release, schema and authority fields are carried unchanged. The output is re-indented JSON.
#
#   hardware-e2e-select.sh PLAN TARGET_IDS OUT
#
# PLAN is the generated plan. TARGET_IDS is a comma-separated list of target ids, such as
# e2e/forge-l40s-amd64-ubuntu-24.04-kube-1.36,e2e/forge-l40s-arm64-ubuntu-24.04-kube-1.36. OUT is created
# fresh and receives the selected plan, written once.
#
# A selection is refused, with no output, when it is empty, names an id twice, or names an id the plan does not
# hold. The ids the plan holds are printed with the refusal, because a misspelt id is the likely mistake and
# the list is public planner output.
#
# Exit codes: 0 ok, 2 usage, 13 the plan is not a plan this script reads, 41 an id the plan does not hold,
# 47 output exists.
set -euo pipefail
umask 077

fail() { printf 'nvkr: [%s] %s\n' "$1" "$2" >&2; exit "$3"; }
[[ $# == 3 ]] || fail NVKR-E-USAGE 'hardware-e2e-select.sh PLAN TARGET_IDS OUT' 2
plan=$1 ids=$2 out=$3
command -v jq >/dev/null || fail NVKR-E-ENGINE-CAPABILITY 'missing jq' 29
[[ -f $plan && ! -L $plan ]] || fail NVKR-E-USAGE "plan is not a regular file: $plan" 2
[[ $ids =~ ^e2e/[A-Za-z0-9._-]+(,e2e/[A-Za-z0-9._-]+)*$ ]] ||
  fail NVKR-E-USAGE 'the target ids must be a comma-separated list of ids shaped e2e/NAME, with no spaces and no empty entry' 2

jq -e -s 'length == 1 and (.[0] | type == "object" and (.targets | type == "array" and length > 0)
  and (.targets | all(type == "object" and (.id | type == "string"))))' "$plan" >/dev/null 2>&1 ||
  fail NVKR-E-UNSUPPORTED 'the plan is not exactly one JSON object with a non-empty targets list of objects that carry ids' 13

selection=$(jq -c -n --arg ids "$ids" '$ids | split(",")')
duplicate=$(jq -r -n --argjson s "$selection" '[$s | group_by(.)[] | select(length > 1) | .[0]] | join(", ")')
[[ -z $duplicate ]] || fail NVKR-E-USAGE "the selection names a target more than once: $duplicate" 2
missing=$(jq -r --argjson s "$selection" '[.targets[].id] as $held | [$s[] | select(. as $id | $held | index($id) | not)] | join(", ")' "$plan")
if [[ -n $missing ]]; then
  held=$(jq -r '[.targets[].id] | join(", ")' "$plan")
  fail NVKR-E-RELEASE-INCOMPLETE "the plan holds no target named: $missing (it holds: $held)" 41
fi

[[ ! -e $out && ! -L $out ]] || fail NVKR-E-IMMUTABLE-VIOLATION 'selected plan output must be fresh' 47
jq --indent 2 --argjson s "$selection" '.targets |= map(select(.id as $id | $s | index($id) != null))' "$plan" >"$out"
printf 'nvkr: selected %s of %s targets from %s\n' "$(jq -r '.targets | length' "$out")" "$(jq -r '.targets | length' "$plan")" "$plan"
