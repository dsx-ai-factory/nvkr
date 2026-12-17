#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# The workflow bounds the whole step. Retry only the download, never a test.
set -euo pipefail

# Go may report several failed downloads at once. Every diagnostic must
# describe a transient error. Ignore indented HTTP response bodies, not a
# second error (e.g. a missing version or a checksum mismatch).
transient() {
  awk '
    /^\t/ { next }
    /reading https?:\/\/[^ ]+: (408|429|500|502|503|504) / ||
    /stream error: stream ID [0-9]+; (INTERNAL_ERROR|REFUSED_STREAM)(; received from peer)?$/ ||
    /http2: server sent GOAWAY and closed the connection;/ ||
    /Client\.Timeout exceeded while awaiting headers\)?$/ ||
    /: (http2: client connection lost|connection reset by peer|connection timed out|i\/o timeout|TLS handshake timeout|unexpected EOF|EOF)$/ { retry = 1; next }
    { permanent = 1 }
    END { exit !(retry && !permanent) }
  '
}

# Unlike a build, go mod download can rewrite the manifests even with
# -mod=readonly. Never let a retry or subsequent check use repaired inputs.
check_manifests() {
  if ! git diff --exit-code HEAD -- go.mod go.sum; then
    echo 'Go module inputs differ from the committed go.mod or go.sum' >&2
    exit 1
  fi
}

git ls-files --error-unmatch -- go.mod go.sum >/dev/null
check_manifests
readonly max_attempts=3
for (( attempt=1; attempt<=max_attempts; attempt++ )); do
  status=0
  output=$(go mod download 2>&1) || status=$?
  if [[ -n $output ]]; then printf '%s\n' "$output" >&2; fi
  check_manifests
  if (( status == 0 )); then exit 0; fi
  if (( attempt == max_attempts )) || ! transient <<<"$output"; then
    exit "$status"
  fi
  printf 'Transient Go module download error; retrying in %ds (%d/%d)\n' "$attempt" "$((attempt + 1))" "$max_attempts" >&2
  sleep "$attempt"
done
