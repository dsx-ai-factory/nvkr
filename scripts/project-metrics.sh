#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
# Single-quoted filters passed to metrics contain jq variables.
# shellcheck disable=SC2016
set -Eeuo pipefail

repo=dsx-ai-factory/nvkr
api=repos/$repo/actions
scripts=$(dirname "$0")
usage="[NVKR-E-USAGE] usage: project-metrics.sh harvest|collect|scorecard OUTPUT_DIRECTORY"
case ${1:-} in harvest|collect|scorecard) ;; *) echo "$usage" >&2; exit 2 ;; esac
[[ -n ${2:-} ]] || { echo "$usage" >&2; exit 2; }
out=$2
trap 'echo "[NVKR-E-VERIFY-FAILED] project metrics failed at line $LINENO" >&2' ERR

metrics() {
  local filter=$1
  shift
  jq -L "$scripts" "$@" "include \"project-metrics\"; $filter"
}

# Requests are serial and read-only. Retry a dropped connection once,
# discarding any partial pages before passing the response to jq.
read_api() {
  if ! gh api "$@" < /dev/null > "$tmp/response" 2> "$tmp/request-error"; then
    cat "$tmp/request-error" >&2
    case $(< "$tmp/request-error") in
      *"unexpected EOF"*|*"connection reset"*|*"i/o timeout"*)
        gh api "$@" < /dev/null > "$tmp/response" ;;
      *) return 1 ;;
    esac
  fi
  cat "$tmp/response"
}

list_runs() {
  read_api --paginate "$api/workflows/$1/runs?per_page=100&created=$2" |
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
  read_api --paginate "$api/runs/$run/jobs?per_page=100" | metrics 'shards[]' -ser > "$tmp/shards"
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
      query+=' checkSuite{checkRuns(first:1){totalCount}
        gate:checkRuns(first:2,filterBy:{checkName:"gate"}){nodes{completedAt}}
        check:checkRuns(first:2,filterBy:{checkName:"check"}){nodes{conclusion}}}}}'
    done
    read_api graphql --raw-field "query=$query }" |
      metrics '.data[] | check_suite' -ec
  done
}

gate_runs() {
  local start end id attempt
  # The lookback week lists main pushes only; it seeds outage state and
  # falls outside every reported week.
  { metrics '$now | lookback_windows | @tsv "\(.)\t&event=push&branch=main"' -nr --argjson now "$now"
    metrics '$now | run_windows | @tsv' -nr --argjson now "$now"; } > "$tmp/windows"
  while IFS=$'\t' read -r start end filter; do
    list_runs merge-gate.yaml "$start..$end${filter:-}" |
      metrics '.[] | select((.event != "workflow_dispatch" and (.conclusion | verdict))
        or (.event == "push" and .head_branch == "main" and
            ((.conclusion | IN("timed_out","cancelled")) or .run_attempt > 1)))' -c
  done < "$tmp/windows" > "$tmp/runs"

  jq -sr 'map(.id) | range(0; length; 40) as $i | .[$i:$i+40] | join(" ")' "$tmp/runs" |
    check_suites > "$tmp/jobs"
  jq -r '.id as $id | range(1; .run_attempt) | [$id, .] | @tsv' "$tmp/runs" |
    while read -r id attempt; do
      read_api "$api/runs/$id/attempts/$attempt" |
        jq -ec --argjson id "$id" --argjson attempt "$attempt" \
          'select(.id == $id and .run_attempt == $attempt) | {id,run_attempt,head_sha,conclusion,updated_at}'
    done > "$tmp/attempts"
  metrics 'gate_facts($jobs; $attempts)' -sec --slurpfile jobs "$tmp/jobs" \
    --slurpfile attempts "$tmp/attempts" < "$tmp/runs"
}

