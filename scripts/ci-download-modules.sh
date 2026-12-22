#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# The workflow bounds the whole step. Retry only the download, never a test.
set -euo pipefail

# shellcheck source=scripts/ci-retry-fetch.sh
source "$(dirname -- "${BASH_SOURCE[0]}")/ci-retry-fetch.sh"

# Unlike a build, go mod download can rewrite the manifests even with
# -mod=readonly. Never let a retry or subsequent check use repaired inputs.
check_manifests() {
  if ! git diff --exit-code HEAD -- go.mod go.sum; then
    echo 'Go module inputs differ from the committed go.mod or go.sum' >&2
    return 1
  fi
}

download_modules() {
  local result=0
  go mod download >&2 || result=$?
  check_manifests || return 1
  return "$result"
}

git ls-files --error-unmatch -- go.mod go.sum >/dev/null
check_manifests
retry_fetch go 'Go modules' download_modules
