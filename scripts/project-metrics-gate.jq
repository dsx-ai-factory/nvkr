# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

def timestamp: sub("\\.[0-9]+Z$"; "Z") | fromdateiso8601;
def day: strftime("%Y-%m-%d");
def week_start: . - (((gmtime[6] + 6) % 7) * 86400) | day;
# Keep full precision for threshold comparisons; the scorecard rounds.
def ratio($num; $den):
  if $den > 0 then $num / $den else null end;
def percentile($p):
  if length == 0 then null else sort | .[((length - 1) * $p / 100 | round)] end;
def minutes: . / 60;
def gate_minutes($p):
  map(.gate_seconds) | percentile($p) | if . != null then minutes else null end;

def check_suite:
  {id:.databaseId, jobs:.checkSuite.checkRuns.totalCount,
   gate:.checkSuite.gate.nodes, check:.checkSuite.check.nodes}
  | if (.id | type != "number") or any(.gate,.check; type != "array" or length > 1 or any(.[]; type != "object"))
       or .jobs < ((.gate|length) + (.check|length))
    then error("missing or ambiguous check suite") else . end;

# Input: a run with its check suite in .suite and earlier attempts in
# .earlier; both are removed. Plain input keeps jq 1.8 from aborting on a
# nested call with bound arguments.
def timing:
  .suite as $suite | .earlier as $earlier | del(.suite, .earlier)
  | if .event == "pull_request" and .run_attempt == 1 and .jobs > 0
       and (.conclusion | IN("success","failure")) then
      # A PR can rename a job in its own workflow. Count that run separately
      # from malformed check suites, which still fail collection: a present
      # check job must carry a known conclusion even when the gate job is missing.
      if $suite.check != [] and ($suite.check[0].conclusion | IN("SUCCESS","FAILURE","CANCELLED","TIMED_OUT",
             "SKIPPED","ACTION_REQUIRED","NEUTRAL","STALE","STARTUP_FAILURE") | not)
      then error("invalid check conclusion")
      # A present gate job must still carry a valid completion time.
      elif $suite.gate == [] or $suite.check == [] then
        ($suite.gate | map(.completedAt | timestamp)) as $_ | .untimed = true
      else .code = ($suite.check[0].conclusion != "SKIPPED")
        | .gate_done = ($suite.gate[0].completedAt | timestamp)
        | .gate_seconds = (.gate_done - (.created_at | timestamp))
        | if .gate_seconds < 0 then error("gate ended before run creation") else . end
      end
    elif .event == "push" and .head_branch == "main" and .jobs > 0 then
      .first_conclusion = ($earlier[0].conclusion // .conclusion)
      | .done = (if .run_attempt == 1 then ($suite.gate[0].completedAt // .updated_at)
                 else .updated_at end | timestamp)
      | .first_done = (if .run_attempt == 1 then .done else ($earlier[0].updated_at | timestamp) end)
      # The earliest green completion still restores main if a later rerun
      # of the same run is in progress or fails.
      | .restored = ([($earlier[] | select(.conclusion == "success") | .updated_at | timestamp),
                      (if .conclusion == "success" then .done else empty end)] | min)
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
    # GitHub declares the removal reason nullable. A null reason is a removal
    # of no known kind; any other non-string reason is malformed.
    elif .__typename == "RemovedFromMergeQueueEvent" and (.reason == null or (.reason | type == "string" and length > 0))
    then {pr:$number, t:$t, kind:"removed", reason:(.reason | if . == null then null else ascii_downcase end)}
    else error("invalid queue event") end;

# A failure behind a bad entry can fail every run in a merge group. Only
# timeline removals for failed checks count as ejections, once per PR. The
# entry a removal follows owns it, so the week a PR enters the queue owns
# its later ejection and the rate is at most 1.
def queue_point($w):
  . as $all
  | (map(select(.kind == "added" and (.t | week_start) == $w))
     | group_by(.pr) | map({pr:.[0].pr, t:(map(.t) | min), last:(map(.t) | max)})) as $entrants
  | ($entrants | map(. as $e
      | ([$all[] | select(.kind == "added" and .pr == $e.pr and .t > $e.last) | .t] | min) as $next
      | select(any($all[]; .reason == "failed_checks" and .pr == $e.pr and .t >= $e.t
                           and ($next == null or .t < $next))))
    | length) as $out
  | map(select((.t | week_start) == $w)) as $events
  | [$events[] | select(.reason == "failed_checks")] as $failed
  | {week_start:$w, value:ratio($out; $entrants | length), n:($entrants | length), ejected_prs:$out,
     ejections:($failed|length),
     manual_removals:([$events[]|select(.reason == "manual")]|length),
     conflict_prs:([$events[]|select(.reason == "merge_conflict")|.pr]|unique|length)};

# Order failures and restorations by completion, not run creation: a later
# push can restore main before an earlier push's rerun ends. Only a green
# completion of the newest failed push, or of a later one, restores main, and
# a failure of a push older than a green one does not reopen it. Verdicts
# after the report cutoff are not yet known. Cancellation neither restores
# nor starts an episode.
def episodes($now):
  [.[] | [.created_at, .id] as $order
     | (select(.first_conclusion | IN("failure","timed_out")) | {t:.first_done, order:$order, red:true}),
       (select(.restored != null) | {t:.restored, order:$order, red:false})]
  | if any(.[]; .t | type != "number") then error("missing main verdict time") else . end
  | map(select(.t <= $now)) | sort_by(.t, (.red | not))
  | reduce .[] as $e ({closed:[]};
      if $e.red then
        if .green != null and $e.order < .green then .
        elif .open == null then .open = $e.t | .red = $e.order
        else .red = ([.red, $e.order] | max) end
      else
        .green = ([.green, $e.order] | max)
        | if .open != null and $e.order >= .red then
            .closed += [{start:.open, end:$e.t, minutes:($e.t - .open | minutes)}] | .open = null | .red = null
          else . end
      end)
  | {closed, open};
def gate_series($now; $gate; $queue; $open_limit):
  ($gate | map(select(.event == "push" and .head_branch == "main" and .jobs > 0))) as $main
  | ($main | episodes($now)) as $eps
  # A gate that finished after the report time was not yet a verdict.
  | ($gate | map(select((.gate_seconds != null and .gate_done <= $now) or .untimed))) as $verdicts
  # A closed outage counts in the week it started, or in the first reported
  # week if it began earlier and ended inside the reported weeks.
  | .[0].week_start as $first
  | ($eps.closed | map(select((.end | week_start) >= $first)
      | .week = ([(.start | week_start), $first] | max))) as $closed
  | map(.week_start as $w
      | ($verdicts | map(select((.created_at | timestamp | week_start) == $w))) as $prs
      | ($prs | map(select(.untimed | not))) as $timed
      | ($timed | map(select(.code))) as $code
      | ($main | map(select((.created_at | timestamp | week_start) == $w))) as $runs
      | ($runs | map(select((.first_conclusion | IN("success","failure","timed_out")) and .first_done <= $now))) as $pushes
      | ($pushes | map(select(.first_conclusion != "success")) | length) as $red
      | ($closed | map(select(.week == $w))) as $restored
      # An unresolved outage keeps every week since it began from looking healthy.
      | ($eps.open != null and ($eps.open | week_start) <= $w) as $open
      # So does a closed one, for the later weeks it covered.
      | any($closed[]; .week < $w and (.end | week_start) >= $w) as $spanned
      | .pr_code_gate_minutes_p90 = {week_start:$w, n:($code|length),
          value:($code | gate_minutes(90)), p50:($code | gate_minutes(50)),
          all_paths_p90:($timed | gate_minutes(90)), untimed:(($prs|length) - ($timed|length))}
      | .merge_queue_pr_ejection_rate = ($queue | queue_point($w))
      | .main_red_rate = {week_start:$w, n:($pushes|length), red_runs:$red, value:ratio($red; $pushes|length),
          canceled:([$runs[] | select(.first_conclusion == "cancelled" or .conclusion == "cancelled")]|length)}
      | .main_mttr_minutes = {week_start:$w, n:($restored|length), open:$open, spanned:$spanned,
          value:($restored | map(.minutes) | percentile(90))}
      | if $open then
          ($now - $eps.open) as $elapsed
          | .main_mttr_minutes.open_minutes = ($elapsed | minutes)
          | .main_mttr_minutes.over_limit = ($elapsed > $open_limit * 60)
        else . end);
