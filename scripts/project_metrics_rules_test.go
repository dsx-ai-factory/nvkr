// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package scripts_test

import (
	"strings"
	"testing"
)

func TestProjectMetricsThresholdRendering(t *testing.T) {
	const setup = `include "project-metrics";
		(., (.metrics.main_red_rate.warning.consecutive_weeks = 2))
		| .metrics as $metrics | [limits] as $rows
		| ($metrics | keys) == (names | keys) and all(names | to_entries[]; .value as $label | $metrics[.key] as $m
			| [$rows[] | select(startswith("| " + $label + " |")) | split("|")] as $matches
			| ($matches | length) == 1 and $matches[0][4] == " \($m.min_n) "
			and ($matches[0][2] | split("\u0060")[1]) ==
				(if $m.healthy.op == "between" then "\($m.healthy.low) to \($m.healthy.high)"
				 else "\($m.healthy.op) \($m.healthy.value)" end)
			and $matches[0][3] == (" \u0060\($m.warning.op) \($m.warning.value)\u0060" +
				(if $m.warning.consecutive_weeks then " for \($m.warning.consecutive_weeks) weeks" else "" end) + " "))`
	out, status := swapRun(t, swapRead(t, "../.github/project-metrics/thresholds.json"), "jq", "-L", ".", "-e", setup)
	if status != 0 || strings.TrimSpace(out) != "true\ntrue" {
		t.Fatalf("weekly table did not render all configured limits: %s", out)
	}
}

func TestProjectMetricsRules(t *testing.T) {
	const setup = `include "project-metrics-rules";
		def points: to_entries | map({week_start:("w"+(.key|tostring)), value:.value[0], n:.value[1]} + (.value[2] // {}));
		def levels($m): points | states($m;"none") | map(.state);
		{healthy:{op:"<=",value:1},warning:{op:">",value:2,consecutive_weeks:2},min_n:10} as $two
		| {healthy:{op:">=",value:0.85},warning:{op:"<",value:0.6},ratchet:{op:"<",value:0.3},min_n:4} as $debt
		| {healthy:{op:"between",low:2,high:12},warning:{op:">",value:24},min_n:1} as $band
		| {healthy:{op:"<=",value:30},warning:{op:">",value:120},min_n:1,empty_is_healthy:true} as $restore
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
		{"open cannot clear", `[[200,1],[5,1,{open:true}]] | levels($restore)`, `["warning","warning"]`},
		{"open can breach", `[[200,1,{open:true}]] | levels($restore)`, `["warning"]`},
		{"empty skipped", `[[null,0]] | levels($two)`, `[null]`},
		{"healthy band", `[[0.8,20],[6,20],[30,20]] | levels($band)`, `["between","healthy","warning"]`},
		{"transition after gap", `[[3,20],[3,20],[1,4],[1,20]] | points | states($two;"none") | last |
			[.state,.previous_state,.judged_week,.changed]`, `["healthy","warning","w3",true]`},
		{"strict warning boundary", `[[1,10],[2,10],[2,10]] | levels($two)`, `["healthy","between","between"]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, status := swapRun(t, "", "jq", "-L", ".", "-nc", setup+tc.filter)
			if status != 0 || strings.TrimSpace(out) != tc.want {
				t.Fatalf("want %s, exit %d: %s", tc.want, status, out)
			}
		})
	}
}

