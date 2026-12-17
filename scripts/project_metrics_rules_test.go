// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package scripts_test

import (
	"path/filepath"
	"slices"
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

// jq 1.8.2 aborts compiling a helper that calls another helper across nested
// includes, so only entry programs may include a module. jq refuses to load an
// entry program as a module; every file it loads must have no dependencies.
func TestJQModulesDoNotInclude(t *testing.T) {
	files, err := filepath.Glob("*.jq")
	if err != nil {
		t.Fatalf("list jq files: %v", err)
	}
	var modules []string
	for _, file := range files {
		name := strings.TrimSuffix(file, ".jq")
		out, status := swapRun(t, "", "jq", "-n", "-c", "-L", ".", "--arg", "m", name, "$m | modulemeta | .deps")
		switch {
		case strings.Contains(out, "library should only have function definitions"):
		case status != 0 || strings.TrimSpace(out) != "[]":
			t.Errorf("%s: module dependencies: %s", file, out)
		default:
			modules = append(modules, name)
		}
	}
	// A library that gained a main expression would otherwise go unchecked.
	if want := []string{"nvke-os-plan", "project-metrics"}; !slices.Equal(modules, want) {
		t.Fatalf("jq modules = %v, want %v", modules, want)
	}
}

func TestProjectMetricsRules(t *testing.T) {
	const setup = `include "project-metrics";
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
		{"empty week inside a closed outage not healthy", `[[null,0,{spanned:true}]] | levels($restore)`, `[null]`},
		{"fast restore inside a closed outage not healthy", `[[10,1,{spanned:true}]] | levels($restore)`, `[null]`},
		{"empty week with an unknown start not healthy", `[[null,0,{provisional:true}]] | levels($restore)`, `[null]`},
		{"fast restore with an unknown start not healthy", `[[20,1,{provisional:true}]] | levels($restore)`, `[null]`},
		{"slow restore inside a closed outage still breaches", `[[200,1,{spanned:true}]] | levels($restore)`, `["warning"]`},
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
	const setup = `include "project-metrics";
		("2027-01-03T23:55:00Z"|timestamp) as $t
		| {id:1,created_at:"2027-01-03T23:50:00Z",event:"push",head_branch:"main",jobs:2,
		   first_conclusion:"timed_out",conclusion:"failure",first_done:$t,done:$t} as $red
		| ($red+{id:2,created_at:"2027-01-04T00:01:00Z",first_conclusion:"success",conclusion:"success",done:($t+1200),restored:($t+1200)}) as $green
		| [{week_start:"2026-12-28"},{week_start:"2027-01-04"}] as $weeks
		| {event:"pull_request",run_attempt:1,jobs:2,created_at:"2027-01-01T00:00:00Z",conclusion:"failure"} as $pr
		| {gate:[{completedAt:"2027-01-01T00:12:00Z"}],check:[{conclusion:"FAILURE"}]} as $suite
		| def time(s; e): . + {suite:s, earlier:e} | timing;
		{pr:5,kind:"added",t:$t} as $add
		| {pr:5,kind:"removed",reason:"failed_checks",t:($t+60)} as $remove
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
		{"includes failed code gate", `$pr | time($suite;[]) | [.code,.gate_seconds]`, `[true,720]`, false},
		{"skipped code check", `$pr | time($suite|.check[0].conclusion="SKIPPED";[]) | .code`, "false", false},
		{"rerun excluded", `$pr + {run_attempt:2} | time($suite;[]) | .gate_seconds`, "null", false},
		{"unfinished excluded", `$pr + {conclusion:null} | time($suite;[]) | .gate_seconds`, "null", false},
		{"ambiguous job", `{databaseId:42,checkSuite:{checkRuns:{totalCount:3},gate:{nodes:[{},{}]},check:{nodes:[{}]}}}
			| check_suite`, "ambiguous check suite", true},
		{"code only and missing gate", `$weeks | gate_series($t;[$pr+{gate_seconds:60,code:true},
			$pr+{gate_seconds:120,code:false},($pr | time($suite|.gate=[];[]))];[];60)
			| .[0].pr_code_gate_minutes_p90 | [.n,.value,.p50,.all_paths_p90,.untimed]`, "[1,1,1,2,1]", false},
		{"malformed conclusion", `$pr | time($suite|.check=[{}];[])`, "invalid check", true},
		{"malformed check beside a missing gate", `$pr | time($suite|.gate=[]|.check=[{conclusion:null}];[])`, "invalid check", true},
		{"gate beside a missing check", `$pr | time($suite|.check=[];[]) | [.untimed,.gate_seconds]`, "[true,null]", false},
		{"malformed gate time beside a missing check", `$pr | time($suite|.check=[]|.gate=[{completedAt:"bad"}];[])`, "does not match format", true},
		{"timed gate before run creation", `$pr | time($suite|.gate=[{completedAt:"2026-12-31T23:59:00Z"}];[])`, "gate ended before run creation", true},
		{"untimed gate before run creation", `$pr | time($suite|.check=[]|.gate=[{completedAt:"2026-12-31T23:59:00Z"}];[])`, "gate ended before run creation", true},
		{"gate finished after the report", `$weeks | gate_series($t;[$pr+{gate_seconds:60,code:true,gate_done:($t+1)},
			$pr+{gate_seconds:60,code:true,gate_done:$t}];[];60) | .[0].pr_code_gate_minutes_p90.n`, "1", false},
		{"untimed gate finished after the report", `$weeks | gate_series($t;[($pr | time($suite|.check=[]|.gate=[{completedAt:"2027-01-04T00:00:00Z"}];[])),
			($pr | time($suite|.check=[];[])),($pr | time($suite|.gate=[];[]))];[];60) | .[0].pr_code_gate_minutes_p90.untimed`, "2", false},
		{"null removal reason", `[{nodes:[{__typename:"RemovedFromMergeQueueEvent",createdAt:($t|todateiso8601),reason:null}],
			pageInfo:{hasNextPage:false}} | queue_events(5;$t;$t)] | map(.reason)`, "[null]", false},
		{"non-string removal reason", `{nodes:[{__typename:"RemovedFromMergeQueueEvent",createdAt:($t|todateiso8601),reason:5}],
			pageInfo:{hasNextPage:false}} | queue_events(5;$t;$t)`, "invalid queue event", true},
		{"closed across Monday", `$weeks | gate_series($t+7200;[$green,$red];[];60) | map(.main_mttr_minutes | [.value,.spanned])`, "[[20,false],[null,true]]", false},
		{"pre-window outage credited to the first week", `$weeks | gate_series($t+7200;[$red+{first_done:($t-86400*8)},$green];[];60)
			| map(.main_mttr_minutes | [.n,.value,.spanned])`, "[[1,11540,false],[0,null,true]]", false},
		{"outage closed before the window", `$weeks | gate_series($t+7200;[$red+{first_done:($t-86400*9)},$green+{restored:($t-86400*8)}];[];60)
			| map(.main_mttr_minutes.n)`, "[0,0]", false},
		{"one outage", `[$red,$red+{id:3,first_done:($t+120)},$green] | episodes($t+7200) | .closed | map(.minutes)`, "[20]", false},
		{"rerun restores", `$weeks | gate_series($t+7200;[$red+{conclusion:"success",done:($t+600),restored:($t+600)}];[];60)
			| .[0] | [.main_red_rate.value,.main_mttr_minutes.value]`, "[1,10]", false},
		{"older failure after a newer green", `[$red,$green+{restored:($t-1)}] | episodes($t+7200) | {closed,open}`, `{"closed":[],"open":null}`, false},
		{"unknown start until the first main verdict", `$weeks | gate_series($t+7200;[$green];[];60) | map(.main_mttr_minutes | .incomplete)`, "[true,true]", false},
		{"known start after a verdict before the week", `$weeks | gate_series($t+7200;[$red,$green];[];60) | map(.main_mttr_minutes | [.incomplete,.n])`, "[[true,1],[false,0]]", false},
		{"verdict after the report leaves the start unknown", `[{week_start:"2027-01-11"}] | gate_series($t;[$green];[];60) | map(.main_mttr_minutes | [.incomplete,.provisional])`, "[[true,true]]", false},
		{"created before cutoff, verdict after", `[$red+{first_done:($t+1)}] | episodes($t) | .first`, "null", false},
		{"preceding green establishes a known start", `[{week_start:"2027-01-04"}] | gate_series($t+7200;[$red+{id:0,created_at:"2027-01-03T23:40:00Z",first_conclusion:"success",restored:($t-60)},$red,$green];[];60) | map(.main_mttr_minutes | [.n,.value,.incomplete])`, "[[1,20,false]]", false},
		// Red 5 minutes before the first Monday, green 20 minutes later: main may have been red earlier.
		{"outage opened at the first lookback verdict is incomplete", `[{week_start:"2027-01-04"}] | gate_series($t+7200;[$red,$green];[];60)
			| map(.main_mttr_minutes | [.incomplete,.provisional,.n,.value])`, "[[true,true,1,20]]", false},
		{"open outage from the first lookback verdict is incomplete", `[{week_start:"2027-01-04"}] | gate_series($t+7200;[$red];[];60)
			| map(.main_mttr_minutes | [.incomplete,.open])`, "[[true,true]]", false},
		// An open outage with an unknown start stays a lower bound, so every week it covers is incomplete.
		{"open first outage across reported weeks", `[{week_start:"2027-01-04"},{week_start:"2027-01-11"}] | gate_series($t+9*86400;[$red];[];60) | map(.main_mttr_minutes | [.open,.incomplete])`, "[[true,true],[true,true]]", false},
		{"incomplete and open cell", `{value:null,incomplete:true,open:true} | reading`, `"— (incomplete, open)"`, false},
		{"older green leaves a newer failure open", `[$red+{first_conclusion:"success",restored:($t+600)},$green+{first_conclusion:"failure",first_done:$t,restored:null}]
			| episodes($t+7200) | [.closed,.open == $t]`, "[[],true]", false},
		{"missing failure time", `[$red+{first_done:null}] | episodes($t)`, "missing main verdict time", true},
		{"simultaneous restore", `[$red,$green+{restored:$t}] | episodes($t) | .closed[0].minutes`, "0", false},
		// GitHub times have one-second resolution; input order must not decide a tie.
		{"simultaneous restore, reversed input", `[$green+{restored:$t},$red] | episodes($t) | [(.closed | map(.minutes)), .open]`, "[[0],null]", false},
		// Conservative on purpose: a green in the same second as the failure does not prove main was green before it.
		{"older green beside a newer failure in the same second", `[$green+{first_conclusion:"failure",first_done:$t,restored:null},$red+{first_conclusion:"success",restored:$t}]
			| episodes($t) | [.closed, .open == $t, .open == .first]`, "[[],true,true]", false},
		{"later push restores first", `[$red+{restored:($t+1800)},$green+{restored:($t+600)}] | episodes($t+7200) | .closed | map(.minutes)`, "[10]", false},
		{"restore kept during a later rerun", `{event:"push",head_branch:"main",jobs:2,run_attempt:3,conclusion:null,updated_at:"2027-01-04T00:30:00Z"}
			| time($suite;[{conclusion:"failure",updated_at:"2027-01-04T00:00:00Z"},{conclusion:"success",updated_at:"2027-01-04T00:20:00Z"}])
			| [.first_conclusion,.restored - .first_done]`, `["failure",1200]`, false},
		{"open outage spans weeks", `$weeks | gate_series($t+8*86400;[$red];[];60) | map(.main_mttr_minutes.open)`, "[true,true]", false},
		{"green after cancellation restores only", `$weeks | gate_series($t+7200;[$red,$green+{first_conclusion:` + canceled + `,canceled:true}];[];60)
			| [.[0].main_mttr_minutes.value, .[1].main_red_rate.n, .[1].main_red_rate.canceled]`, "[20,0,1]", false},
		{"cancellation between attempts", `$weeks | gate_series($t+7200;[({event:"push",head_branch:"main",jobs:2,id:5,created_at:"2027-01-04T00:00:00Z",run_attempt:3,conclusion:"success",updated_at:"2027-01-04T00:50:00Z"}
			| time({gate:[]};[{conclusion:"failure",updated_at:"2027-01-04T00:10:00Z"},{conclusion:` + canceled + `,updated_at:"2027-01-04T00:40:00Z"}]))];[];60)
			| .[1].main_red_rate | [.red_runs,.canceled]`, "[1,1]", false},
		{"open with no earlier green is a lower bound", `$weeks | gate_series($t+7200;[$red];[];60)
			| .[0].main_mttr_minutes | [.open_known,.incomplete,.open_minutes]`, "[false,true,120]", false},
		{"unknown-start outage stays incomplete in later weeks", `$weeks | gate_series($t+8*86400;[$red];[];60)
			| map(.main_mttr_minutes | [.open_known,.incomplete,(reading | test("incomplete, open"))])`, "[[false,true,true],[false,true,true]]", false},
		{"open after a green has a known start", `$weeks | gate_series($t+7200;[$red+{id:0,created_at:"2026-12-20T00:00:00Z",first_conclusion:"success",restored:($t-86400*8)},$red];[];60)
			| .[0].main_mttr_minutes | [.open_known,.incomplete]`, "[true,false]", false},
		{"misspelled streak", `[] | states({min_n:1,healthy:{op:"<",value:1},warning:{op:">",value:2,consecutive_week:2}};"w")`, "unknown threshold field: consecutive_week", true},
		{"unknown metric field", `[] | states({min_n:1,empty_is_healty:true,warning:{}};"w")`, "unknown threshold field", true},
		{"failure during collection", `$weeks | gate_series($t-120;[$red];[];60)
			| .[0] | [.main_mttr_minutes.open,.main_red_rate.n]`, "[false,0]", false},
		{"open excludes other branches", `$weeks | gate_series($t+7200;[$red,$green+{head_branch:"other"}];[];60)
			| .[0].main_mttr_minutes | [.open,.n,.value,.over_limit]`, "[true,0,null,true]", false},
		{"distinct queue entrants", `[$add,$add,$add+{pr:6},$remove,$remove,$remove+{pr:6,reason:"manual"},$remove+{pr:6,reason:"merge_conflict"}]
			| queue_point("2026-12-28") | [.value,.n,.ejected_prs,.ejections,.manual_removals,.conflict_prs]`, "[0.5,2,1,2,1,1]", false},
		{"re-entry owns a later ejection", `[$add+{pr:7},$remove+{pr:7,reason:"manual"},$add+{pr:7,t:($t+600)},$remove+{pr:7,t:($t+900)}]
			| [queue_point("2026-12-28"),queue_point("2027-01-04")] | map([.value,.n,.ejections])`, "[[0,1,0],[1,1,1]]", false},
		{"entry week owns the ejection", `[$add+{pr:7},$remove+{pr:7,t:($t+600)}] | [queue_point("2026-12-28"),queue_point("2027-01-04")]
			| map([.value,.n,.ejections])`, "[[1,1,0],[null,0,1]]", false},
		{"ratio keeps precision", `[ratio(21;1049) > 0.02, ratio(1;3) * 3]`, "[true,1]", false},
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
		{"string spanned", `[{week_start:"a",n:1,value:5,spanned:"false"}] | states({min_n:1,warning:{}};"w")`, "invalid weekly point", true},
		{"fractional sample count", `[{n:1.5,value:1}] | states({min_n:1,warning:{}};"w")`, "invalid weekly point", true},
		{"negative sample count", `[{n:-1,value:1}] | states({min_n:1,warning:{}};"w")`, "invalid weekly point", true},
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
