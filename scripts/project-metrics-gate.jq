# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

def timestamp: sub("\\.[0-9]+Z$"; "Z") | fromdateiso8601;
def day: strftime("%Y-%m-%d");
def week_start: . - (((gmtime[6] + 6) % 7) * 86400) | day;
def ratio($num; $den):
  if $den > 0 then ($num * 1000 / $den | round) / 1000 else null end;
def percentile($p):
  if length == 0 then null else sort | .[((length - 1) * $p / 100 | round)] end;
def minutes: (. / 60 * 10 | round) / 10;

def check_suite:
  {id:.databaseId, jobs:.checkSuite.checkRuns.totalCount,
   gate:.checkSuite.gate.nodes, check:.checkSuite.check.nodes}
  | if (.id | type != "number") or any(.gate,.check; type != "array" or length > 1 or any(.[]; type != "object"))
       or .jobs < ((.gate|length) + (.check|length))
    then error("missing or ambiguous check suite") else . end;

def timing($suite; $earlier):
  . as $r
  | if .event == "pull_request" and .run_attempt == 1 and .jobs > 0
       and (.conclusion | IN("success","failure")) then
      if ($suite.gate | length) != 1 or ($suite.check | length) != 1
         or ($suite.check[0].conclusion | IN("SUCCESS","FAILURE","CANCELLED","TIMED_OUT","SKIPPED",
             "ACTION_REQUIRED","NEUTRAL","STALE","STARTUP_FAILURE") | not)
      then error("missing or ambiguous gate/check job") else . end
      | .code = ($suite.check[0].conclusion != "SKIPPED")
      | .gate_seconds = (($suite.gate[0].completedAt | timestamp) - (.created_at | timestamp))
      | if .gate_seconds < 0 then error("gate ended before run creation") else . end
    elif .event == "push" and .head_branch == "main" and .jobs > 0 then
      .first_conclusion = ($earlier[0].conclusion // .conclusion)
      | .done = (if .run_attempt == 1 then ($suite.gate[0].completedAt // .updated_at)
                 else .updated_at end | timestamp)
      | .first_done = (if $r.run_attempt == 1 then .done else ($earlier[0].updated_at | timestamp) end)
    else . end;

def connection:
  if (.nodes | type) != "array" or (.pageInfo.hasNextPage | type) != "boolean"
    or (.pageInfo.hasNextPage and (.nodes | length) == 0)
    or (.pageInfo.hasNextPage and (.pageInfo.endCursor | type != "string" or length == 0))
  then error("invalid GraphQL connection") else . end;

def queue_events($number; $start; $now):
  connection | .nodes[]
  | (.createdAt | timestamp) as $t
  | select($start <= $t and $t <= $now)
  | if .__typename == "AddedToMergeQueueEvent" then {pr:$number, t:$t, kind:"added"}
    elif .__typename == "RemovedFromMergeQueueEvent" and (.reason | type == "string" and length > 0)
    then {pr:$number, t:$t, kind:"removed", reason:(.reason|ascii_downcase)}
    else error("invalid queue event") end;

# A failure behind a bad entry can fail every run in a merge group. Only
# timeline removals for failed checks count as ejections, once per PR.
def queue_point($w):
  ([.[] | select(.kind == "added") | .pr] | unique | length) as $n
  | [.[] | select(.reason == "failed_checks")] as $failed
  | ($failed | unique_by(.pr) | length) as $out
  | {week_start:$w, value:ratio($out; $n), n:$n, ejected_prs:$out, ejections:($failed|length),
     manual_removals:([.[]|select(.reason == "manual")]|length),
     conflict_prs:([.[]|select(.reason == "merge_conflict")|.pr]|unique|length)};

# Walk runs in creation order across week boundaries. A rerun can both
# open and close an episode. Cancellation neither restores nor starts one.
def episodes:
  reduce (sort_by(.created_at, .id)[]) as $r ({closed:[]};
    if .open == null and ($r.first_conclusion | IN("failure","timed_out"))
    then .open = $r.first_done else . end
    | if .open != null and $r.conclusion == "success" then
        .closed += [{start:.open, minutes:([0, $r.done - .open] | max | minutes)}]
        | .open = null
      else . end);

def gate_series($now; $gate; $queue; $open_limit):
  ($gate | map(select(.event == "push" and .head_branch == "main" and .jobs > 0
                       and (.first_conclusion | IN("success","failure","timed_out"))))) as $main
  | ($main | episodes) as $eps
  | ($gate | map(select(.gate_seconds != null))) as $verdicts
  | map(.week_start as $w
      | ($verdicts | map(select((.created_at | timestamp | week_start) == $w and .code))) as $code
      | ($queue | map(select((.t | week_start) == $w))) as $events
      | ($main | map(select((.created_at | timestamp | week_start) == $w))) as $pushes
      | ($pushes | map(select(.first_conclusion != "success")) | length) as $red
      | ($eps.closed | map(select((.start | week_start) == $w))) as $restored
      | ($eps.open != null and ($eps.open | week_start) == $w) as $open
      | .pr_code_gate_minutes_p90 = {week_start:$w, n:($code|length),
          value:($code | map(.gate_seconds) | percentile(90) | if . != null then minutes else null end)}
      | .merge_queue_pr_ejection_rate = ($events | queue_point($w))
      | .main_red_rate = {week_start:$w, n:($pushes|length), red_runs:$red, value:ratio($red; $pushes|length)}
      | .main_mttr_minutes = {week_start:$w, n:($restored|length), open:$open,
          value:($restored | map(.minutes) | percentile(90))}
      | if $open then
          .main_mttr_minutes.open_minutes = ($now - $eps.open | minutes)
          | .main_mttr_minutes.over_limit = ($now - $eps.open > $open_limit * 60)
        else . end);
