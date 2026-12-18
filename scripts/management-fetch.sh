#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# Only retry recognized transport diagnostics. A promisor error alone can
# mean a missing object, and an unrelated error must veto a retry.
fetch_failure() {
  awk '
    /^fatal: unable to access .*: Failed to connect to github\.com port 443 / { reason = "connection"; next }
    /^fatal: could not fetch [0-9a-f]+ from promisor remote$/ { next }
    /^(Error:|Save error occurred:) +could not download https:.*: context deadline exceeded \(Client\.Timeout exceeded while awaiting headers\)$/ { reason = "timeout"; next }
    { permanent = 1 }
    END { if (!permanent) print reason }
  '
}

# Return only the successful directory on stdout. Never reuse an interrupted
# Git index or partially vendored charts. The caller owns the scratch root.
retry_fetch() {
  local name=$1 root=$2 attempt dir status diagnostic reason
  shift 2
  for attempt in 1 2 3; do
    dir=$(mktemp -d "$root.XXXXXXXX") || return 20
    # Keep progress on stderr, separate from the diagnostics used for retry.
    status=0
    diagnostic=$(cd "$dir" && timeout --kill-after=10s 180s "$@" 2>&1 >&3) || status=$?
    if [[ -n $diagnostic ]]; then printf '%s\n' "$diagnostic" >&2; fi
    if (( status == 0 )); then
      printf '%s\n' "$dir"
      return 0
    fi
    reason=$(fetch_failure <<<"$diagnostic") || return 20
    if [[ $status == 124 || $reason == timeout ]]; then
      printf 'NVKR-E-TIMEOUT: timed out fetching %s (attempt %d/3)\n' "$name" "$attempt" >&2
      status=31
    elif [[ $reason == connection ]]; then
      printf 'NVKR-E-UNAVAILABLE: connection failed fetching %s (attempt %d/3)\n' "$name" "$attempt" >&2
      status=30
    else
      printf 'NVKR-E-FETCH-FAILED: failed fetching %s (attempt %d/3)\n' "$name" "$attempt" >&2
      return 20
    fi
    if (( attempt == 3 )); then return "$status"; fi
    sleep "$attempt" || return 31
  done 3>&2
}

# Checkout can fetch blobs lazily, so it shares the fetch deadline and retry.
fetch_git_tree() {
  # shellcheck disable=SC2016 # Positional arguments belong to the timed shell.
  retry_fetch "$1" "$2" bash -euc '
    git init -q
    git remote add origin "$1"
    git config remote.origin.promisor true
    git config remote.origin.partialclonefilter blob:none
    git fetch -q --filter=blob:none --depth 1 origin "$2"
    shift 2
    git sparse-checkout set --cone "$@"
    git -c core.hooksPath=/dev/null checkout -q --detach FETCH_HEAD
  ' bash "${@:3}"
}

fetch_nktp_dependencies() {
  # shellcheck disable=SC2016 # Copy the locked chart and its local dependency in the timed shell.
  retry_fetch 'management-nktp dependencies' "$1/dependencies" bash -euc '
    cp -R "$1/nktp" "$1/nvcb" .
    helm dependency build nktp --skip-refresh
  ' bash "$1"
}