# Page by update time, not creation: a months-old PR can enter the queue
# today. Page long timelines separately so a busy PR cannot lose removals.
# Updates can move a PR across a cursor. Read each number once; a PR that
# moved ahead of the cursor is picked up by the next weekly recomputation.
pull_requests() {
  local start cursor next number timeline query visited timeline_visited
  start=$(metrics '$now | weeks[0] | midnight' -nr --argjson now "$now")
  timeline='timelineItems(first:100,after:$timelineCursor,
    itemTypes:[ADDED_TO_MERGE_QUEUE_EVENT,REMOVED_FROM_MERGE_QUEUE_EVENT]){
      pageInfo{hasNextPage endCursor}
      nodes{__typename ... on AddedToMergeQueueEvent{createdAt}
            ... on RemovedFromMergeQueueEvent{createdAt reason}}}'
  query='query($cursor:String,$timelineCursor:String){
    repository(owner:"dsx-ai-factory",name:"nvkr"){
      pullRequests(first:50,after:$cursor,baseRefName:"main",orderBy:{field:UPDATED_AT,direction:DESC}){
        pageInfo{hasNextPage endCursor} nodes{number updatedAt createdAt mergedAt author{__typename}
          ready:timelineItems(first:1,itemTypes:[READY_FOR_REVIEW_EVENT]){nodes{... on ReadyForReviewEvent{createdAt}}}
          '"$timeline"'}}}}'
  cursor=null
  visited=$'\n'
  : > "$tmp/seen"
  : > "$tmp/merged"
  while :; do
    read_api graphql --raw-field "query=$query" --field "cursor=$cursor" |
      metrics '.data.repository.pullRequests | connection
        | if all(.nodes[]; (.number|positive) and (.updatedAt|timestamp)) then .
          else error("invalid pull request") end
        | .nodes |= (unique_by(.number) | map(select(.number as $n | $seen | index($n) == null)))' \
        -ec --slurpfile seen "$tmp/seen" > "$tmp/prs"
    jq '.nodes[].number' "$tmp/prs" >> "$tmp/seen"
    metrics 'merged_prs($start;$now)' -c --argjson start "$start" --argjson now "$now" \
      < "$tmp/prs" >> "$tmp/merged"
    metrics '.nodes[] | .number as $pr | .timelineItems | queue_events($pr;$start;$now)' \
      -c --argjson start "$start" --argjson now "$now" < "$tmp/prs"
    jq -r '.nodes[] | select(.timelineItems.pageInfo.hasNextPage)
      | [.number,.timelineItems.pageInfo.endCursor] | @tsv' "$tmp/prs" > "$tmp/overflow"
    while read -r number next; do
      timeline_visited=$'\n'
      while [[ -n $next ]]; do
        # A cursor seen earlier in this traversal would page forever.
        [[ $timeline_visited != *$'\n'"$next"$'\n'* ]] ||
          { echo "repeated timeline cursor for pull request #$number" >&2; false; }
        timeline_visited+=$next$'\n'
        read_api graphql --raw-field 'query=query($number:Int!,$timelineCursor:String!){
          repository(owner:"dsx-ai-factory",name:"nvkr"){pullRequest(number:$number){'"$timeline"'}}}' \
          --field "number=$number" --raw-field "timelineCursor=$next" |
          metrics '.data.repository.pullRequest.timelineItems | connection' -ec > "$tmp/more"
        metrics 'queue_events($pr;$start;$now)' -c --argjson pr "$number" \
          --argjson start "$start" --argjson now "$now" < "$tmp/more"
        next=$(jq -r 'select(.pageInfo.hasNextPage) | .pageInfo.endCursor' "$tmp/more")
      done
    done < "$tmp/overflow"
    cursor=$(metrics 'select(.pageInfo.hasNextPage and all(.nodes[]; (.updatedAt|timestamp) >= $start))
      | .pageInfo.endCursor' -r --argjson start "$start" < "$tmp/prs")
    if [[ -z $cursor ]]; then break; fi
    [[ $visited != *$'\n'"$cursor"$'\n'* ]] ||
      { echo "repeated pull request cursor" >&2; false; }
    visited+=$cursor$'\n'
  done
}

