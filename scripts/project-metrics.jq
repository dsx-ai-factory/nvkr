# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

def day: strftime("%Y-%m-%d");
def midnight: . + "T00:00:00Z" | fromdateiso8601;
def week_start:
  . - (((gmtime[6] + 6) % 7) * 86400) | day;
def weeks:
  (week_start | midnight) as $monday
  | [range(-5; 1) | $monday + . * 604800 | day];
def count_value: type == "number" and . >= 0 and floor == .;
def positive: count_value and . > 0;
def verdict: . == "success" or . == "failure";
def conclusion:
  IN("success","failure","timed_out","action_required","cancelled","neutral",
     "skipped","stale","startup_failure");

# A filtered Actions run search can stop at 1,000 rows even with pagination.
def pages(field):
  .[0].total_count as $n
  | if ($n | count_value) and all(.[]; .total_count == $n and (field | type == "array"))
    then [ .[] | field[] ]
    else error("invalid Actions page") end
  | if length == $n and (unique_by(.id) | length) == $n and all(.[]; .id | positive)
    then . else error("incomplete or duplicate Actions results") end;

def runs:
  pages(.workflow_runs)
  | map(if (.run_attempt | positive) and (.created_at | fromdateiso8601)
        and (.head_sha | test("^[0-9a-f]{40}$")) and (.head_branch | type == "string")
        and (.event | IN("push","merge_group","pull_request","workflow_dispatch","schedule"))
        and ((.status == "completed" and (.conclusion | conclusion)) or
             ((.status | IN("queued","requested","waiting","pending","in_progress")) and .conclusion == null))
        then {id,run_attempt,created_at,event,conclusion,head_branch,head_sha}
        else error("invalid workflow run") end);

def last_green:
  map(select(.event == "push" and .head_branch == "main" and .conclusion == "success"))
  | max_by(.created_at, .id);

def shards:
  pages(.jobs)
  | map(select(.name | startswith("tests ("))
      | if .conclusion == "success" and (.name | test("^tests \\([a-z0-9_-]+, [0-9]+\\)$"))
        then .name | capture("^tests \\((?<group>[a-z0-9_-]+), (?<index>[0-9]+)\\)$")
          | "merge-gate-tests-\(.group)-\(.index)"
        else error("invalid test shard") end)
  | if length > 0 and length == (unique | length) then sort else error("missing or duplicate test shards") end;

# Use the latest attempt's jobs, but inspect every earlier attempt of the
# same run. Approval waits and cancellations alone are not failed verdicts.
def gate_facts($jobs; $attempts):
  INDEX($jobs[]; .id) as $by_id
  | ($attempts | group_by(.id) | INDEX(.[]; .[0].id)) as $history
  | map(. as $run
      | ($by_id[.id|tostring].jobs) as $checks
      | ($history[.id|tostring] // [] | sort_by(.run_attempt)) as $earlier
      | if ($checks | type) != "array" then error("missing check suite")
        elif ([$earlier[].run_attempt] != [range(1; .run_attempt)]) or
          any($earlier[]; .head_sha != $run.head_sha or (.conclusion | conclusion | not))
        then error("invalid earlier attempts")
        else . + {jobs:($checks|length), earlier_failed:any($earlier[];
                       .conclusion == "failure" or .conclusion == "timed_out")} end);

def daily:
  if (.day | midnight | day) != .day then error("invalid harvest day")
  elif has("run_id") and .run_id == null and keys == ["day","run_id"] then .
  elif (.run_id | positive) and (.tests_top | positive) and (.tests_top_skip | count_value)
    and (.tests_top_fail | count_value) and .tests_top_skip + .tests_top_fail <= .tests_top
    and (.package_seconds_sum | count_value) and (.failures | type == "array")
  then . else error("invalid daily test summary") end;

def ratio($num; $den):
  if $den > 0 then ($num * 1000 / $den | round) / 1000 else null end;
def median: if length > 0 then sort | .[((length - 1) / 2 | round)] else null end;

def weekly($now; $gate; $harvests; $drop):
  ($gate | map(select((.event | IN("push","pull_request","merge_group"))
                      and .jobs > 0 and (.conclusion | verdict)))) as $finished
  | ($harvests | map(daily | select(.run_id != null))) as $samples
  | if ($finished | length) == 0 or ($samples | length) == 0 then error("empty gate or test series")
    elif ($samples | unique_by(.day) | length) != ($samples | length) then error("duplicate sample")
    elif ($drop | count_value | not) then error("invalid test drop threshold") else . end
  # Do not expect artifacts before the first harvest or for today. After
  # startup a missing harvest on a green push day would bias the pooled rate.
  | ($harvests | map(.day)) as $days_seen
  | ($days_seen | min) as $first
  | if any($finished[]; .event == "push" and .head_branch == "main" and .conclusion == "success"
           and (.created_at[:10] as $d | $d >= $first and $d < ($now | day) and ($days_seen | index($d) == null)))
    then error("missing daily harvest") else . end
  | [ ($now | weeks[]) as $w
      | ($finished | map(select((.created_at | fromdateiso8601 | week_start) == $w))) as $runs
      | ($runs | map(select(.conclusion == "success" and .earlier_failed)) | length) as $green
      | ($samples | map(select((.day | midnight | week_start) == $w))) as $days
      | ($days | map(.tests_top) | add // 0) as $n
      | ($days | map(.tests_top_skip) | add // 0) as $skips
      | {week_start:$w, in_progress:($w == ($now | week_start)),
         rerun_to_green_rate:{week_start:$w, value:ratio($green; $runs|length),
                              n:($runs|length), reruns_to_green:$green},
         ci_skipped_test_share:{week_start:$w, value:ratio($skips; $n), n:$n,
                                days:($days|length), skipped:$skips},
         ci_top_level_tests:($days | map(.tests_top) | median),
         ci_package_seconds:($days | map(.package_seconds_sum) | median)} ]
  | . as $series | [range(length) as $i
      | $series[$i] | $series[$i-1].ci_top_level_tests as $prev
      | .test_count_drop = ($i > 0 and (.in_progress | not) and $prev != null and
          .ci_top_level_tests != null and .ci_top_level_tests * 100 < $prev * (100 - $drop))];

def scorecard:
  def display: if . == null then "—" else tostring end;
  "## Merge Gate reliability", "",
  "| Week (UTC) | Green after failure / finished | Rate | Skipped / tests | Share | Days | Median tests |",
  "| --- | ---: | ---: | ---: | ---: | ---: | ---: |",
  (sort_by(.week_start)[] | .rerun_to_green_rate as $r | .ci_skipped_test_share as $s
   | "| \(.week_start)\(if .in_progress then " (in progress)" else "" end) | \($r.reruns_to_green) / \($r.n) | \($r.value|display) | \($s.skipped) / \($s.n) | \($s.value|display) | \($s.days) | \(.ci_top_level_tests|display)\(if .test_count_drop then " (drop)" else "" end) |");
