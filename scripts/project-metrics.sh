#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
# Single-quoted filters passed to metrics contain jq variables.
# shellcheck disable=SC2016
set -Eeuo pipefail

repo=dsx-ai-factory/nvkr
api=repos/$repo/actions
scripts=$(dirname "$0")
out=${2:?usage: project-metrics.sh harvest|collect|scorecard OUTPUT_DIRECTORY}
trap 'echo "[NVKR-E-VERIFY-FAILED] project metrics failed at line $LINENO" >&2' ERR

metrics() {
  local filter=$1
  shift
  jq -L "$scripts" "$@" "include \"project-metrics\"; $filter"
}

list_runs() {
  gh api --paginate "$api/workflows/$1/runs?per_page=100&created=$2" |
    metrics 'runs' -sec
}

harvest() {
  local day run shard
  local -a streams=()
  day=$(metrics '$now - 86400 | day' -ner --argjson now "$now")
  run=$(list_runs merge-gate.yaml "$day&event=push&branch=main&status=success" |
    metrics 'last_green.id // "none"' -er)
  if [[ $run == none ]]; then
    # A quiet day has no denominator. Distinguish it from a lost harvest.
    jq -nc --arg day "$day" '{day:$day,run_id:null}'
    return
  fi
  gh api --paginate "$api/runs/$run/jobs?per_page=100" | metrics 'shards[]' -ser > "$tmp/shards"
  gh run download "$run" -R "$repo" -p 'merge-gate-tests-*' -D "$tmp/streams"
  while read -r shard; do
    streams+=("$tmp/streams/$shard/go-test.jsonl")
  done < "$tmp/shards"
  jq -nRce --arg day "$day" --argjson run "$run" --argjson shards "${#streams[@]}" \
    -f "$scripts/project-metrics-harvest.jq" "${streams[@]}"
}

# Batch check suites to stay within the workflow token's hourly request
# budget. A missing resource is not a run with zero jobs.
check_suites() {
  local ids id query
  while read -r ids; do
    query='query {'
    for id in $ids; do
      query+=" r$id:resource(url:\"https://github.com/$repo/actions/runs/$id\"){... on WorkflowRun{databaseId"
      query+=' checkSuite{checkRuns(first:1){totalCount}}}}'
    done
    gh api graphql --raw-field "query=$query }" < /dev/null |
      jq -ec '.data[] | {id:.databaseId, jobs:.checkSuite.checkRuns.totalCount}'
  done
}

gate_runs() {
  local start end id attempt
  metrics '$now | run_windows | @tsv' \
    -nr --argjson now "$now" > "$tmp/windows"
  while read -r start end; do
    list_runs merge-gate.yaml "$start..$end" |
      metrics '.[] | select(.event != "workflow_dispatch" and (.conclusion | verdict))' -c
  done < "$tmp/windows" > "$tmp/runs"

  jq -sr 'map(.id) | range(0; length; 40) as $i | .[$i:$i+40] | join(" ")' "$tmp/runs" |
    check_suites > "$tmp/jobs"
  jq -r '.id as $id | range(1; .run_attempt) | [$id, .] | @tsv' "$tmp/runs" |
    while read -r id attempt; do
      gh api "$api/runs/$id/attempts/$attempt" < /dev/null |
        jq -ec --argjson id "$id" --argjson attempt "$attempt" \
          'select(.id == $id and .run_attempt == $attempt) | {id,run_attempt,head_sha,conclusion}'
    done > "$tmp/attempts"
  metrics 'gate_facts($jobs; $attempts)' -sec --slurpfile jobs "$tmp/jobs" \
    --slurpfile attempts "$tmp/attempts" < "$tmp/runs"
}

daily_samples() {
  local start end id artifact name
  start=$(metrics '$now | weeks[0]' -nr --argjson now "$now")
  end=$(jq -nr --argjson t "$now" '$t|todateiso8601')
  # Scope artifact lookups to successful producers on main. The same
  # workflow also runs weekly, so not every producer has a daily artifact.
  list_runs project-metrics.yml "${start}T00:00:00Z..$end&branch=main&status=success" |
    jq -er '.[] | select(.head_branch == "main" and .conclusion == "success"
      and (.event == "schedule" or .event == "workflow_dispatch")) | .id' > "$tmp/producers"
  while read -r id; do
    gh api --paginate "$api/runs/$id/artifacts?per_page=100" < /dev/null |
      metrics 'harvest_artifact | if . then [.id,.name] | @tsv else "none" end' -ser > "$tmp/artifact"
    read -r artifact name < "$tmp/artifact"
    if [[ $artifact == none ]]; then continue; fi
    gh run download "$id" -R "$repo" -n "$name" -D "$tmp/$id" < /dev/null
    metrics 'if length == 1 then {artifact_id:$id, sample:(.[0] | daily)} else error("expected one harvest") end' \
      -sec --argjson id "$artifact" < "$tmp/$id/ci-test-daily.json"
  done < "$tmp/producers" |
    metrics 'latest_samples | map(select(.day >= $start and .day < ($now|day)))' \
      -sec --arg start "$start" --argjson now "$now"
}

collect() {
  local week
  mkdir "$out/public"
  gate_runs > "$tmp/gate.json"
  daily_samples > "$tmp/daily.json"
  metrics 'weekly($now; $gate[0]; $daily[0]; .rules.ci_top_level_tests_max_drop_pct.value)[]' \
    -ec --argjson now "$now" --slurpfile gate "$tmp/gate.json" --slurpfile daily "$tmp/daily.json" \
    < "$scripts/../.github/project-metrics/thresholds.json" > "$tmp/series"
  jq -r .week_start "$tmp/series" > "$tmp/weeks"
  while read -r week; do
    jq -e --arg week "$week" 'select(.week_start == $week)' "$tmp/series" > "$out/public/$week.json"
  done < "$tmp/weeks"
  metrics 'scorecard' -ser < "$tmp/series" > "$out/public/summary.txt"
}

if [[ $1 == scorecard ]]; then
  cat "$out/public/summary.txt"
  exit
fi
now=$(jq -ne 'if env.METRICS_AS_OF then env.METRICS_AS_OF | fromdateiso8601 else now | floor end')
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
mkdir -p "$out"
case $1 in
  harvest)
    harvest > "$tmp/daily"
    mv "$tmp/daily" "$out/ci-test-daily.json"
    ;;
  collect) collect ;;
  *) echo '[NVKR-E-USAGE] expected harvest, collect or scorecard' >&2; exit 2 ;;
esac
