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
      | .canceled = any($earlier[].conclusion, .conclusion; . == "cancelled")
      | .done = (if .run_attempt == 1 then ($suite.gate[0].completedAt // .updated_at)
                 else .updated_at end | timestamp)
      # Completed attempts in order. A canceled attempt neither starts nor ends an outage.
      | .attempts = ([($earlier[] | {conclusion, t:(.updated_at | timestamp)}), {conclusion, t:.done}]
                     | map(select(.conclusion | IN("success","failure","timed_out"))))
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
# The rate counts this week's entrants removed after that entry ($all carries
# entry_week); ejections and removed_prs count this week's removals.
def queue_point($w; $all):
  ([.[] | select(.kind == "added") | .pr] | unique) as $entered
  | ($entered | length) as $n
  | [.[] | select(.reason == "failed_checks")] as $failed
  | ([$all[] | select(.reason == "failed_checks" and .entry_week == $w) | .pr] | unique
     | map(select(IN($entered[]))) | length) as $out
  | {week_start:$w, value:ratio($out; $n), n:$n, ejected_prs:$out, ejections:($failed|length),
     removed_prs:($failed | unique_by(.pr) | length),
     manual_removals:([.[]|select(.reason == "manual")]|length),
     conflict_prs:([.[]|select(.reason == "merge_conflict")|.pr]|unique|length)};

# Walk all attempts by completion time across runs and week boundaries, with
# run creation order breaking ties. Main follows its newest push: an attempt of
# a run older than one already seen is superseded. The first failure opens an
# episode and the next green attempt, even a rerun, closes it.
# Main may already be red when the window opens: an outage with no earlier
# green run in the window has an unknown start and no exact duration.
def episodes:
  [sort_by(.created_at, .id) | to_entries[] | .key as $run | .value.attempts[] | .run = $run]
  | reduce (sort_by(.t)[]) as $a ({closed:[], green:false, latest:-1};
    if $a.run < .latest then .
    else .latest = $a.run
      | if $a.conclusion == "success" then
          (if .open != null then
             .closed += [{start:.open, known, minutes:($a.t - .open | minutes)}]
           else . end)
          | .open = null | .green = true
        elif .open == null then .open = $a.t | .known = .green
        else . end
    end);

def gate_series($now; $gate; $queue; $open_limit):
  ($gate | map(select(.event == "push" and .head_branch == "main" and .jobs > 0))) as $main
  | ($main | episodes) as $eps
  # Attribute each failed-check removal to its PR's latest earlier entry.
  | ($queue | map(. as $e | if .reason == "failed_checks" then
      .entry_week = ([$queue[] | select(.pr == $e.pr and .kind == "added" and .t <= $e.t) | .t] | max
                     | if . == null then null else week_start end)
    else . end)) as $queue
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
      | .merge_queue_pr_ejection_rate = ($events | queue_point($w; $queue))
      | .main_red_rate = {week_start:$w, n:($pushes|length), red_runs:$red, value:ratio($red; $pushes|length),
          canceled:([$runs[] | select(.canceled)]|length)}
      | ($restored | map(select(.known))) as $timed_restores
      | .main_mttr_minutes = {week_start:$w, n:($timed_restores|length), open:$open,
          unknown_start:(($restored|length) - ($timed_restores|length)),
          incomplete:($timed_restores != $restored),
          value:($timed_restores | map(.minutes) | percentile(90))}
      | if $open then
          ([0, $now - $eps.open] | max) as $elapsed
          | .main_mttr_minutes.open_minutes = ($elapsed | minutes)
          | .main_mttr_minutes.over_limit = ($elapsed > $open_limit * 60)
          # Main red since before the window: the open reading is a lower bound.
          | .main_mttr_minutes.open_known = $eps.known
          | .main_mttr_minutes.incomplete = (.main_mttr_minutes.incomplete or ($eps.known | not))
        else . end);
