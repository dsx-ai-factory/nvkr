# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

include "project-metrics-gate";
include "project-metrics-rules";
include "project-metrics-flow";

def midnight: . + "T00:00:00Z" | fromdateiso8601;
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
        and (.head_sha | test("^[0-9a-f]{40}$"))
        and has("head_branch") and (.head_branch == null or (.head_branch | type == "string"))
        and has("conclusion")
        and (.event | IN("push","merge_group","pull_request","workflow_dispatch","schedule"))
        and ((.status == "completed" and (.conclusion | conclusion)) or
             ((.status | IN("action_required","queued","requested","waiting","pending","in_progress"))
               and .conclusion == null))
        then {id,run_attempt,created_at,updated_at,event,conclusion,head_branch,head_sha}
        else error("invalid workflow run") end);

def last_green:
  map(select(.event == "push" and .head_branch == "main" and .conclusion == "success"))
  | max_by(.created_at, .id);

# Keep every search below the weekly volume, with inclusive, disjoint UTC
# endpoints. Stop at the same cutoff even if collection crosses midnight.
def run_windows:
  . as $now | range(weeks[0] | midnight; $now + 1; 86400) as $start
  | [($start | todateiso8601), ([$now, $start + 86399] | min | todateiso8601)];

# Per-attempt names make gh's download unambiguous. Each attempt samples the
# day before it started, so read every retained attempt.
def harvest_artifacts:
  pages(.artifacts)
  | map(select(.name | test("^project-metrics-ci-tests-[1-9][0-9]*$"))
      | if (.expired | type) != "boolean" then error("invalid artifact expiry") else . end
      | select(.expired == false));

def latest_samples:
  group_by(.sample.day) | map(max_by(.artifact_id) | .sample);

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
      | ($by_id[.id|tostring]) as $suite
      | ($history[.id|tostring] // [] | sort_by(.run_attempt)) as $earlier
      | if ($suite.jobs | count_value | not) then error("missing check suite")
        elif ([$earlier[].run_attempt] != [range(1; .run_attempt)]) or
          any($earlier[]; .head_sha != $run.head_sha or (.conclusion | conclusion | not))
        then error("invalid earlier attempts")
        else . + {jobs:$suite.jobs, earlier_failed:any($earlier[];
                       .conclusion == "failure" or .conclusion == "timed_out")}
          | timing($suite; $earlier) end);

def daily:
  if (.day | midnight | day) != .day then error("invalid harvest day")
  elif has("run_id") and .run_id == null and keys == ["day","run_id"] then .
  elif (.run_id | positive) and (.tests_top | positive) and (.tests_top_skip | count_value)
    and (.tests_top_fail | count_value) and .tests_top_skip + .tests_top_fail <= .tests_top
    and (.package_seconds_sum | count_value) and (.failures | type == "array")
  then . else error("invalid daily test summary") end;

def median: if length > 0 then sort | (length / 2 | floor) as $i | if length % 2 == 1 then .[$i] else (.[$i - 1] + .[$i]) / 2 end else null end;

