#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# Require a transport diagnostic and reject mixed failures. Git often reports
# a second protocol error after losing a connection. It is not itself cause.
fetch_failure() {
  awk -v tool="$1" '
    /^[[:space:]]*$/ || (tool == "go" && /^\t/) { next }
    tool == "git" {
      if (/^(remote: *(fatal|error|remote error):|((fatal|error): *)?remote error:)/) { permanent = 1; next }
      if (/^remote:/ || /^fatal: could not fetch [0-9a-f]+ from promisor remote$/ ||
          /^fatal: expected (flush after ref listing|\047packfile\047)$/ ||
          /^error: [0-9]+ bytes of body are still expected$/ ||
          /^fatal: (protocol error: bad pack header|the remote end hung up unexpectedly|fetch-pack: invalid index-pack output|(index-pack|unpack-objects) failed)$/) next
    }
    {
      line = tolower($0)
      # Reject any other 4xx even when the RPC and curl statuses disagree.
      response = line
      gsub(/(http |returned error: )429/, "", response)
    }
    # Match diagnostic text, not a module name such as enterprise-certificate-proxy.
    # Only whitespace/colon-delimited "certificate" blocks retries; plural, trailing-period or quoted forms can retry on a transient suffix.
    line ~ /(^|[[:space:]])certificate([[:space:]:]|$)/ ||
    line ~ /authentication failed|permission denied|checksum mismatch|not our ref|couldn.t find remote ref|authorization failed|unsupported protocol/ ||
    line ~ /no space left on device|disk quota exceeded|read-only file system/ ||
    response ~ /(http |returned error: )4[0-9][0-9]/ { permanent = 1; next }
    tool == "git" && sub(/^(fatal|error): rpc failed; /, "", line) {
      if (line ~ /^curl 28 /) { timeout = 1; next }
      if (line ~ /^http (429|5[0-9][0-9]) curl 22 / ||
          line ~ /^curl (18|52|55|56|6 could not resolve host:|7 failed to connect to) / ||
          line ~ /^curl 7 gnutls recv error \(-110\): the tls connection was non-properly terminated\.$/ ||
          line ~ /^curl 35 openssl ssl_read: error:[0-9a-f]+:ssl routines::unexpected eof while reading, errno 0$/ ||
          line ~ /^curl 92 http\/2 stream [0-9]+ was not closed cleanly: (internal_error|cancel|refused_stream|enhance_your_calm)( |$)/) {
        if (line ~ /timed out/) timeout = 1
        else connection = 1
        next
      }
      permanent = 1; next
    }
    /Client\.Timeout exceeded while awaiting headers\)?$/ ||
    line ~ /: (operation timed out|connection timed out|i\/o timeout|tls handshake timeout)( |$)/ { timeout = 1; next }
    /reading https?:\/\/[^ ]+: (408|429|500|502|503|504) / ||
    /stream error: stream ID [0-9]+; (INTERNAL_ERROR|REFUSED_STREAM)(; received from peer)?$/ ||
    /http2: server sent GOAWAY and closed the connection;/ ||
    line ~ /: (http2: client connection lost|connection reset by peer|empty reply from server)$/ ||
    ((tool == "go" || line ~ /: (get|read) "https?:\/\//) && line ~ /: (unexpected eof|eof)$/) ||
    line ~ /: (could not resolve host:|failed to connect to |temporary failure in name resolution$|no such host$)/ ||
    line ~ /: (the requested url returned error: |failed to fetch .* : |http )(429|5[0-9][0-9])( |$)/ ||
    (tool == "git" && line ~ /: (send failure: broken pipe|openssl ssl_(connect|read): connection reset by peer( in connection to .*|, errno [0-9]+)?)$/) ||
    (tool == "git" && /^(fatal: early EOF|fetch-pack: unexpected disconnect while reading sideband packet)$/) {
      connection = 1; next
    }
    { permanent = 1 }
    END { if (!permanent) print (timeout ? "timeout" : connection ? "connection" : "") }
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
