#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail
if command -v timeout >/dev/null; then timer=timeout
elif command -v gtimeout >/dev/null; then timer=gtimeout
else printf 'NVKR-E-PIPELINE-DRIFT: Plan index check requires timeout or gtimeout\n' >&2; exit 1; fi

if [ -n "${PLAN_INDEX_OUTPUT:-}" ]; then
  case "$PLAN_INDEX_OUTPUT" in
    /*) destination=$PLAN_INDEX_OUTPUT ;;
    *) destination=./$PLAN_INDEX_OUTPUT ;;
  esac
  if [ -d "$destination" ]; then
    printf 'NVKR-E-PIPELINE-DRIFT: Plan index output must be a file\n' >&2
    exit 1
  fi
  pending=$(mktemp "$destination.pending.XXXXXX")
  cleanup() {
    local index_status=$?
    trap - EXIT
    unlink "$pending" 2>/dev/null || true
    exit "$index_status"
  }
  trap cleanup EXIT
  "$timer" --kill-after=10s 90 bin/nvkr-exec run index --root . > "$pending"
  mv "$pending" "$destination"
else
  "$timer" --kill-after=10s 90 bin/nvkr-exec run index --root . > /dev/null
fi
