#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# Native fixture diagnostics only; no NVKR publication or signing authority.
set -Eeuo pipefail
usage_fail() { printf 'NVKR-E-USAGE: %s\n' "$*" >&2; exit 2; }
fail() { printf 'NVKR-E-ENGINE-CAPABILITY: %s\n' "$*" >&2; exit 29; }
verify_fail() { printf 'NVKR-E-VERIFY-FAILED: %s\n' "$*" >&2; exit 22; }
diagnostic_failed() { printf 'ARM64 diagnostic failed at line %s (exit %s)\n' "$2" "$1" >&2; exit "$1"; }
trap 'diagnostic_failed "$?" "$LINENO"' ERR
[[ ${EXPECTED_SHA:-} =~ ^[a-f0-9]{40}$ ]] || usage_fail 'EXPECTED_SHA must be an exact commit'
[[ $(git rev-parse HEAD) == "$EXPECTED_SHA" && ${GITHUB_SHA:-} == "$EXPECTED_SHA" ]] || verify_fail 'dispatch and checkout must match the reviewed commit'
[[ $(uname -s)/$(uname -m) == Linux/aarch64 ]] || fail 'native Linux ARM64 runner required'
[[ -n ${EVIDENCE_ROOT:-} && $EVIDENCE_ROOT == /* && ! -e $EVIDENCE_ROOT ]] || usage_fail 'EVIDENCE_ROOT must be a new absolute directory'
mkdir -p "$EVIDENCE_ROOT/results"
export TMPDIR="$EVIDENCE_ROOT/results"
script_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd -P)
catalog="$script_dir/../inputs/catalogs/management-clusters"
# Keep downloaded tools and source checkouts outside the retained result set.
prepared=$(mktemp -d "${RUNNER_TEMP:?}/management-arm64-inputs.XXXXXXXX")
bash "$script_dir/prepare-management-check-inputs.sh" "$prepared" "$catalog/.." management-aicr-arm64 2>&1 | tee "$EVIDENCE_ROOT/prepare.log"
export PATH="$prepared/bin:$PATH"
yq -o=json -I=0 '.pins."management-aicr-arm64"' "$catalog/pins.lock.yaml" > "$EVIDENCE_ROOT/native-pin.json"
digest=$(jq -er '.tools | if length == 1 and .[0].platform == "linux/arm64" then .[0].executableDigest else error("expected one ARM64 executable") end' "$EVIDENCE_ROOT/native-pin.json")
[[ $digest =~ ^sha256:[a-f0-9]{64}$ ]] || verify_fail 'invalid executable digest'
printf '%s  %s\n' "${digest#sha256:}" "$prepared/bin/aicr" | sha256sum -c - > "$EVIDENCE_ROOT/executable-check.txt" || verify_fail 'native executable digest differs from the ARM64 pin'
jq -n --arg commit "$EXPECTED_SHA" --arg run "${GITHUB_RUN_ID:?}" --arg attempt "${GITHUB_RUN_ATTEMPT:?}" --arg executable "$digest" \
  '{commit: $commit, run: $run, attempt: $attempt, platform: "linux/arm64", executableDigest: $executable, claim: "static-unqualified", inventory: "catalog fixture", publication: false}' > "$EVIDENCE_ROOT/scope.json"
bash "$script_dir/check-management-catalog.sh" "$prepared/bin/aicr" "$prepared/charts" "$catalog/.." management-aicr-arm64 2>&1 | tee "$EVIDENCE_ROOT/check.log"
printf '%s\n' 'Native ARM64 fixture checks passed. No Release publication or installation acceptance.' > "$EVIDENCE_ROOT/result.txt"
