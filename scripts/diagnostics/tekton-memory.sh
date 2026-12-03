#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

# This observer retains host and nested-container cgroup high-water marks even
# when the executor is killed before its final memory report. Paths include the
# container IDs retained by the harness in pods.json. It reads no process args,
# environments, Kubernetes secrets or registry configuration.
if [[ ${1:-} == --sample ]]; then
  root=$2
  evidence=$3
  [[ -d "$root" ]] || exit 1
  declare -A previous=()
  records=0
  while [[ ! -e "$evidence/memory.stop" ]]; do
    while IFS= read -r -d '' peak_file; do
      group=${peak_file%/memory.peak}
      # A completed container can disappear between enumeration and read.
      { IFS= read -r peak < "$peak_file"; } 2>/dev/null || continue
      { IFS= read -r current < "$group/memory.current"; } 2>/dev/null || continue
      { IFS= read -r maximum < "$group/memory.max"; } 2>/dev/null || continue
      events=''
      while read -r key value; do events+="$key=$value "; done < "$group/memory.events" 2>/dev/null || continue
      state="$peak $events"
      [[ ${previous[$group]:-} != "$state" ]] || continue
      previous[$group]=$state
      printf '%s\t%s\t%s\t%s\t%s\t%s\n' "$EPOCHSECONDS" "$group" "$peak" "$current" "$maximum" "$events"
      records=$((records + 1))
      if (( records >= 500000 )); then
        echo 'memory observer exceeded its 500000-record bound' >&2
        exit 1
      fi
    done < <(find "$root" -name memory.peak -print0 2>/dev/null)
    sleep 1
  done
  exit 0
fi

repo=$(git -C "$(dirname "${BASH_SOURCE[0]}")" rev-parse --show-toplevel)
evidence=${NVKR_TEKTON_EVIDENCE:?set an absolute evidence directory}
[[ "$evidence" == /* && $(uname -s) == Linux && $(uname -m) == x86_64 ]]
[[ ${GITHUB_EVENT_NAME:-} == workflow_dispatch ]]
[[ -r /sys/fs/cgroup/cgroup.controllers ]]
git -C "$repo" diff --quiet
git -C "$repo" diff --cached --quiet
mkdir -p "$evidence"
[[ ! -e "$evidence/memory.stop" && ! -e "$evidence/memory.tsv" ]]
patch="$repo/scripts/diagnostics/tekton-memory.patch"
git -C "$repo" apply --check "$patch"
cp "$patch" "$evidence/diagnostic.patch"
git -C "$repo" rev-parse HEAD > "$evidence/source-commit.txt"
uname -a > "$evidence/host.txt"
cat /proc/meminfo >> "$evidence/host.txt"
printf 'epoch\tcgroup\tpeak_bytes\tcurrent_bytes\tlimit_bytes\tevents\n' > "$evidence/memory.tsv"

observer=''
patched=false
cleanup() {
  local result=$?
  trap - EXIT INT TERM
  touch "$evidence/memory.stop"
  if [[ -n "$observer" ]]; then
    wait "$observer" || result=1
  fi
  if [[ "$patched" == true ]]; then
    git -C "$repo" apply --reverse "$patch" || result=1
  fi
  exit "$result"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
git -C "$repo" apply "$patch"
patched=true
# Root is needed only to read the disposable hosted VM's nested cgroups.
# The stop file joins the observer normally; timeout bounds abnormal exits.
# Redirects intentionally belong to the unprivileged artifact owner.
# shellcheck disable=SC2024
sudo -n timeout 155m bash "$repo/scripts/diagnostics/tekton-memory.sh" --sample /sys/fs/cgroup "$evidence" \
  >> "$evidence/memory.tsv" 2> "$evidence/memory-observer.log" &
observer=$!
sleep 2
kill -0 "$observer"
[[ $(wc -l < "$evidence/memory.tsv") -gt 1 ]]
bash "$repo/scripts/test-tekton-kind.sh"