def weekly($now; $gate; $harvests; $drop):
  ($gate | map(select((.event | IN("push","pull_request","merge_group"))
                      and .jobs > 0 and (.conclusion | verdict)))) as $finished
  | ($harvests | map(daily | select(.run_id != null))) as $samples
  | if ($finished | length) == 0 or ($samples | length) == 0 then error("empty gate or test series")
    elif ($samples | unique_by(.day) | length) != ($samples | length) then error("duplicate sample")
    elif ($drop | count_value | not) then error("invalid test drop threshold") else . end
  | [ ($now | weeks[]) as $w
      | ($finished | map(select((.created_at | fromdateiso8601 | week_start) == $w))) as $runs
      | ($runs | map(select(.conclusion == "success" and .earlier_failed)) | length) as $green
      | ($samples | map(select((.day | midnight | week_start) == $w))) as $days
      # Lost streams cannot be recovered after retention. Keep the pooled
      # observations, and flag gaps without hiding the independent rerun rate.
      | ([$runs[] | select(.event == "push" and .head_branch == "main" and .conclusion == "success")
          | .created_at[:10] | select(. < ($now | day))] | unique - [$days[].day] | length) as $missing
      | ($days | map(.tests_top) | add // 0) as $n
      | ($days | map(.tests_top_skip) | add // 0) as $skips
      | {week_start:$w, in_progress:($w == ($now | week_start)),
         rerun_to_green_rate:{week_start:$w, value:ratio($green; $runs|length),
                              n:($runs|length), reruns_to_green:$green},
         ci_skipped_test_share:{week_start:$w, value:ratio($skips; $n), n:$n,
                                days:($days|length), skipped:$skips,
                                missing_days:$missing, incomplete:($missing > 0)},
         ci_top_level_tests:($days | map(.tests_top) | median),
         ci_package_seconds:($days | map(.package_seconds_sum) | median)} ]
  | . as $series | [range(length) as $i
      | $series[$i] | $series[$i-1].ci_top_level_tests as $prev
      | .test_count_drop = ($i > 0 and (.in_progress | not) and $prev != null and
          .ci_top_level_tests != null and .ci_top_level_tests * 100 < $prev * (100 - $drop))];

def names: {
  pr_cycle_hours_p75:"PR cycle p75 (business hours)",
  repair_rate_14d:"Share of changes repaired",
  pr_code_gate_minutes_p90:"Code PR gate p90 (min)",
  merge_queue_pr_ejection_rate:"Queue ejection rate",
  main_red_rate:"Main first-attempt failure rate",
  main_mttr_minutes:"Time to restore main p90 (min)",
  rerun_to_green_rate:"Green after failure",
  ci_skipped_test_share:"Top-level tests skipped"
};

def report($now; $gate; $harvests; $queue; $merged; $changes; $blame):
  . as $cfg
  | if (.alerting.burn_in_weeks | positive_integer | not)
       or (.rules.main_red_open_episode_minutes.value | positive_integer | not)
    then error("invalid reporting rules") else . end
  | weekly($now; $gate; $harvests; .rules.ci_top_level_tests_max_drop_pct.value)
  | gate_series($now; $gate; $queue; $cfg.rules.main_red_open_episode_minutes.value)
  | flow_series($now; $cfg.parameters; $merged; $changes; $blame)
  | evaluate($cfg.metrics; names)
  | map(.burn_in_weeks = $cfg.alerting.burn_in_weeks);

def display: if . == null then "—" else tostring end;
def reading:
  (.value|display) + (if .incomplete then " (incomplete)" elif .open then " (open)"
                      elif .provisional then " (provisional)" else "" end);

# The latest non-provisional week starts a new reporting period for this
# measure. A later provisional breach can supersede its transition.
def summary_transition($key):
  reduce (.[:-1][][$key]) as $point (null;
    if $point.changed then $point
    elif $point.provisional then .
    else null end);

def overview:
  sort_by(.week_start) as $weeks
  | "## Project metrics", "",
  "Report only. Burn-in: \($weeks[-1].burn_in_weeks) full weeks. Values are ratios unless marked in hours or minutes.", "",
  "| Measure | Week of \($weeks[-2].week_start) | n | State | Previous | Judged week | Four full weeks, oldest first | In progress |",
  "| --- | ---: | ---: | --- | --- | --- | --- | ---: |",
  (names | to_entries[] | .key as $key | $weeks[-2][$key] as $p
   | ($weeks | summary_transition($key)) as $transition
   | "| \(.value) | \($p|reading) | \($p.n) | \($p.state|display)\(if $transition then " (changed)" else "" end) | " +
     "\($transition.previous_state // $p.previous_state | display) | \($p.judged_week|display) | " +
     "\([$weeks[-5:-1][][$key]|reading]|join(" / ")) | \($weeks[-1][$key]|reading) |"),
  "", ($weeks[-2] | "Creation to merge p75: \(.pr_cycle_hours_p75.calendar_from_creation_p75|display) calendar hours. " +
    "Repaired within \(.repair_rate_14d.window_days) days: \(.repair_rate_14d.repaired) of \(.repair_rate_14d.n). " +
    "Fix and revert share: \(.repair_rate_14d.fix_revert_share|display). " +
    "Provisional weeks can raise a warning but cannot clear one."),
  "", ($weeks[-2].pr_code_gate_minutes_p90 |
    "Last full week: code gate p50 \(.p50|display) min; all paths p90 \(.all_paths_p90|display) min; " +
    "runs missing a named job: \(.untimed); canceled pushes: \($weeks[-2].main_red_rate.canceled)."),
  "", ($weeks[-2].merge_queue_pr_ejection_rate |
    "Queue: \(.ejections) failed-check removals across \(.removed_prs) pull requests; " +
    "\(.manual_removals) manual removals; \(.conflict_prs) pull requests removed for conflicts."),
  ($weeks[].main_mttr_minutes | select(.open) |
    "Main still red: \(if .open_known then "" else "at least " end)\(.open_minutes) minutes\(if .over_limit then " (over limit)" else "" end).");

def reliability:
  "## Merge Gate reliability", "",
  "| Week (UTC) | Green after failure / finished | Rate | Skipped / tests | Share | Days | Missing days | Median tests |",
  "| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |",
  (sort_by(.week_start)[] | .rerun_to_green_rate as $r | .ci_skipped_test_share as $s
   | "| \(.week_start)\(if .in_progress then " (in progress)" else "" end) | \($r.reruns_to_green) / \($r.n) | \($r.value|display) | " +
     "\($s.skipped) / \($s.n) | \($s.value|display)\(if $s.incomplete then " (incomplete)" else "" end) | \($s.days) | \($s.missing_days) | " +
     "\(.ci_top_level_tests|display)\(if .test_count_drop then " (drop)" else "" end) |");

def scorecard: overview, "", reliability;

# Render the same limits used to judge the series. The guide links to the
# configuration rather than maintaining a second table of numbers.
def limits:
  def threshold:
    if .op == "between" then "\(.low) to \(.high)" else "\(.op) \(.value)" end;
  . as $cfg
  | "### Weekly thresholds", "",
  "| Measure | Healthy | Warning | Minimum n |",
  "| --- | ---: | ---: | ---: |",
  (names | to_entries[] | $cfg.metrics[.key] as $m
   | "| \(.value) | `\($m.healthy|threshold)` | `\($m.warning|threshold)`" +
     (if $m.warning.consecutive_weeks then " for \($m.warning.consecutive_weeks) weeks" else "" end) +
     " | \($m.min_n) |");
