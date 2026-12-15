// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package scripts_test

import (
	"strings"
	"testing"
)

func TestProjectMetricsThresholdParity(t *testing.T) {
	const setup = `include "project-metrics";
		.metrics as $metrics | [limits] as $rows
		| all(names | to_entries[]; .value as $label | $metrics[.key] as $m
			| [$rows[] | select(startswith("| " + $label + " |")) | split("|")] as $matches
			| ($matches | length) == 1 and $matches[0][4] == " \($m.min_n) "
			and ($matches[0][2] | split("\u0060")[1]) ==
				(if $m.healthy.op == "between" then "\($m.healthy.low) to \($m.healthy.high)"
				 else "\($m.healthy.op) \($m.healthy.value)" end)
			and ($matches[0][3] | split("\u0060")[1]) == "\($m.warning.op) \($m.warning.value)")`
	out, status := swapRun(t, swapRead(t, "../.github/project-metrics/thresholds.json"), "jq", "-L", ".", "-e", setup)
	if status != 0 {
		t.Fatalf("documented thresholds differ from the configuration: %s", out)
	}
}

func TestProjectMetricsRules(t *testing.T) {
	const setup = `include "project-metrics-rules";
		def points: to_entries | map({week_start:("w"+(.key|tostring)), value:.value[0], n:.value[1]} + (.value[2] // {}));
		def levels($m): points | states($m;"none") | map(.state);
		{healthy:{op:"<=",value:1},warning:{op:">",value:2,consecutive_weeks:2},min_n:10} as $two
		| {healthy:{op:">=",value:0.85},warning:{op:"<",value:0.6},ratchet:{op:"<",value:0.3},min_n:4} as $debt
		| {healthy:{op:"between",low:2,high:12},warning:{op:">",value:24},min_n:1} as $band
		| .metrics.main_mttr_minutes as $restore
		| `
	for _, tc := range []struct {
		name, filter, want string
	}{
		{"two breaches", `[[3,20],[3,20]] | levels($two)`, `["between","warning"]`},
		{"small sample skipped", `[[3,20],[9,4],[3,20]] | levels($two)`, `["between","between","warning"]`},
		{"judged reset", `[[3,20],[1.5,20],[3,20]] | levels($two)`, `["between","between","between"]`},
		{"provisional cannot clear", `[[3,20],[3,20],[0.5,20,{provisional:true}]] | levels($two)`, `["between","warning","warning"]`},
		{"provisional breach", `[[3,20],[3,20,{provisional:true}]] | levels($two)`, `["between","warning"]`},
		{"current skipped", `[[0.5,20],[3,20],[3,20]] | points | states($two;"w2") | map(.state)`, `["healthy","between","between"]`},
		{"inside limit", `[[0.4,7]] | levels($debt)`, `["debt"]`},
		{"regression", `[[0.4,7],[0.2,7]] | levels($debt)`, `["debt","regressed"]`},
		{"no episodes", `[[null,0],[200,1]] | levels($restore)`, `["healthy","warning"]`},
		{"unrestored not healthy", `[[null,0,{open:true}]] | levels($restore)`, `[null]`},
		{"empty skipped", `[[null,0]] | levels($two)`, `[null]`},
		{"healthy band", `[[0.8,20],[6,20],[30,20]] | levels($band)`, `["between","healthy","warning"]`},
		{"transition after gap", `[[3,20],[3,20],[1,4],[1,20]] | points | states($two;"none") | last |
			[.state,.previous_state,.judged_week,.changed]`, `["healthy","warning","w3",true]`},
		{"strict warning boundary", `[[1,10],[2,10],[2,10]] | levels($two)`, `["healthy","between","between"]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, status := swapRun(t, swapRead(t, "../.github/project-metrics/thresholds.json"), "jq", "-L", ".", "-c", setup+tc.filter)
			if status != 0 || strings.TrimSpace(out) != tc.want {
				t.Fatalf("want %s, exit %d: %s", tc.want, status, out)
			}
		})
	}
}

func TestProjectMetricsGateSeries(t *testing.T) {
	const setup = `include "project-metrics-gate"; include "project-metrics-rules";
		("2027-01-03T23:55:00Z"|timestamp) as $t
		| {id:1,created_at:"2027-01-03T23:50:00Z",event:"push",head_branch:"main",jobs:2,
		   first_conclusion:"timed_out",conclusion:"failure",first_done:$t,done:$t} as $red
		| ($red+{id:2,created_at:"2027-01-04T00:01:00Z",first_conclusion:"success",conclusion:"success",done:($t+1200)}) as $green
		| [{week_start:"2026-12-28"},{week_start:"2027-01-04"}] as $weeks
		| {event:"pull_request",run_attempt:1,jobs:2,created_at:"2027-01-01T00:00:00Z",conclusion:"failure"} as $pr
		| {gate:[{completedAt:"2027-01-01T00:12:00Z"}],check:[{conclusion:"FAILURE"}]} as $suite
		| {pr:5,kind:"added"} as $add
		| {pr:5,kind:"removed",reason:"failed_checks"} as $remove
		| `
	for _, tc := range []struct {
		name, filter, want string
		fail               bool
	}{
		{"year boundary", `"2026-12-31T23:59:59Z"|timestamp|week_start`, `"2026-12-28"`, false},
		{"Monday", `"2027-01-04T00:00:00Z"|timestamp|week_start`, `"2027-01-04"`, false},
		{"fractional seconds", `"2027-01-03T23:55:00.123Z"|timestamp == $t`, `true`, false},
		{"percentile", `[4,1,2,3] | percentile(75)`, "3", false},
		{"empty ratio", `ratio(0;0)`, "null", false},
		{"includes failed code gate", `$pr | timing($suite;[]) | [.code,.gate_seconds]`, `[true,720]`, false},
		{"skipped code check", `$pr | timing($suite|.check[0].conclusion="SKIPPED";[]) | .code`, "false", false},
		{"rerun excluded", `$pr + {run_attempt:2} | timing($suite;[]) | .gate_seconds`, "null", false},
		{"unfinished excluded", `$pr + {conclusion:null} | timing($suite;[]) | .gate_seconds`, "null", false},
		{"ambiguous job", `{databaseId:42,checkSuite:{checkRuns:{totalCount:3},gate:{nodes:[{},{}]},check:{nodes:[{}]}}}
			| check_suite`, "ambiguous check suite", true},
		{"missing gate", `$pr | timing($suite|.gate=[];[])`, "ambiguous gate", true},
		{"closed across Monday", `$weeks | gate_series($t+7200;[$green,$red];[];60) | map(.main_mttr_minutes.value)`, "[20,null]", false},
		{"one outage", `[$red,$red+{id:3,first_done:($t+120)},$green] | episodes | .closed | map(.minutes)`, "[20]", false},
		{"rerun restores", `$weeks | gate_series($t+7200;[$red+{conclusion:"success",done:($t+600)}];[];60)
			| .[0] | [.main_red_rate.value,.main_mttr_minutes.value]`, "[1,10]", false},
		{"overlap clamps", `[$red,$green+{done:($t-1)}] | episodes | .closed[0].minutes`, "0", false},
		{"open excludes other branches", `$weeks | gate_series($t+7200;[$red,$green+{head_branch:"other"}];[];60)
			| .[0].main_mttr_minutes | [.open,.n,.value,.over_limit]`, "[true,0,null,true]", false},
		{"distinct queue entrants", `[$add,$add,$add+{pr:6},$remove,$remove,$remove+{pr:6,reason:"manual"},$remove+{pr:6,reason:"merge_conflict"}]
			| queue_point("w") | [.value,.n,.ejected_prs,.ejections,.manual_removals,.conflict_prs]`, "[0.5,2,1,2,1,1]", false},
		{"missing cursor", `{nodes:[{}],pageInfo:{hasNextPage:true}}|connection`, "invalid GraphQL", true},
		{"unknown threshold", `[{week_start:"w"}] | evaluate({};{rate:"Rate"})`, "unknown metric", true},
		{"empty expected series", `[{rate:{n:0,value:null}}] | evaluate({rate:{}};{rate:"Rate"})`, "empty series", true},
		{"wrong week", `[{week_start:"w",rate:{week_start:"x",n:1,value:0}}] | evaluate({rate:{}};{rate:"Rate"})`, "invalid week", true},
		{"missing value", `[{n:1}] | states({min_n:1,warning:{}};"w")`, "invalid weekly point", true},
		{"bad streak", `[] | states({min_n:1,warning:{consecutive_weeks:0}};"w")`, "invalid minimum", true},
		{"invalid operator", `compare({op:"?",value:4};1)`, "unknown threshold", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, status := swapRun(t, "", "jq", "-L", ".", "-nc", setup+tc.filter)
			if (status != 0) != tc.fail || (tc.fail && !strings.Contains(out, tc.want)) ||
				(!tc.fail && strings.TrimSpace(out) != tc.want) {
				t.Fatalf("want %s, exit %d: %s", tc.want, status, out)
			}
		})
	}
}