func TestProjectMetricsGateSeries(t *testing.T) {
	const canceled = `"cancelled"` //nolint:misspell // GitHub conclusion enum spelling.
	const setup = `include "project-metrics-gate"; include "project-metrics-rules";
		("2027-01-03T23:55:00Z"|timestamp) as $t
		| {id:1,created_at:"2027-01-03T23:50:00Z",event:"push",head_branch:"main",jobs:2,
		   first_conclusion:"timed_out",conclusion:"failure",done:$t,attempts:[{conclusion:"failure",t:$t}]} as $red
		| ($red+{id:0,created_at:"2026-12-21T00:00:00Z",first_conclusion:"success",conclusion:"success",attempts:[{conclusion:"success",t:$t}]}) as $base
		| ($red+{id:2,created_at:"2027-01-04T00:01:00Z",first_conclusion:"success",conclusion:"success",done:($t+1200),attempts:[{conclusion:"success",t:($t+1200)}]}) as $green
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
		{"rounded index", `[5,6,7,8,9,10,11,900] | percentile(90)`, "11", false},
		{"empty ratio", `ratio(0;0)`, "null", false},
		{"includes failed code gate", `$pr | timing($suite;[]) | [.code,.gate_seconds]`, `[true,720]`, false},
		{"skipped code check", `$pr | timing($suite|.check[0].conclusion="SKIPPED";[]) | .code`, "false", false},
		{"rerun excluded", `$pr + {run_attempt:2} | timing($suite;[]) | .gate_seconds`, "null", false},
		{"unfinished excluded", `$pr + {conclusion:null} | timing($suite;[]) | .gate_seconds`, "null", false},
		{"ambiguous job", `{databaseId:42,checkSuite:{checkRuns:{totalCount:3},gate:{nodes:[{},{}]},check:{nodes:[{}]}}}
			| check_suite`, "ambiguous check suite", true},
		{"code only and missing gate", `$weeks | gate_series($t;[$pr+{gate_seconds:60,code:true},
			$pr+{gate_seconds:120,code:false},($pr | timing($suite|.gate=[];[]))];[];60)
			| .[0].pr_code_gate_minutes_p90 | [.n,.value,.p50,.all_paths_p90,.untimed]`, "[1,1,1,2,1]", false},
		{"malformed conclusion", `$pr | timing($suite|.check=[{}];[])`, "invalid check", true},
		{"closed across Monday", `$weeks | gate_series($t+7200;[$base,$green,$red];[];60) | map(.main_mttr_minutes.value)`, "[20,null]", false},
		{"one outage", `[$base,$red,$red+{id:3,attempts:[{conclusion:"failure",t:($t+120)}]},$green] | episodes | .closed | map(.minutes)`, "[20]", false},
		{"rerun restores", `$weeks | gate_series($t+7200;[$base,$red+{conclusion:"success",done:($t+600),attempts:[{conclusion:"failure",t:$t},{conclusion:"success",t:($t+600)}]}];[];60)
			| .[0] | [.main_red_rate.value,.main_mttr_minutes.value]`, "[1,10]", false},
		// A later push goes green before the older failed push is rerun green.
		{"interleaved rerun and push", `[$base,$red+{conclusion:"success",attempts:[{conclusion:"failure",t:$t},{conclusion:"success",t:($t+3600)}]},
			$green+{attempts:[{conclusion:"success",t:($t+600)}]}] | episodes | .closed | map(.minutes)`, "[10]", false},
		// The fix lands green while the broken push is still running; its late failure is superseded.
		{"superseded late failure", `[$base,$red+{attempts:[{conclusion:"failure",t:($t+900)}]},$green+{attempts:[{conclusion:"success",t:($t+600)}]}]
			| episodes | [(.closed | map(.minutes)), .open]`, "[[],null]", false},
		{"green after cancellation restores only", `$weeks | gate_series($t+7200;[$base,$red,$green+{first_conclusion:` + canceled + `,canceled:true}];[];60)
			| [.[0].main_mttr_minutes.value, .[1].main_red_rate.n, .[1].main_red_rate.canceled]`, "[20,0,1]", false},
		{"failure after canceled first attempt", `{event:"push",head_branch:"main",jobs:2,run_attempt:3,conclusion:"success",updated_at:"2027-01-04T00:30:00Z"}
			| timing({gate:[]};[{conclusion:` + canceled + `,updated_at:"2027-01-04T00:05:00Z"},{conclusion:"failure",updated_at:"2027-01-04T00:10:00Z"}])
			| [(.first_conclusion | IN("failure","timed_out")), (.attempts | map(.conclusion)), (.attempts[1].t - .attempts[0].t) / 60]`, `[false,["failure","success"],20]`, false},
		{"green rerun before canceled rerun", `[$base, ({event:"push",head_branch:"main",jobs:2,id:5,created_at:"2027-01-04T00:00:00Z",run_attempt:3,conclusion:` + canceled + `,updated_at:"2027-01-04T00:40:00Z"}
			| timing({gate:[]};[{conclusion:"failure",updated_at:"2027-01-04T00:10:00Z"},{conclusion:"success",updated_at:"2027-01-04T00:30:00Z"}]))]
			| episodes | [(.closed | map(.minutes)), .open]`, "[[20],null]", false},
		{"failed rerun after green reopens", `[$base, ({event:"push",head_branch:"main",jobs:2,id:5,created_at:"2027-01-04T00:00:00Z",run_attempt:2,conclusion:"failure",updated_at:"2027-01-04T00:30:00Z"}
			| timing({gate:[]};[{conclusion:"success",updated_at:"2027-01-04T00:10:00Z"}]))]
			| episodes | [(.closed | map(.minutes)), .open != null]`, "[[],true]", false},
		{"unknown start excluded", `$weeks | gate_series($t+7200;[$red,$green];[];60)
			| .[0].main_mttr_minutes | [.n,.value,.unknown_start,.incomplete]`, "[0,null,1,true]", false},
		{"open with unknown start is a lower bound", `$weeks | gate_series($t+7200;[$red];[];60)
			| .[0].main_mttr_minutes | [.open_known,.incomplete,.open_minutes]`, "[false,true,120]", false},
		{"cancellation between attempts", `$weeks | gate_series($t+7200;[$base, ({event:"push",head_branch:"main",jobs:2,id:5,created_at:"2027-01-04T00:00:00Z",run_attempt:3,conclusion:"success",updated_at:"2027-01-04T00:50:00Z"}
			| timing({gate:[]};[{conclusion:"failure",updated_at:"2027-01-04T00:10:00Z"},{conclusion:` + canceled + `,updated_at:"2027-01-04T00:40:00Z"}]))];[];60)
			| .[1].main_red_rate | [.red_runs,.canceled]`, "[1,1]", false},
		{"unknown start unjudged", `[{week_start:"a",n:0,value:null,open:false,unknown_start:1,incomplete:true}]
			| states({min_n:1,empty_is_healthy:true,healthy:{op:"<=",value:30},warning:{op:">",value:120}};"z")
			| .[0] | [.judged,.state]`, "[false,null]", false},
		{"unknown start with known breach unjudged", `[{week_start:"a",n:1,value:500,open:false,unknown_start:1,incomplete:true}]
			| states({min_n:1,empty_is_healthy:true,healthy:{op:"<=",value:30},warning:{op:">",value:120}};"z")
			| .[0] | [.judged,.state]`, "[false,null]", false},
		{"misspelled streak", `[] | states({min_n:1,healthy:{op:"<",value:1},warning:{op:">",value:2,consecutive_week:2}};"w")`, "unknown threshold field: consecutive_week", true},
		{"unknown metric field", `[] | states({min_n:1,empty_is_healty:true,warning:{}};"w")`, "unknown threshold field", true},
		{"failure during collection", `$weeks | gate_series($t-120;[$red];[];60)
			| .[0].main_mttr_minutes | [.open_minutes,.over_limit]`, "[0,false]", false},
		{"open excludes other branches", `$weeks | gate_series($t+7200;[$red,$green+{head_branch:"other"}];[];60)
			| .[0].main_mttr_minutes | [.open,.n,.value,.over_limit]`, "[true,0,null,true]", false},
		{"distinct queue entrants", `[$add,$add,$add+{pr:6},$remove,$remove,$remove+{pr:6,reason:"manual"},$remove+{pr:6,reason:"merge_conflict"}]
			| . as $e | queue_point("w"; $e | map(if .reason == "failed_checks" then .entry_week = "w" else . end))
			| [.value,.n,.ejected_prs,.ejections,.removed_prs,.manual_removals,.conflict_prs]`, "[0.5,2,1,2,1,1,1]", false},
		{"ejection counts in the entry week", `$weeks | gate_series($t+7200;[];[$add+{t:$t},$add+{pr:6,t:$t},$add+{pr:7,t:($t+600)},
			$remove+{t:($t+600)},$remove+{pr:6,t:($t+600)}];60)
			| map(.merge_queue_pr_ejection_rate | [.value,.n,.ejected_prs,.ejections,.removed_prs])`, "[[1,2,2,0,0],[0,1,0,2,2]]", false},
		{"queue cutoff", `[{nodes:([$t-1,$t,$t+1] | map({createdAt:todateiso8601,__typename:"AddedToMergeQueueEvent"})),
			pageInfo:{hasNextPage:false}} | queue_events(5;$t;$t)] | length`, "1", false},
		{"missing cursor", `{nodes:[{}],pageInfo:{hasNextPage:true}}|connection`, "invalid GraphQL", true},
		{"unknown threshold", `[{week_start:"w"}] | evaluate({};{rate:"Rate"})`, "unknown metric", true},
		{"empty expected series", `[{rate:{n:0,value:null}}] | evaluate({rate:{}};{rate:"Rate"})`, "empty series", true},
		{"wrong week", `[{week_start:"w",rate:{week_start:"x",n:1,value:0}}] | evaluate({rate:{}};{rate:"Rate"})`, "invalid week", true},
		{"missing value", `[{n:1}] | states({min_n:1,warning:{}};"w")`, "invalid weekly point", true},
		{"missing zero value", `[{week_start:"a",n:0}] | states({min_n:1,warning:{}};"w")`, "invalid weekly point", true},
		{"string open", `[{week_start:"a",n:1,value:5,open:"false"}] | states({min_n:1,warning:{}};"w")`, "invalid weekly point", true},
		{"string provisional", `[{week_start:"a",n:1,value:5,provisional:"false"}] | states({min_n:1,warning:{}};"w")`, "invalid weekly point", true},
		{"string unknown start", `[{week_start:"a",n:1,value:5,unknown_start:"1"}] | states({min_n:1,warning:{}};"w")`, "invalid weekly point", true},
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
