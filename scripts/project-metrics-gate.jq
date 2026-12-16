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
def gate_minutes($p):
  map(.gate_seconds) | percentile($p) | if . != null then minutes else null end;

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
      # A PR can rename a job in its own workflow. Count that run separately
      # from malformed check suites, which still fail collection.
      if $suite.gate == [] or $suite.check == [] then .untimed = true
      elif ($suite.check[0].conclusion | IN("SUCCESS","FAILURE","CANCELLED","TIMED_OUT","SKIPPED",
             "ACTION_REQUIRED","NEUTRAL","STALE","STARTUP_FAILURE") | not)
      then error("invalid check conclusion")
      else .code = ($suite.check[0].conclusion != "SKIPPED")
        | .gate_seconds = (($suite.gate[0].completedAt | timestamp) - (.created_at | timestamp))
        | if .gate_seconds < 0 then error("gate ended before run creation") else . end
      end
    elif .event == "push" and .head_branch == "main" and .jobs > 0 then
      .first_conclusion = ($earlier[0].conclusion // .conclusion)
      | .done = (if .run_attempt == 1 then ($suite.gate[0].completedAt // .updated_at)
                 else .updated_at end | timestamp)
      # The earliest failed attempt starts an outage, even after a canceled first attempt.
      | .failed_done = ([($earlier[] | select(.conclusion | IN("failure","timed_out")) | .updated_at | timestamp),
                         (select(.conclusion | IN("failure","timed_out")) | .done)] | first)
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
# Main may already be red when the window opens: an outage with no earlier
# green run in the window has an unknown start and no exact duration.
def episodes:
  reduce (sort_by(.created_at, .id)[]) as $r ({closed:[], green:false};
    if .open == null and $r.failed_done != null
    then .open = $r.failed_done | .known = .green else . end
    | if $r.conclusion == "success" then
        (if .open != null then
           .closed += [{start:.open, known, minutes:([0, $r.done - .open] | max | minutes)}]
         else . end)
        | .open = null | .green = true
      else . end);

def gate_series($now; $gate; $queue; $open_limit):
  ($gate | map(select(.event == "push" and .head_branch == "main" and .jobs > 0))) as $main
  | ($main | episodes) as $eps
  | ($gate | map(select(.gate_seconds != null or .untimed))) as $verdicts
  | map(.week_start as $w
      | ($verdicts | map(select((.created_at | timestamp | week_start) == $w))) as $prs
      | ($prs | map(select(.untimed | not))) as $timed
      | ($timed | map(select(.code))) as $code
      | ($queue | map(select((.t | week_start) == $w))) as $events
      | ($main | map(select((.created_at | timestamp | week_start) == $w))) as $runs
      | ($runs | map(select(.first_conclusion | IN("success","failure","timed_out")))) as $pushes
      | ($pushes | map(select(.first_conclusion != "success")) | length) as $red
      | ($eps.closed | map(select((.start | week_start) == $w))) as $restored
      | ($eps.open != null and ($eps.open | week_start) == $w) as $open
      | .pr_code_gate_minutes_p90 = {week_start:$w, n:($code|length),
          value:($code | gate_minutes(90)), p50:($code | gate_minutes(50)),
          all_paths_p90:($timed | gate_minutes(90)), untimed:(($prs|length) - ($timed|length))}
      | .merge_queue_pr_ejection_rate = ($events | queue_point($w))
      | .main_red_rate = {week_start:$w, n:($pushes|length), red_runs:$red, value:ratio($red; $pushes|length),
          canceled:([$runs[] | select(.first_conclusion == "cancelled" or .conclusion == "cancelled")]|length)}
      | ($restored | map(select(.known))) as $timed_restores
      | .main_mttr_minutes = {week_start:$w, n:($timed_restores|length), open:$open,
          unknown_start:(($restored|length) - ($timed_restores|length)),
          incomplete:($timed_restores != $restored),
          value:($timed_restores | map(.minutes) | percentile(90))}
      | if $open then
          ([0, $now - $eps.open] | max) as $elapsed
          | .main_mttr_minutes.open_minutes = ($elapsed | minutes)
          | .main_mttr_minutes.over_limit = ($elapsed > $open_limit * 60)
        else . end);
