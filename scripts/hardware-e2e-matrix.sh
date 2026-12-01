#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# Build the hardware E2E matrix from the validation plan's targets. The NVKE harness's own `matrix` step
# decides what a stream is, from the plan the intake script derived for it, and this script admits the
# result for this workflow: streams of the harness's `forge` provider only (no DSX credentials exist
# here), amd64 before arm64, and each stream matched to exactly one target of the validation plan.
#
#   hardware-e2e-matrix.sh HARNESS_SCRIPT HARNESS_PLAN PLAN
#
# HARNESS_SCRIPT is release/hack/qualify-e2e.sh from the harness checkout; HARNESS_PLAN is the plan the
# intake script derived; PLAN is the validation plan itself. Prints {"include":[...]} on stdout, compact,
# in run order, each entry carrying `target`, the id of the plan target it runs, and `slug`, the id without
# its e2e/ prefix, which names the leg's artifacts (two targets can share a stream name, and never an id). A target is the key of a
# leg and of its result, so a stream that matches no target or two, and a target no stream matches, are
# refused: nothing the plan names is silently left out, and nothing it does not name runs. The workflow
# runs the legs with max-parallel 1 in that order, which is GitHub's matrix expansion order and not a
# scheduling guarantee; the run summary records the order the legs actually started in.
set -euo pipefail

fail() { printf 'nvkr: [%s] %s\n' "$1" "$2" >&2; exit "$3"; }
[[ $# == 3 ]] || fail NVKR-E-USAGE 'hardware-e2e-matrix.sh HARNESS_SCRIPT HARNESS_PLAN PLAN' 2
harness=$1 harness_plan=$2 plan=$3
command -v jq >/dev/null || fail NVKR-E-ENGINE-CAPABILITY 'missing jq' 29
[[ -f $harness && -x $harness && ! -L $harness ]] ||
  fail NVKR-E-USAGE "harness script is not an executable regular file: $harness" 2
for input in "$harness_plan" "$plan"; do
  [[ -f $input && ! -L $input ]] || fail NVKR-E-USAGE "plan is not a regular file: $input" 2
done
# The harness changes into its own checkout before it reads the plan, so a relative
# path the caller meant against the current directory would name some other file.
absolute() { printf '%s/%s' "$(cd "$(dirname "$1")" && pwd -P)" "$(basename "$1")"; }
harness=$(absolute "$harness")
harness_plan=$(absolute "$harness_plan")

# The harness reads STEP_ENV for the steps that emit values; `matrix` emits none.
matrix=$(STEP_ENV=/dev/null "$harness" matrix "$harness_plan") ||
  fail NVKR-E-PREFLIGHT-FAILED 'the harness matrix step failed for this plan' 17
jq -e '(.include | type == "array") and (.include | length > 0)' <<<"$matrix" >/dev/null ||
  fail NVKR-E-UNSUPPORTED 'the harness matrix named no streams' 13

# Integration boundary: "forge" is the pinned harness's own name for this provider, not NVKR's.
# Each entry is named by an interpolation that is never empty, so an entry with no stream name is still
# listed: joining the bare names would print a null as nothing and let that entry through.
others=$(jq -r '[.include[] | select(.provider != "forge") | "\(.combination)/\(.stream)=\(.provider)"] | join(", ")' <<<"$matrix")
[[ -z $others ]] || fail NVKR-E-UNSUPPORTED "this workflow carries the hardware site's credentials only; the plan also names: $others" 13
# A stream is named by its combination and its stream, and the run summary joins evidence on that pair.
unnamed=$(jq -r '[.include | to_entries[] | select((.value.combination | type) != "string" or .value.combination == "" or (.value.stream | type) != "string" or .value.stream == "") | .key] | join(", ")' <<<"$matrix")
[[ -z $unnamed ]] || fail NVKR-E-UNSUPPORTED "the matrix has entries without a combination and stream name, at positions: $unnamed" 13
unknown=$(jq -r '[.include[] | select(.arch != "amd64" and .arch != "arm64") | "\(.stream)=\(.arch)"] | join(", ")' <<<"$matrix")
[[ -z $unknown ]] || fail NVKR-E-UNSUPPORTED "streams with an architecture other than amd64 or arm64: $unknown" 13
duplicate=$(jq -r '[.include | group_by([.combination, .stream])[] | select(length > 1) | .[0].stream] | join(", ")' <<<"$matrix")
[[ -z $duplicate ]] || fail NVKR-E-UNSUPPORTED "the matrix names a stream more than once: $duplicate" 13

# Each stream is one target: the pair the harness names a stream by is the pair the plan's target carries,
# and the architecture the stream runs on is the one the target declares, so a leg cannot stage one
# architecture's binaries for another's target.
# The harness view was derived from the targets, so the two sets agree unless something edited one of them.
matrix=$(jq -c --slurpfile p "$plan" '
  .include |= map(. as $e | ([$p[0].targets[] | select(.source.combination == $e.combination and .inputs.testEnv == $e.stream and .inputs.capabilities.arch == $e.arch) | .id]) as $ids
    | if ($ids | length) == 1 then . + {target: $ids[0], slug: ($ids[0] | ltrimstr("e2e/"))} else . + {target: null, slug: null} end)' <<<"$matrix") ||
  fail NVKR-E-UNSUPPORTED 'the validation plan has no targets list to match the matrix against' 13
unmatched=$(jq -r '[.include[] | select(.target == null) | "\(.combination)/\(.stream)"] | join(", ")' <<<"$matrix")
[[ -z $unmatched ]] || fail NVKR-E-UNSUPPORTED "streams that match no single target of the validation plan: $unmatched" 13
unrun=$(jq -r --argjson ran "$(jq -c '[.include[].target]' <<<"$matrix")" '[.targets[].id | select(. as $id | $ran | index($id) | not)] | join(", ")' "$plan")
[[ -z $unrun ]] || fail NVKR-E-UNSUPPORTED "targets the matrix does not run: $unrun" 13

# amd64 before arm64. sort_by is stable, so each architecture keeps the plan's order.
jq -c '{include: (.include | sort_by(if .arch == "amd64" then 0 else 1 end))}' <<<"$matrix"
