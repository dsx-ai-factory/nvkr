#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail
if command -v timeout >/dev/null; then timer=timeout
elif command -v gtimeout >/dev/null; then timer=gtimeout
else printf 'NVKR-E-PIPELINE-DRIFT: Plan index check requires timeout or gtimeout\n' >&2; exit 1; fi

if [ -n "${PLAN_INDEX_OUTPUT:-}" ]; then
  "$timer" --kill-after=10s 90 bin/nvkr-exec run index --root . > "$PLAN_INDEX_OUTPUT.pending"
  mv "$PLAN_INDEX_OUTPUT.pending" "$PLAN_INDEX_OUTPUT"
else
  "$timer" --kill-after=10s 90 bin/nvkr-exec run index --root . > /dev/null
fi
