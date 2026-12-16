# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# The shard streams include make output. As in ci-test-summary.jq, a line
# starting with an object must parse, even if it isn't a terminal event.
def terminal:
  select(startswith("{")) | fromjson
  | if (.Action | type) != "string" then error("missing test action") else . end
  | select(.Action == "pass" or .Action == "skip" or .Action == "fail")
  | if (.Package | type != "string" or length == 0)
      or (has("Test") and (.Test | type != "string" or length == 0))
      or (has("Elapsed") and (.Elapsed | type != "number" or . < 0))
    then error("invalid terminal test event") else . end;

reduce (inputs | terminal) as $event (
  {day:$day, run_id:$run, tests_top:0, tests_top_skip:0, tests_top_fail:0,
   failures:[], package_seconds_sum:0, packages:{}};
  if $event.Test == null then
    .packages[input_filename] = true
    | .package_seconds_sum += ($event.Elapsed // 0)
  else
    if $event.Action == "fail" then .failures += [$event | {Package, Test}] else . end
    | if $event.Test | contains("/") then .
      else .tests_top += 1
        | if $event.Action == "skip" then .tests_top_skip += 1
          elif $event.Action == "fail" then .tests_top_fail += 1 else . end
      end
  end)
| if (.packages | length) != $shards or .tests_top == 0
  then error("empty test series or shard without a package result") else . end
| del(.packages) | .package_seconds_sum |= round | .failures |= sort_by(.Package, .Test)
