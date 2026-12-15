// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package scripts_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProjectMetricsHarvest(t *testing.T) {
	const events = `make test-shard
{"Action":"skip","Test":"TestSkip","Package":"p"}
{"Action":"skip","Test":"TestPass/sub","Package":"p"}
{"Action":"pass","Test":"TestPass","Package":"p","Elapsed":7}
{"Action":"fail","Test":"TestFail","Package":"p"}
{"Action":"fail","Package":"p","Elapsed":8.6}
`
	for _, tc := range []struct {
		name, input, shards, want string
		ok                        bool
	}{
		{"terminal events", events, "1", `"tests_top":3,"tests_top_skip":1,"tests_top_fail":1,"failures":[{"Package":"p","Test":"TestFail"}],"package_seconds_sum":9`, true},
		{"empty", "", "1", "empty test series", false},
		{"missing shard", events, "2", "shard without", false},
		{"malformed", events + `{"Action":`, "1", "jq: error", false},
		{"invalid event", events + `{"Action":"pass","Package":"p","Test":null}`, "1", "invalid terminal", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, status := swapRun(t, tc.input, "jq", "-nRce", "--arg", "day", "2027-01-03",
				"--argjson", "run", "42", "--argjson", "shards", tc.shards, "-f", "project-metrics-harvest.jq")
			if (status == 0) != tc.ok || !strings.Contains(out, tc.want) {
				t.Fatalf("exit %d: %s", status, out)
			}
		})
	}
}

func TestProjectMetricsSeries(t *testing.T) {
	const setup = `include "project-metrics";
		("2027-01-04T10:23:00Z" | fromdateiso8601) as $now
		| {id:1,event:"pull_request",created_at:"2027-01-01T00:00:00Z",run_attempt:3,
		   head_sha:"a",conclusion:"success"} as $r
		| [{id:1,jobs:[{name:"gate"}]}] as $j
		| [{id:1,run_attempt:1,head_sha:"a",conclusion:"action_required"},
		   {id:1,run_attempt:2,head_sha:"a",conclusion:"cancelled"}] as $a
		| {day:"2027-01-03",run_id:2,tests_top:100,tests_top_skip:5,tests_top_fail:0,
		   failures:[],package_seconds_sum:3} as $d
		| ($r + {jobs:1,earlier_failed:true}) as $g
		| `
	for _, tc := range []struct {
		name, expr, want string
		fail             bool
	}{
		{"last green main", `[$r+{id:3,event:"push",head_branch:"main"}, $r+{id:4,event:"push",head_branch:"other"}, $r+{id:1,event:"push",head_branch:"main"}] | last_green.id`, "3", false},
		{"idle day", `[$r] | last_green`, "null", false},
		{"missing page", `[{total_count:2,workflow_runs:[$r]}]|runs`, "incomplete", true},
		{"missing suite", `[$r]|gate_facts([];$a)`, "missing check suite", true},
		{"approval and cancel", `[$r]|gate_facts($j;$a)|.[0].earlier_failed`, "false", false},
		{"failed first", `[$r]|gate_facts($j;$a|.[0].conclusion="failure")|.[0].earlier_failed`, "true", false},
		{"timed out second", `[$r]|gate_facts($j;$a|.[1].conclusion="timed_out")|.[0].earlier_failed`, "true", false},
		{"wrong commit", `[$r]|gate_facts($j;$a|.[0].head_sha="b")`, "invalid earlier", true},
		{"missing first", `[$r]|gate_facts($j;$a[1:])`, "invalid earlier", true},
		{"unknown conclusion", `[$r]|gate_facts($j;$a|.[0].conclusion="unknown")`, "invalid earlier", true},
		{"year boundary and exclusions", `weekly($now;[$g,$g+{conclusion:"failure"},$g+{jobs:0},
			$g+{event:"workflow_dispatch"},$g+{conclusion:"cancelled"}];[$d];5)[-2].rerun_to_green_rate`,
			`{"week_start":"2026-12-28","value":0.5,"n":2,"reruns_to_green":1}`, false},
		{"pooled not averaged", `weekly($now;[$g];[$d,$d+{day:"2027-01-02",run_id:3,tests_top:900}];5)[-2].ci_skipped_test_share.value`, "0.01", false},
		{"empty week", `weekly($now;[$g];[$d];5)[-3].ci_skipped_test_share.value`, "null", false},
		{"current week", `weekly($now;[$g];[$d];5)[-1].in_progress`, "true", false},
		{"count drop", `weekly($now;[$g];[$d,$d+{day:"2026-12-27",run_id:3,tests_top:110}];5)[-2].test_count_drop`, "true", false},
		{"no runs", `weekly($now;[];[$d];5)`, "empty gate", true},
		{"no tests", `weekly($now;[$g];[{day:$d.day,run_id:null}];5)`, "empty gate", true},
		{"invalid skips", `weekly($now;[$g];[$d+{tests_top_skip:101}];5)`, "invalid daily", true},
		{"missed harvest", `weekly($now;[$g+{event:"push",head_branch:"main"}];[$d+{day:"2026-12-31"}];5)`, "missing daily", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, status := swapRun(t, "", "jq", "-L", ".", "-nc", setup+tc.expr)
			if (status != 0) != tc.fail || !strings.Contains(out, tc.want) {
				t.Fatalf("exit %d: %s", status, out)
			}
		})
	}
}

