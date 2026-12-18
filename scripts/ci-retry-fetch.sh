#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# Require a transport diagnostic and reject mixed failures. An indented Go
# response body or Git's secondary missing-blob message is not itself cause.
fetch_failure() {
  awk -v tool="$1" '
    /^[[:space:]]*$/ || (tool == "go" && /^\t/) { next }
    tool == "git" && (/^remote:/ || /^fatal: could not fetch [0-9a-f]+ from promisor remote$/) { next }
    {
      line = tolower($0)
      # Reject any other 4xx even when the RPC and curl statuses disagree.
      response = line
      gsub(/(http |returned error: )429/, "", response)
    }
    line ~ /authentication failed|permission denied|certificate|checksum mismatch|not our ref|couldn.t find remote ref|authorization failed|unsupported protocol/ ||
    response ~ /(http |returned error: )4[0-9][0-9]/ { permanent = 1; next }
    /Client\.Timeout exceeded while awaiting headers\)?$/ ||
    line ~ /: (operation timed out|connection timed out|i\/o timeout|tls handshake timeout)( |$)/ { reason = "timeout"; next }
    /reading https?:\/\/[^ ]+: (408|429|500|502|503|504) / ||
    /stream error: stream ID [0-9]+; (INTERNAL_ERROR|REFUSED_STREAM)(; received from peer)?$/ ||
    /http2: server sent GOAWAY and closed the connection;/ ||
    line ~ /: (http2: client connection lost|connection reset by peer|empty reply from server)$/ ||
    ((tool == "go" || line ~ /: (get|read) "https?:\/\//) && line ~ /: (unexpected eof|eof)$/) ||
    line ~ /: (could not resolve host:|failed to connect to |temporary failure in name resolution$|no such host$)/ ||
    line ~ /: (the requested url returned error: |failed to fetch .* : |http )(429|5[0-9][0-9])( |$)/ ||
    (tool == "git" && /^(fatal: early EOF|fetch-pack: unexpected disconnect while reading sideband packet)$/) ||
    (tool == "git" && /^error: RPC failed; (HTTP (429|5[0-9][0-9]) curl 22 |curl (18|28|52|55|56) |curl 92 HTTP\/2 stream [0-9]+ was not closed cleanly: (INTERNAL_ERROR|CANCEL|REFUSED_STREAM|ENHANCE_YOUR_CALM))/) {
      reason = "connection"; next
    }
    { permanent = 1 }
    END { if (!permanent) print reason }
  '
}

# The caller owns each attempt and its deadline. Go must preserve the original
# status for the proxy cache step. Management checks use coded fetch errors.
retry_fetch() (
  trap - ERR
  local tool=$1 name=$2 attempt status reason diagnostic code
  local max_attempts=3
  if [[ $tool == once ]]; then max_attempts=1; fi
  shift 2
  diagnostic=$(mktemp) || return 20
  trap 'rm -f -- "$diagnostic"' EXIT
  for (( attempt=1; attempt<=max_attempts; attempt++ )); do
    status=0
    "$@" 2>"$diagnostic" || status=$?
    cat "$diagnostic" >&2 || return 20
    if (( status == 0 )); then return 0; fi
    reason=$(fetch_failure "$tool" <"$diagnostic") || return 20
    if [[ $tool == go ]]; then
      if [[ -z $reason ]]; then return "$status"; fi
      code=$status
    # GNU timeout returns 137 if it has to escalate from TERM to KILL.
    elif [[ $status == 124 || $status == 137 || $reason == timeout ]]; then
      printf 'NVKR-E-TIMEOUT: timed out fetching %s (attempt %d/%d)\n' "$name" "$attempt" "$max_attempts" >&2
      code=31
    elif [[ $reason == connection ]]; then
      printf 'NVKR-E-UNAVAILABLE: connection failed fetching %s (attempt %d/%d)\n' "$name" "$attempt" "$max_attempts" >&2
      code=30
    else
      printf 'NVKR-E-FETCH-FAILED: failed fetching %s (attempt %d/%d)\n' "$name" "$attempt" "$max_attempts" >&2
      return 20
    fi
    if (( attempt == max_attempts )); then return "$code"; fi
    printf '%s: retrying in %ds\n' "$name" "$attempt" >&2
    sleep "$attempt" || return 31
  done
)