# Blame only removed parent lines. Multiple -L ranges let git walk a
# file's history once, even if a repair touched many separate hunks.
# A Git-detected rename is diffed blob to blob against its destination, so
# moving a file repairs nothing and only its edited lines count.
repair_lines() {
  local sha path line count expected actual cause meta src dst listed=
  local -a ranges moved
  while IFS= read -r -d '' sha && IFS= read -r -d '' path; do
    if [[ $sha != "$listed" ]]; then
      git -C "$scripts/.." diff --no-ext-diff --raw -z -M -l0 --diff-filter=R "$sha^" "$sha" > "$tmp/renames"
      listed=$sha
    fi
    moved=()
    while IFS= read -r -d '' meta && IFS= read -r -d '' src; do
      dst=
      if [[ ${meta##* } == [RC]* ]]; then IFS= read -r -d '' dst; fi
      if [[ ${meta##* } == R* && $src == "$path" ]]; then moved=("$dst"); fi
    done < "$tmp/renames"
    # Exact blobs: a destination pathspec could also match deleted files below it.
    if [[ ${#moved[@]} == 1 ]]; then
      git -C "$scripts/.." diff --no-ext-diff --no-textconv -U0 "$sha^:$path" "$sha:${moved[0]}" > "$tmp/diff"
    else
      git -C "$scripts/.." --literal-pathspecs diff --no-ext-diff --no-textconv --no-renames -U0 \
        "$sha^" "$sha" -- "$path" > "$tmp/diff"
    fi
    ranges=()
    expected=0
    while IFS= read -r line; do
      if [[ $line =~ ^@@\ -([0-9]+)(,([0-9]+))?\ \+ ]]; then
        count=${BASH_REMATCH[3]:-1}
        if [[ $count != 0 ]]; then
          ranges+=(-L "${BASH_REMATCH[1]},+$count")
          expected=$((expected + count))
        fi
      fi
    done < "$tmp/diff"
    if [[ ${#ranges[@]} == 0 && ${#moved[@]} == 1 ]]; then
      continue
    elif [[ ${#ranges[@]} == 0 ]]; then
      echo 'expected deleted lines in repair diff' >&2
      return 1
    fi
    git -C "$scripts/.." --literal-pathspecs blame --porcelain "${ranges[@]}" "$sha^" -- "$path" > "$tmp/lines"
    actual=0
    while IFS=' ' read -r cause _; do
      if [[ $cause =~ ^[0-9a-f]{40}$ ]]; then
        printf '%s %s\n' "$sha" "$cause"
        actual=$((actual + 1))
      fi
    done < "$tmp/lines"
    if [[ $actual != "$expected" ]]; then
      echo 'incomplete repair attribution' >&2
      return 1
    fi
  done
}

history() {
  local start main
  [[ $(git -C "$scripts/.." rev-parse --is-shallow-repository) == false ]] || { echo 'full history required' >&2; return 1; }
  main=$(git -C "$scripts/.." rev-parse --verify --end-of-options "${METRICS_MAIN_REF:-refs/remotes/origin/main}^{commit}") ||
    { echo 'cannot resolve main history' >&2; return 1; }
  start=$(metrics '$now | weeks[0] | midnight' -nr --argjson now "$now")
  git -C "$scripts/.." log --no-show-signature --first-parent --numstat --no-renames -z --format='%x00%H %ct %s' \
    --since-as-filter="@$start" "$main" |
    metrics 'changes($start;$now)' -Rsec --argjson start "$start" --argjson now "$now" > "$tmp/changes"
  jq -j 'select(.kind == "fix" or .kind == "revert") | .sha as $sha | .paths[] | $sha,"\u0000",.,"\u0000"' \
    "$tmp/changes" | repair_lines |
    jq -Rsc 'split("\n") | map(select(length > 0)) | group_by(.)[]
      | (.[0]|split(" ")) as $ids | {fix:$ids[0], cause:$ids[1], lines:length}' > "$tmp/blame"
}

daily_samples() {
  local start end id artifact name
  start=$(metrics '$now | weeks[0]' -nr --argjson now "$now")
  end=$(jq -nr --argjson t "$now" '$t|todateiso8601')
  # Scope artifact lookups to scheduled or dispatched producers on main. The same
  # workflow also runs weekly, so not every producer has a daily artifact.
  # Include producers whose latest attempt failed or is running: an earlier
  # attempt's artifact can still hold a valid sample.
  list_runs project-metrics.yml "${start}T00:00:00Z..$end&branch=main" |
    jq -r '.[] | select(.head_branch == "main"
      and (.event == "schedule" or .event == "workflow_dispatch")) | .id' > "$tmp/producers"
  while read -r id; do
    read_api --paginate "$api/runs/$id/artifacts?per_page=100" |
      metrics 'harvest_artifacts | .[] | [.id,.name] | @tsv' -sr > "$tmp/artifacts"
    while read -r artifact name; do
      gh run download "$id" -R "$repo" -n "$name" -D "$tmp/$id/$artifact" < /dev/null
      metrics 'if length == 1 then {artifact_id:$id, sample:(.[0] | daily)} else error("expected one harvest") end' \
        -sec --argjson id "$artifact" < "$tmp/$id/$artifact/ci-test-daily.json"
    done < "$tmp/artifacts"
  done < "$tmp/producers" |
    metrics 'latest_samples | map(select(.day >= $start and .day < ($now|day)))' \
      -sec --arg start "$start" --argjson now "$now"
}

collect() {
  local week thresholds="$scripts/../.github/project-metrics/thresholds.json"
  if [[ -e $out/public ]]; then
    echo "[NVKR-E-USAGE] $out already holds metrics; use a new METRICS_OUT directory" >&2
    exit 2
  fi
  mkdir "$out/public"
  jq -sec 'if length == 1 then .[0] else error("expected one thresholds file") end' \
    "$thresholds" > "$tmp/config"
  history
  gate_runs > "$tmp/gate.json"
  pull_requests > "$tmp/queue.jsonl"
  daily_samples > "$tmp/daily.json"
  metrics 'report($now; $gate[0]; $daily[0]; $queue; $merged; $changes; $blame)[]' \
    -ec --argjson now "$now" --slurpfile gate "$tmp/gate.json" --slurpfile queue "$tmp/queue.jsonl" \
    --slurpfile merged "$tmp/merged" --slurpfile changes "$tmp/changes" --slurpfile blame "$tmp/blame" \
    --slurpfile daily "$tmp/daily.json" \
    < "$tmp/config" > "$tmp/series"
  jq -r .week_start "$tmp/series" > "$tmp/weeks"
  while read -r week; do
    jq -e --arg week "$week" 'select(.week_start == $week)' "$tmp/series" > "$out/public/$week.json"
  done < "$tmp/weeks"
  metrics 'scorecard, "", ($config[0] | limits)' -ser --slurpfile config "$tmp/config" \
    < "$tmp/series" > "$out/public/summary.txt"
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
    if [[ -e $out/ci-test-daily.json ]]; then
      echo "[NVKR-E-USAGE] $out/ci-test-daily.json already exists; set METRICS_OUT to a new directory" >&2
      exit 2
    fi
    harvest > "$tmp/daily"
    mv -n "$tmp/daily" "$out/ci-test-daily.json"
    [[ ! -e $tmp/daily ]] || { echo "[NVKR-E-USAGE] $out/ci-test-daily.json already exists" >&2; exit 2; }
    ;;
  collect) collect ;;
  *) echo '[NVKR-E-USAGE] expected harvest, collect or scorecard' >&2; exit 2 ;;
esac
