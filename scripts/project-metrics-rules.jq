# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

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
         or any("open", "provisional"; . as $k | $p | has($k) and (.[$k] | type != "boolean"))
         or ($p | has("unknown_start") and (.unknown_start | type != "number" or . < 0 or floor != .))
      then error("invalid weekly point") else . end
      | compare($m.healthy; $p.value) as $healthy
      | compare($m.warning; $p.value) as $breach
      | (if $m.ratchet != null then compare($m.ratchet; $p.value) else false end) as $worse
      | (if $p.week_start == $in_progress then null
         # A restore with an unknown start has no exact duration to judge.
         elif ($p.unknown_start // 0) > 0 then null
         elif $p.value == null then
           if $m.empty_is_healthy and $p.n == 0 and ($p.open | not) then "healthy" else null end
         elif $p.n < $m.min_n then null
         elif $breach then "breach"
         elif $p.provisional or $p.open then null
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