func TestProjectMetricsGate(t *testing.T) {
	const step = "  - name: diagnostic\n    continue-on-error: true\n"
	for _, tc := range []struct {
		name, head string
		fail       bool
	}{
		{"unchanged", step, false},
		{"removed", "", false},
		{"comments and false", step + "# continue-on-error: true\n  - continue-on-error: false\n", false},
		{"added", step + "  - continue-on-error: true # diagnostic\n", true},
		{"expression", step + "  - continue-on-error: ${{ true }}\n", true},
		{"inline", step + "  - {run: test, continue-on-error: true}\n", true},
		{"unchecked local action", step + "  - uses: ./.github/actions/new\n", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			swapWrite(t, filepath.Join(root, ".github/workflows/merge-gate.yaml"), tc.head)
			swapWrite(t, filepath.Join(root, ".github/project-metrics/thresholds.json"), swapRead(t, "../.github/project-metrics/thresholds.json"))
			swapWrite(t, filepath.Join(root, "git"), "#!/bin/sh\n[ \"$2\" = 'base:.github/workflows/merge-gate.yaml' ] || exit 1\ncat <<'EOF'\n"+step+"EOF\n")
			swapWrite(t, filepath.Join(root, "check"), swapRead(t, "continue-on-error-check.sh"))
			t.Chdir(root)
			t.Setenv("PATH", root+string(os.PathListSeparator)+os.Getenv("PATH"))
			out, status := swapRun(t, "", "bash", "check", "base")
			if (status != 0) != tc.fail || tc.fail && !strings.Contains(out, "NVKR-E-GATE-UNMET") {
				t.Fatalf("exit %d: %s", status, out)
			}
		})
	}
}

func TestProjectMetricsCollector(t *testing.T) {
	// Exercise both entry points, including the artifact handoff, without a token.
	const gh = `#!/usr/bin/env bash
set -eu
case "$*" in
  *workflows/merge-gate.yaml*created=2027-01-03*|*workflows/merge-gate.yaml*created=2026-12-28*)
    echo '{"total_count":1,"workflow_runs":[{"id":42,"head_branch":"main","head_sha":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","event":"push","created_at":"2027-01-03T21:00:00Z","status":"completed","conclusion":"success","run_attempt":2}]}' ;;
  *workflows/merge-gate.yaml*) echo '{"total_count":0,"workflow_runs":[]}' ;;
  *runs/42/jobs*) echo '{"total_count":1,"jobs":[{"id":11,"name":"tests (cli, 0)","conclusion":"success"}]}' ;;
  'run download 42 '*)
    mkdir -p "$9/merge-gate-tests-cli-0"
    printf '%s\n' '{"Action":"skip","Package":"p","Test":"TestA"}' '{"Action":"pass","Package":"p","Elapsed":1}' > "$9/merge-gate-tests-cli-0/go-test.jsonl" ;;
  'api graphql '*)
    echo '{"data":{"r42":{"databaseId":42,"checkSuite":{"checkRuns":{"totalCount":1,"nodes":[{"name":"gate","conclusion":"SUCCESS"}]}}}}}' ;;
  *runs/42/attempts/1)
    if [[ $FAIL == yes ]]; then exit 17; fi
    echo '{"id":42,"run_attempt":1,"head_sha":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","conclusion":"failure"}' ;;
  *workflows/project-metrics.yml*)
    echo '{"total_count":1,"workflow_runs":[{"id":55,"head_branch":"main","head_sha":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","event":"schedule","created_at":"2027-01-04T09:41:00Z","status":"completed","conclusion":"success","run_attempt":1}]}' ;;
  *artifacts?name=project-metrics-ci-tests*)
    echo '{"total_count":1,"artifacts":[{"id":77,"name":"project-metrics-ci-tests","workflow_run":{"id":55}}]}' ;;
  'run download 55 '*)
    mkdir -p "$9"
    cp "$HARVEST/ci-test-daily.json" "$9/" ;;
  *) exit 99 ;;
esac
`
	root := t.TempDir()
	swapWrite(t, filepath.Join(root, "gh"), gh)
	t.Setenv("PATH", root+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("HARVEST", root)
	t.Setenv("METRICS_AS_OF", "2027-01-04T10:23:00Z")
	if out, status := swapRun(t, "", "bash", "project-metrics.sh", "harvest", root); status != 0 {
		t.Fatalf("harvest: %s", out)
	}
	for _, tc := range []struct {
		name, fail string
	}{
		{"failed request stops collection", "yes"},
		{"high rates are report only", "no"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("FAIL", tc.fail)
			dir := t.TempDir()
			out, status := swapRun(t, "", "bash", "project-metrics.sh", "collect", dir)
			if tc.fail == "yes" {
				if status == 0 || !strings.Contains(out, "NVKR-E-VERIFY-FAILED") {
					t.Fatalf("missing collection error: exit %d: %s", status, out)
				}
				return
			}
			if status != 0 {
				t.Fatalf("collect: %s", out)
			}
			out, status = swapRun(t, "", "bash", "project-metrics.sh", "scorecard", dir)
			if status != 0 || !strings.Contains(out, "| 2026-12-28 | 1 / 1 | 1 | 1 / 1 | 1 |") ||
				out != swapRead(t, filepath.Join(dir, "public/summary.txt")) {
				t.Fatalf("scorecard: %s", out)
			}
		})
	}
}
