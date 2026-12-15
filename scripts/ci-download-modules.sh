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
    /stream error: stream ID [0-9]+; (INTERNAL_ERROR|REFUSED_STREAM); received from peer$/ ||
    /: (connection reset by peer|i\/o timeout|TLS handshake timeout|unexpected EOF|EOF)$/ { retry = 1; next }
    { permanent = 1 }
    END { exit !(retry && !permanent) }
  '
}

for attempt in 1 2 3; do
  if output=$(go mod download 2>&1); then
    exit 0
  else
    status=$?
  fi
  printf '%s\n' "$output" >&2
  if (( attempt == 3 )) || ! transient <<<"$output"; then
    exit "$status"
  fi
  printf 'Transient Go module download error; retrying in %ds (%d/3)\n' "$attempt" "$((attempt + 1))" >&2
  sleep "$attempt"
done
