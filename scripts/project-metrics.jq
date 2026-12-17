# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
# One module: every entry program includes only this file. jq 1.8.2 aborts
# compiling a helper that calls another helper across nested includes.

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
      # A present gate job must still carry a valid completion time; keep it
      # for the report cutoff. A run without one counts by creation time.
      elif $suite.gate == [] or $suite.check == [] then
        .untimed = true | .gate_done = ($suite.gate | map(.completedAt | timestamp) | first)
      else .code = ($suite.check[0].conclusion != "SKIPPED")
        | .gate_done = ($suite.gate[0].completedAt | timestamp)
        | .gate_seconds = (.gate_done - (.created_at | timestamp))
        | if .gate_seconds < 0 then error("gate ended before run creation") else . end
      end
    elif .event == "push" and .head_branch == "main" and .jobs > 0 then
      .first_conclusion = ($earlier[0].conclusion // .conclusion)
      | .canceled = any($earlier[].conclusion, .conclusion; . == "cancelled")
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
  | (.[0].t // null) as $first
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
  | {closed, open, first:$first};
def gate_series($now; $gate; $queue; $open_limit):
  ($gate | map(select(.event == "push" and .head_branch == "main" and .jobs > 0))) as $main
  | ($main | episodes($now)) as $eps
  # A gate that finished after the report time was not yet a verdict.
  | ($gate | map(select(if .untimed then .gate_done == null or .gate_done <= $now
                         else .gate_seconds != null and .gate_done <= $now end))) as $verdicts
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
      # With no main verdict before the reported weeks, main's state is unknown
      # until the first one: an outage may have started earlier. So may one
      # that opened at the first verdict, so its week's duration is a minimum.
      | ($eps.first == null or ($eps.first | week_start) >= $w
         or any($closed[]; .start == $eps.first and .week == $w)
         or ($eps.open == $eps.first and ([($eps.open | week_start), $first] | max) == $w)) as $unknown
      | .pr_code_gate_minutes_p90 = {week_start:$w, n:($code|length),
          value:($code | gate_minutes(90)), p50:($code | gate_minutes(50)),
          all_paths_p90:($timed | gate_minutes(90)), untimed:(($prs|length) - ($timed|length))}
      | .merge_queue_pr_ejection_rate = ($queue | queue_point($w))
      | .main_red_rate = {week_start:$w, n:($pushes|length), red_runs:$red, value:ratio($red; $pushes|length),
          canceled:([$runs[] | select(.canceled)]|length)}
      | .main_mttr_minutes = {week_start:$w, n:($restored|length), open:$open, spanned:$spanned,
          provisional:$unknown, incomplete:$unknown, value:($restored | map(.minutes) | percentile(90))}
      | if $open then
          ($now - $eps.open) as $elapsed
          | .main_mttr_minutes.open_minutes = ($elapsed | minutes)
          | .main_mttr_minutes.over_limit = ($elapsed > $open_limit * 60)
          # Opened at the first collected verdict: it may have started earlier.
          | .main_mttr_minutes.open_known = ($eps.open != $eps.first)
          | .main_mttr_minutes.incomplete = (.main_mttr_minutes.incomplete or (.main_mttr_minutes.open_known | not))
        else . end);

def compare($rule; $v):
  if $rule.op == "between" then
    if ($rule.low|type) == "number" and ($rule.high|type) == "number" and $rule.low <= $rule.high
    then $v >= $rule.low and $v <= $rule.high else error("invalid threshold band") end
  elif ($rule.value|type) != "number" then error("missing numeric threshold")
  elif $rule.op == "<=" then $v <= $rule.value
  elif $rule.op == "<" then $v < $rule.value
  elif $rule.op == ">=" then $v >= $rule.value
  elif $rule.op == ">" then $v > $rule.value
  else error("unknown threshold operator") end;

def positive_integer: type == "number" and . > 0 and floor == .;

# Reject a misspelled field before any default applies.
def known_fields($allowed):
  if . == null or (type == "object" and (keys - $allowed) == []) then .
  elif type == "object" then error("unknown threshold field: \(keys - $allowed | join(", "))")
  else error("unknown threshold field: expected an object") end;

# Evaluate oldest first. A skipped point preserves both the last judgment
# and the streak. A provisional value can only increase as repairs arrive.
def states($m; $in_progress):
  [$m | known_fields(["alerting","calibration","direction","empty_is_healthy","healthy","min_n","ratchet","warning"])
    | (.healthy, .ratchet | known_fields(["high","low","op","value"])),
      (.warning | known_fields(["consecutive_weeks","high","low","op","value"]))] as $_
  | ($m.warning | if has("consecutive_weeks") then .consecutive_weeks else 1 end) as $k
  | if ($m.min_n | positive_integer | not) or ($k | positive_integer | not)
       or ($m | has("empty_is_healthy") and (.empty_is_healthy | type != "boolean"))
    then error("invalid minimum sample or streak rule") else . end
  | reduce .[] as $p ({run:0, out:[]};
      if ($p.n | type != "number" or . < 0 or floor != .)
         or ($p | has("value") | not)
         or (if $p.n == 0 then $p.value != null else ($p.value|type) != "number" end)
         or any("open", "provisional", "spanned"; . as $k | $p | has($k) and (.[$k] | type != "boolean"))
      then error("invalid weekly point") else . end
      | compare($m.healthy; $p.value) as $healthy
      | compare($m.warning; $p.value) as $breach
      | (if $m.ratchet != null then compare($m.ratchet; $p.value) else false end) as $worse
      | (if $p.week_start == $in_progress then null
         elif $p.value == null then
           if $m.empty_is_healthy and $p.n == 0 and ($p.provisional or $p.open or $p.spanned | not) then "healthy" else null end
         elif $p.n < $m.min_n then null
         elif $breach then "breach"
         elif $p.provisional or $p.open or $p.spanned then null
         elif $healthy then "healthy"
         else "between" end) as $level
      | if $level != null then
          .run = (if $level == "breach" then .run + 1 else 0 end)
          | .previous_state = .state
          | .judged_week = $p.week_start
          | .state = (if $level != "breach" then $level
                      elif .run < $k then "between"
                      elif $m.ratchet == null then "warning"
                      elif $worse then "regressed" else "debt" end)
        else . end
      | .out += [$p + {judged:($level != null), judged_week, state, previous_state,
                       changed:($level != null and .previous_state != null and .state != .previous_state)}])
  | .out;

def evaluate($metrics; $names):
  if ($metrics | keys) != ($names | keys) then error("missing or unknown metric threshold") else . end
  | if length == 0 then error("empty series") else . end
  | .[-1].week_start as $current
  | reduce ($names | keys[]) as $key (.;
      map(.[$key] // error("missing series: \($key)")) as $points
      | if all($points[]; .n == 0) and ($metrics[$key].empty_is_healthy | not)
        then error("empty series: \($key)") else . end
      | if any(.[]; .week_start == null or .week_start != .[$key].week_start)
        then error("invalid week: \($key)") else . end
      | ($points | states($metrics[$key]; $current)) as $judged
      | to_entries | map(.value + {($key):$judged[.key]}));

def flow_parameters:
  def integer($max): type == "number" and floor == . and . >= 0 and . <= $max;
  .business_hours as $b
  | if ($b.days | type == "array" and length > 0 and length == (unique|length) and all(.[]; integer(6)))
    and ($b.start_hour_utc | integer(23)) and ($b.hours | integer(24) and . > 0)
    and (.repair_window_days | positive_integer) and (.repair_min_lines | positive_integer)
    then . else error("invalid business hours or repair window") end;

# Count the overlap with each business window. A window that opened the
# previous UTC day may still be running when the PR becomes ready.
def business_seconds($a; $b; $cfg):
  [range(($a / 86400 | floor) - 1; ($b / 86400 | floor) + 1) as $d
    | select($cfg.days | index(($d + 4) % 7))
    | ($d * 86400 + $cfg.start_hour_utc * 3600) as $open
    | ([$b, $open + $cfg.hours * 3600] | min) - ([$a, $open] | max)
    | select(. > 0)] | add // 0;

def merged_prs($start; $now):
  .nodes[]
  | if has("mergedAt") then . else error("missing merge time") end
  | select(.mergedAt != null)
  | (.mergedAt | timestamp) as $merged
  | select($start <= $merged and $merged <= $now)
  # GitHub returns an explicit null for a deleted account.
  | select((has("author") and .author == null) | not)
  | if (.author.__typename | IN("User","Bot") | not) then error("unknown PR author") else . end
  | select(.author.__typename == "User")
  | (.createdAt | timestamp) as $created
  | (.ready.nodes | if . == [] then $created
      elif type == "array" and length == 1 then .[0].createdAt | timestamp
      else error("invalid ready events") end) as $ready
  | if $created > $ready or $ready > $merged then error("invalid PR chronology") else
      {week:($merged|week_start), created:$created, ready:$ready, merged:$merged} end;

def authored_code:
  (test("(^docs/|\\.md$|_test\\.go$|(^|/)testdata/|(^|/)(pins\\.lock\\.yaml|go\\.sum|package-lock\\.json)$|^\\.github/nvkr-[^/]+/|^\\.gitlab/nvkr-run/|^\\.github/workflows/catalog-refresh\\.yaml$)")
    or (. != ".github/workflows/nvkr-dev-cleanup.yml" and
        test("^\\.github/workflows/nvkr-(run|qualify|smoke|dev)([-_.].*)?\\.yml$"))) | not;

# NUL-delimited git log --numstat --no-renames. Only the first two tabs
# separate fields; tabs and newlines inside a path are literal.
def changes($start; $now):
  ltrimstr("\u0000") | split("\u0000\u0000")[] | select(length > 0)
  | split("\u0000") as $fields
  | ($fields[0] | capture("^(?<sha>[0-9a-f]{40}) (?<t>[0-9]+) (?<subject>.*)$") // error("invalid git log")) as $c
  | ($c.t | tonumber) as $t
  | select($start <= $t and $t <= $now)
  | ($c.subject | capture("^(?<kind>[a-zA-Z]+)(\\([^)]*\\))?!?: ").kind | ascii_downcase) as $kind
  | select($kind | IN("feat","fix","refactor","perf","revert"))
  | [$fields[1:][] | select(length > 0)
     | (capture("^\\n?(?:[0-9]+|-)\\t(?<del>[0-9]+|-)\\t(?<path>.+)$"; "m") // error("invalid numstat"))
     | select(.path | authored_code)] as $files
  | select(($files|length) > 0)
  | {sha:$c.sha, t:$t, week:($t|week_start), kind:$kind,
     paths:[$files[] | select(.del != "0" and .del != "-") | .path]};

def repaired($changes; $blame; $params):
  INDEX($changes[]; .sha) as $by_sha
  | [$blame[] | $by_sha[.fix] as $fix | $by_sha[.cause] as $cause
     | if ($fix.kind | IN("fix","revert") | not) or (.lines | positive_integer | not)
       then error("invalid repair attribution") else . end
     | select($cause != null and .fix != .cause and .lines >= $params.repair_min_lines)
     | ($fix.t - $cause.t) as $gap
     | select($gap >= 0 and $gap <= $params.repair_window_days * 86400)
     | .cause] | unique;

def flow_series($now; $params; $prs; $changes; $blame):
  # Compare unrounded; display rounds.
  def hours($p): percentile($p) | if . != null then . / 3600 else null end;
  ($params | flow_parameters) as $p
  | repaired($changes; $blame; $p) as $hits
  | map(.week_start as $w
      | ($prs | map(select(.week == $w))) as $merged
      | ($changes | map(select(.week == $w))) as $commits
      | ([$commits[].sha | . as $sha | select($hits | index($sha))] | length) as $fixed
      | ([$commits[] | select(.kind | IN("fix","revert"))] | length) as $fixes
      | .pr_cycle_hours_p75 = {week_start:$w, n:($merged|length),
          value:($merged | map(business_seconds(.ready; .merged; $p.business_hours)) | hours(75)),
          calendar_from_creation_p75:($merged | map(.merged - .created) | hours(75))}
      | .repair_rate_14d = {week_start:$w, n:($commits|length), repaired:$fixed, window_days:$p.repair_window_days,
          value:ratio($fixed; $commits|length), fix_revert_share:ratio($fixes; $commits|length),
          provisional:((($w + "T00:00:00Z"|fromdateiso8601) + (7 + $p.repair_window_days)*86400) > $now)});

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

# Main pushes from the week before the first reported Monday establish
# whether main was already red when the reported weeks begin.
def lookback_windows:
  (weeks[0] | midnight) as $first
  | range($first - 604800; $first; 86400) as $start
  | [($start | todateiso8601), ($start + 86399 | todateiso8601)];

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
          | . + {suite:$suite, earlier:$earlier} | timing end);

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
    elif ($drop | count_value | not) or $drop > 100 then error("invalid test drop threshold") else . end
  | [ ($now | weeks[]) as $w
      | ($finished | map(select((.created_at | fromdateiso8601 | week_start) == $w))) as $runs
      | ($runs | map(select(.conclusion == "success" and .earlier_failed)) | length) as $green
      | ($samples | map(select((.day | midnight | week_start) == $w))) as $days
      # Lost streams cannot be recovered after retention. Keep the pooled
      # observations, and flag gaps without hiding the independent rerun rate.
      # A day expects a sample if any attempt of a main push went green by
      # the report time, even if a later rerun of it failed.
      | ([$gate[] | select(.event == "push" and .head_branch == "main"
            and .restored != null and .restored <= $now
            and (.created_at | fromdateiso8601 | week_start) == $w)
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

def display: if . == null then "—" elif type == "number" then (. * 1000 | round) / 1000 | tostring else tostring end;
def reading:
  (.value|display) + ([if .incomplete then "incomplete" else empty end, if .open then "open" else empty end,
      # Restore marks an unknown week both incomplete and provisional; say it once.
      if .provisional and (.incomplete | not) then "provisional" else empty end]
    | if length > 0 then " (\(join(", ")))" else "" end);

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
    "Queue: \(.ejections) failed-check removals this week; \(.ejected_prs) of \(.n) entrants later ejected; " +
    "\(.manual_removals) manual removals; \(.conflict_prs) pull requests removed for conflicts."),
  ($weeks[-1].main_mttr_minutes | select(.open) |
    "Main still red: \(if .open_known then "" else "at least " end)\(.open_minutes|display) minutes\(if .over_limit then " (over limit)" else "" end).");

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
