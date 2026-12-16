# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

include "project-metrics-gate";
include "project-metrics-rules";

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
  (test("(^docs/|\\.md$|_test\\.go$|(^|/)testdata/|(^|/)(pins\\.lock\\.yaml|go\\.sum|package-lock\\.json)$|^\\.github/nvkr-[^/]+/|^\\.github/workflows/catalog-refresh\\.yaml$)")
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
  def hours($p): percentile($p) | if . != null then (. / 360 | round) / 10 else null end;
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
