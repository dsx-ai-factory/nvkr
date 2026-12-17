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
	// The collector passes one stream file per shard; the guard counts files.
	dir := t.TempDir()
	first, second := filepath.Join(dir, "first.jsonl"), filepath.Join(dir, "second.jsonl")
	const pkg = `{"Action":"pass","Package":"q","Elapsed":1}` + "\n"
	swapWrite(t, first, events)
	swapWrite(t, second, `{"Action":"pass","Package":"q","Test":"TestQ"}`+"\n"+pkg)
	for _, tc := range []struct {
		name, second, want string
		ok                 bool
	}{
		{"two shard files", second, `"tests_top":4`, true},
		{"file without a package result", filepath.Join(dir, "third.jsonl"), "shard without", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if !tc.ok {
				swapWrite(t, tc.second, `{"Action":"pass","Package":"q","Test":"TestQ"}`+"\n")
			}
			out, status := swapRun(t, "", "jq", "-nRce", "--arg", "day", "2027-01-03", "--argjson", "run", "42",
				"--argjson", "shards", "2", "-f", "project-metrics-harvest.jq", first, tc.second)
			if (status == 0) != tc.ok || !strings.Contains(out, tc.want) {
				t.Fatalf("exit %d: %s", status, out)
			}
		})
	}
}

func TestProjectMetricsSeries(t *testing.T) {
	const canceled = `"cancelled"` //nolint:misspell // GitHub conclusion enum spelling.
	const setup = `include "project-metrics";
		("2027-01-04T10:23:00Z" | fromdateiso8601) as $now
		| {id:1,event:"pull_request",created_at:"2027-01-01T00:00:00Z",run_attempt:3,
		   head_sha:"a",conclusion:"success"} as $r
		| [{id:1,jobs:101}] as $j
		| [{id:1,run_attempt:1,head_sha:"a",conclusion:"action_required"},
		   {id:1,run_attempt:2,head_sha:"a",conclusion:` + canceled + `}] as $a
		| ($r + {head_sha:("a"*40),head_branch:"feature",status:"completed"}) as $run
		| {id:9,expired:false,name:"project-metrics-ci-tests-2"} as $artifact
		| {day:"2027-01-03",run_id:2,tests_top:100,tests_top_skip:5,tests_top_fail:0,
		   failures:[],package_seconds_sum:3} as $d
		| ($r + {jobs:1,earlier_failed:true}) as $g
		| ($g + {event:"push",head_branch:"main",restored:("2027-01-01T00:20:00Z" | fromdateiso8601)}) as $push
		| `
	for _, tc := range []struct {
		name, expr, want string
		fail             bool
	}{
		{"last green main", `[$r+{id:3,event:"push",head_branch:"main"}, $r+{id:4,event:"push",head_branch:"other"}, $r+{id:1,event:"push",head_branch:"main"}] | last_green.id`, "3", false},
		{"idle day", `[$r] | last_green`, "null", false},
		{"pending approval", `[{total_count:1,workflow_runs:[$run+{status:"action_required",conclusion:null}]}]|runs|map(select(.conclusion|verdict))`, "[]", false},
		{"deleted fork", `[{total_count:1,workflow_runs:[$run+{head_branch:null}]}]|runs|.[0].conclusion`, `"success"`, false},
		{"unknown status", `[{total_count:1,workflow_runs:[$run+{status:"unknown",conclusion:null}]}]|runs`, "invalid workflow", true},
		{"bad branch type", `[{total_count:1,workflow_runs:[$run+{head_branch:4}]}]|runs`, "invalid workflow", true},
		{"disjoint days", `[$now|run_windows] | [length, .[-2][1], .[-1][]]`, `[36,"2027-01-03T23:59:59Z","2027-01-04T00:00:00Z","2027-01-04T10:23:00Z"]`, false},
		{"every unexpired attempt", `[{total_count:3,artifacts:[$artifact,$artifact+{id:10,expired:true},$artifact+{id:8,name:"project-metrics-ci-tests-1"}]}]|harvest_artifacts|map(.name)`, `["project-metrics-ci-tests-2","project-metrics-ci-tests-1"]`, false},
		{"weekly producer", `[{total_count:1,artifacts:[$artifact+{name:"project-metrics"}]}]|harvest_artifacts`, "[]", false},
		{"duplicate day", `[{sample:$d,artifact_id:3},{sample:($d+{run_id:1}),artifact_id:2}]|latest_samples|map(.run_id)`, "[2]", false},
		{"missing page", `[{total_count:2,workflow_runs:[$r]}]|runs`, "incomplete", true},
		{"missing suite", `[$r]|gate_facts([];$a)`, "missing check suite", true},
		{"approval and cancel", `[$r]|gate_facts($j;$a)|.[0].earlier_failed`, "false", false},
		{"failed first", `[$r]|gate_facts($j;$a|.[0].conclusion="failure")|.[0].earlier_failed`, "true", false},
		{"timed out second", `[$r]|gate_facts($j;$a|.[1].conclusion="timed_out")|.[0].earlier_failed`, "true", false},
		{"wrong commit", `[$r]|gate_facts($j;$a|.[0].head_sha="b")`, "invalid earlier", true},
		{"missing first", `[$r]|gate_facts($j;$a[1:])`, "invalid earlier", true},
		{"unknown conclusion", `[$r]|gate_facts($j;$a|.[0].conclusion="unknown")`, "invalid earlier", true},
		{"year boundary and exclusions", `weekly($now;[$g,$g+{conclusion:"failure"},$g+{jobs:0},
			$g+{event:"workflow_dispatch"},$g+{conclusion:` + canceled + `}];[$d];5)[-2].rerun_to_green_rate`,
			`{"week_start":"2026-12-28","value":0.5,"n":2,"reruns_to_green":1}`, false},
		{"pooled not averaged", `weekly($now;[$g];[$d,$d+{day:"2027-01-02",run_id:3,tests_top:900}];5)[-2].ci_skipped_test_share.value`, "0.01", false},
		{"empty week", `weekly($now;[$g];[$d];5)[-3].ci_skipped_test_share.value`, "null", false},
		{"current week", `weekly($now;[$g];[$d];5)[-1].in_progress`, "true", false},
		{"count drop", `weekly($now;[$g];[$d,$d+{day:"2026-12-27",run_id:3,tests_top:110}];5)[-2].test_count_drop`, "true", false},
		{"drop above 100 percent", `weekly($now;[$g];[$d];101)`, "invalid test drop", true},
		{"display rounds only the text", `21 / 1049 | [. > 0.02, display]`, `[true,"0.02"]`, false},
		{"even median", `[[40,10,30,20],[100,100,100,200,200,200],[1,2,3],[]] | map(median)`, "[25,150,2,null]", false},
		{"no runs", `weekly($now;[];[$d];5)`, "empty gate", true},
		{"no tests", `weekly($now;[$g];[{day:$d.day,run_id:null}];5)`, "empty gate", true},
		{"invalid skips", `weekly($now;[$g];[$d+{tests_top_skip:101}];5)`, "invalid daily", true},
		{"one missing day across five reports", `[range(5) as $i
			| weekly($now+$i*604800;[$push,$push+{id:2}];[$d+{day:"2026-12-31"}];5)[-2-$i]
			| [.rerun_to_green_rate.n,.ci_skipped_test_share.value,.ci_skipped_test_share.missing_days,.ci_skipped_test_share.incomplete]]
			| unique`, `[[2,0.05,1,true]]`, false},
		{"gap visible in summary", `weekly($now;[$push];[$d];5) | reliability`, `0.05 (incomplete) | 1 | 1 |`, false},
		{"no sample this week", `weekly($now;[$push];[$d+{day:"2026-12-27"}];5)[-2].ci_skipped_test_share
			| [.value,.missing_days,.incomplete]`, `[null,1,true]`, false},
		{"earlier green attempt expects a sample", `weekly($now;[$push+{conclusion:"failure",restored:($now-259200)}];[$d];5)[-2]
			.ci_skipped_test_share.missing_days`, "1", false},
		{"green after the report expects no sample", `weekly($now;[$push+{restored:($now+60)}];[$d];5)[-2]
			.ci_skipped_test_share.missing_days`, "0", false},
		{"lookback week", `$now | [lookback_windows] | [length,.[0][0],.[-1][1]]`, `[7,"2026-11-23T00:00:00Z","2026-11-29T23:59:59Z"]`, false},
		{"today not missing", `weekly($now;[$push+{created_at:($now|todateiso8601)}];[$d];5)[-1].ci_skipped_test_share.missing_days`, `0`, false},
		{"quiet days not missing", `weekly($now;[$g];[$d];5)[-2].ci_skipped_test_share.incomplete`, `false`, false},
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
	requireManagementShellTools(t)
	t.Setenv("GITHUB_ACTIONS", "false")
	const step = "  - name: diagnostic\n    continue-on-error: true\n"
	const one = `{"rules":{"merge_gate_continue_on_error_max":{"value":1}}}`
	const zero = `{"rules":{"merge_gate_continue_on_error_max":{"value":0}}}`
	const added = "Make the new check blocking"
	const literal = "use a literal boolean"
	const external = "use an external action"
	for _, tc := range []struct {
		name, head, thresholds string
		want                   string // empty when the check passes
	}{
		{"unchanged", step, one, ""},
		{"removed and ceiling lowered", "", zero, ""},
		{"stale ceiling", "", one, "Set merge_gate_continue_on_error_max"},
		{"decimal ceiling", step, `{"rules":{"merge_gate_continue_on_error_max":{"value":1.0}}}`, "plain decimal integer"},
		{"exponent ceiling", step, `{"rules":{"merge_gate_continue_on_error_max":{"value":1e20}}}`, "plain decimal integer"},
		{"overflowing ceiling", step, `{"rules":{"merge_gate_continue_on_error_max":{"value":10000000000000000000001}}}`, "plain decimal integer"},
		{"comments and false", step + "# continue-on-error: true\n  - continue-on-error: false\n", one, ""},
		{"added despite raised ceiling", step + "  - continue-on-error: true # diagnostic\n", `{"rules":{"merge_gate_continue_on_error_max":{"value":2}}}`, added},
		{"expression", step + "  - continue-on-error: ${{ true }}\n", one, literal},
		{"inline", step + "  - {run: test, continue-on-error: true}\n", one, added},
		{"alias", "  - &report\n    name: diagnostic\n    continue-on-error: true\n  - *report\n", one, added},
		{"alias of a blocking step", step + "  - &blocking\n    run: test\n  - *blocking\n", one, ""},
		{"capitalized", step + "  - continue-on-error: True\n", one, added},
		{"capitalized key", step + "  - Continue-On-Error: true\n", one, added},
		{"tagged step", step + "  - !step\n    continue-on-error: true\n", one, added},
		{"inline merge key", step + "  - <<: {continue-on-error: true}\n    run: test\n", one, literal},
		{"aliased merge key", step + "  - &base {run: test}\n  - <<: *base\n    name: copy\n", one, literal},
		{"tagged non-canonical boolean", step + "  - continue-on-error: !!bool yes\n", one, literal},
		{"non-string action", step + "  - uses: [./.github/actions/new]\n", one, external},
		{"second document", step + "---\n" + step, one, "use a single YAML document"},
		{"script text", step + "  - run: |\n      cat <<EOF\n      continue-on-error: true\n      EOF\n", one, ""},
		{"unchecked local action", step + "  - uses: ./.github/actions/new\n", one, external},
		{"capitalized local action", step + "  - Uses: ./.github/actions/new\n", one, external},
		{"folded action", step + "  - uses: >-\n      ./.github/actions/new\n", one, external},
		{"explicit key", step + "  - ? continue-on-error\n    : true\n", one, added},
		{"escaped key", step + `  - "continue-on-\u0065rror": true`, one, added},
		{"quoted key", step + `  - "continue-on-error": true`, one, added},
		{"comment line inside a quoted scalar", step + "  - {name: \"a\n    # b\", continue-on-error: true, run: \"true\"}\n", one, added},
		{"line separator", step + "  # c   - name: d     continue-on-error: true\n", one, added},
		{"carriage return", step + "  # c\r  - name: d\r    continue-on-error: true\n", one, added},
		{"escaped line break in key", step + "  - ? \"continue-\\\n    on-error\"\n    : true\n", one, added},
		{"punctuated alias", "  - &.r\n    name: diagnostic\n    continue-on-error: true\n  - *.r\n", one, added},
		{"flow alias after quoted key", `{"a":&j {steps: [{run: x, continue-on-error: true}]}, "b":*j}` + "\n", one, added},
		{"escaped local action", step + `  - uses: "\x2e/.github/actions/new"` + "\n", one, external},
		{"tagged local action", step + "  - uses: !!str ./.github/actions/new\n", one, external},
		{"multi-line quoted local action", step + "  - uses: \"\\\n      ./.github/actions/new\"\n", one, external},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			swapWrite(t, filepath.Join(root, ".github/workflows/merge-gate.yaml"), tc.head)
			swapWrite(t, filepath.Join(root, ".github/project-metrics/thresholds.json"), tc.thresholds)
			swapWrite(t, filepath.Join(root, "git"), "#!/bin/sh\n[ \"$2\" = 'base:.github/workflows/merge-gate.yaml' ] || exit 1\ncat <<'EOF'\n"+step+"EOF\n")
			swapWrite(t, filepath.Join(root, "check"), swapRead(t, "continue-on-error-check.sh"))
			t.Chdir(root)
			t.Setenv("PATH", root+string(os.PathListSeparator)+os.Getenv("PATH"))
			out, status := swapRun(t, "", "bash", "check", "base")
			if (status != 0) != (tc.want != "") || tc.want != "" &&
				(!strings.Contains(out, "::error file=.github/workflows/merge-gate.yaml::[NVKR-E-GATE-UNMET]") || !strings.Contains(out, tc.want)) {
				t.Fatalf("exit %d: %s", status, out)
			}
		})
	}
}

func TestProjectMetricsEventBase(t *testing.T) {
	base := strings.Repeat("a", 40)
	for _, tc := range []struct {
		event, sha, want string
		fail             bool
	}{
		{"pull_request", base, "fetch --no-tags --depth=1 origin " + base, false},
		{"merge_group", base, "show " + base + ":.github/workflows/merge-gate.yaml", false},
		{"push", strings.Repeat("0", 40), "show HEAD:", false},
		{"pull_request", "", "invalid event base", true},
		{"push", base, "could not fetch", true},
	} {
		t.Run(tc.event, func(t *testing.T) {
			if !tc.fail {
				requireManagementShellTools(t)
			}
			root := t.TempDir()
			swapWrite(t, filepath.Join(root, ".github/workflows/merge-gate.yaml"), "name: Merge Gate\n")
			swapWrite(t, filepath.Join(root, ".github/project-metrics/thresholds.json"), `{"rules":{"merge_gate_continue_on_error_max":{"value":0}}}`)
			swapWrite(t, filepath.Join(root, "check"), swapRead(t, "continue-on-error-check.sh"))
			swapWrite(t, filepath.Join(root, "git"), `#!/bin/sh
echo "$*" >&2
case $1 in
  cat-file) exit 1 ;;
  -c) [ "$GITHUB_EVENT_NAME" != push ] ;;
  show) echo 'name: Merge Gate' ;;
  *) exit 1 ;;
esac
`)
			swapWrite(t, filepath.Join(root, "timeout"), "#!/bin/sh\nshift 2\nexec \"$@\"\n")
			t.Chdir(root)
			t.Setenv("PATH", root+string(os.PathListSeparator)+os.Getenv("PATH"))
			t.Setenv("GITHUB_ACTIONS", "true")
			t.Setenv("GITHUB_EVENT_NAME", tc.event)
			out, status := swapRun(t, "", "bash", "check", tc.sha)
			if (status != 0) != tc.fail || !strings.Contains(out, tc.want) {
				t.Fatalf("exit %d: %s", status, out)
			}
		})
	}
}

func TestProjectMetricsCollector(t *testing.T) {
	// Exercise both entry points, including the artifact handoff, without a token.
	const gh = `#!/usr/bin/env bash
set -eu
# Record any request made after the failed one.
if [[ -n ${FAILED:-} && -e $FAILED ]]; then touch "$FAILED.after"; fi
if [[ -n ${UNEXPECTED_CALL:-} ]]; then touch "$UNEXPECTED_CALL"; exit 99; fi
case "$*" in
  *workflows/merge-gate.yaml*created=2027-01-03*)
    echo '{"total_count":1,"workflow_runs":[{"id":42,"head_branch":"main","head_sha":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","event":"push","created_at":"2027-01-03T21:00:00Z","updated_at":"2027-01-04T00:10:00Z","status":"completed","conclusion":"success","run_attempt":2}]}' ;;
  *workflows/merge-gate.yaml*created=2027-01-02*)
    echo '{"total_count":1,"workflow_runs":[{"id":43,"head_branch":"feature","head_sha":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","event":"pull_request","created_at":"2027-01-02T21:00:00Z","status":"completed","conclusion":"failure","run_attempt":1}]}' ;;
  *workflows/merge-gate.yaml*created=2027-01-04*)
    echo '{"total_count":1,"workflow_runs":[{"id":44,"head_branch":"main","head_sha":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","event":"push","created_at":"2027-01-04T09:00:00Z","updated_at":"2027-01-04T09:10:00Z","status":"in_progress","conclusion":null,"run_attempt":2}]}' ;;
  *workflows/merge-gate.yaml*created=2026-11-29T*'&event=push&branch=main'*)
    # Only the main-push lookback request sees main's state before the reported weeks:
    # LOOKBACK=yes is an outage that began there, no a green push, none no verdict.
    case ${LOOKBACK:-} in
      yes)
        echo '{"total_count":1,"workflow_runs":[{"id":40,"head_branch":"main","head_sha":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","event":"push","created_at":"2026-11-29T20:00:00Z","updated_at":"2026-11-29T20:30:00Z","status":"completed","conclusion":"failure","run_attempt":1}]}' ;;
      none) echo '{"total_count":0,"workflow_runs":[]}' ;;
      *) echo '{"total_count":1,"workflow_runs":[{"id":39,"head_branch":"main","head_sha":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","event":"push","created_at":"2026-11-29T18:00:00Z","updated_at":"2026-11-29T18:30:00Z","status":"completed","conclusion":"success","run_attempt":1}]}' ;;
    esac ;;
  *workflows/merge-gate.yaml*) echo '{"total_count":0,"workflow_runs":[]}' ;;
  *runs/42/jobs*) echo '{"total_count":1,"jobs":[{"id":11,"name":"tests (cli, 0)","conclusion":"success"}]}' ;;
  'run download 42 '*)
    mkdir -p "$9/merge-gate-tests-cli-0"
    printf '%s\n' '{"Action":"skip","Package":"p","Test":"TestA"}' '{"Action":"pass","Package":"p","Elapsed":1}' > "$9/merge-gate-tests-cli-0/go-test.jsonl" ;;
  *pullRequests*cursor=null)
    echo '{"data":{"repository":{"pullRequests":{"pageInfo":{"hasNextPage":true,"endCursor":"next"},"nodes":[{"number":7,"updatedAt":"2027-01-03T04:00:00Z",
      "createdAt":"2026-12-28T17:00:00Z","mergedAt":"2027-01-03T04:00:00Z","author":{"__typename":"User"},"ready":{"nodes":[{"createdAt":"2027-01-01T21:00:00Z"}]},
      "timelineItems":{"pageInfo":{"hasNextPage":true,"endCursor":"older"},"nodes":[{"__typename":"AddedToMergeQueueEvent","createdAt":"2027-01-03T02:00:00Z"}]}}]}}}}' ;;
  *pullRequests*cursor=next)
    if [[ ${CURSOR_LOOP:-} == yes ]]; then
      echo '{"data":{"repository":{"pullRequests":{"pageInfo":{"hasNextPage":true,"endCursor":"loop"},"nodes":[
        {"number":8,"updatedAt":"2027-01-03T04:00:00Z","mergedAt":null,"timelineItems":{"pageInfo":{"hasNextPage":false},"nodes":[]}}]}}}}'
      exit
    fi
    echo '{"data":{"repository":{"pullRequests":{"pageInfo":{"hasNextPage":true,"endCursor":"stop"},"nodes":[
      {"number":7,"updatedAt":"2027-01-03T04:00:00Z","timelineItems":{"pageInfo":{"hasNextPage":false},"nodes":[{"__typename":"RemovedFromMergeQueueEvent","createdAt":"2027-01-03T03:00:00Z","reason":"failed_checks"}]}},
      {"number":6,"updatedAt":"2026-01-01T00:00:00Z","mergedAt":null,"timelineItems":{"pageInfo":{"hasNextPage":false},"nodes":[]}}]}}}}' ;;
  *pullRequests*cursor=loop)
    echo '{"data":{"repository":{"pullRequests":{"pageInfo":{"hasNextPage":true,"endCursor":"next"},"nodes":[
      {"number":9,"updatedAt":"2027-01-03T04:00:00Z","mergedAt":null,"timelineItems":{"pageInfo":{"hasNextPage":false},"nodes":[]}}]}}}}' ;;
  *timelineCursor=older)
    if [[ ${TIMELINE_LOOP:-} == yes ]]; then
      echo '{"data":{"repository":{"pullRequest":{"timelineItems":{"pageInfo":{"hasNextPage":true,"endCursor":"newer"},"nodes":[{"__typename":"AddedToMergeQueueEvent","createdAt":"2027-01-03T02:30:00Z"}]}}}}}'
      exit
    fi
    echo '{"data":{"repository":{"pullRequest":{"timelineItems":{"pageInfo":{"hasNextPage":false},"nodes":[{"__typename":"RemovedFromMergeQueueEvent","createdAt":"2027-01-03T03:00:00Z","reason":"failed_checks"}]}}}}}' ;;
  *timelineCursor=newer)
    echo '{"data":{"repository":{"pullRequest":{"timelineItems":{"pageInfo":{"hasNextPage":true,"endCursor":"older"},"nodes":[{"__typename":"AddedToMergeQueueEvent","createdAt":"2027-01-03T02:40:00Z"}]}}}}}' ;;
  'api graphql '*checkSuite*)
    if [[ ! -e $RETRY_MARKER ]]; then
      touch "$RETRY_MARKER"
      echo '{"partial":'
      echo 'unexpected EOF' >&2
      exit 1
    fi
    lookback=''
    if [[ $* == *r39:* ]]; then
      lookback='"r39":{"databaseId":39,"checkSuite":{"checkRuns":{"totalCount":101},"gate":{"nodes":[{"completedAt":"2026-11-29T18:30:00Z"}]},"check":{"nodes":[{"conclusion":"SUCCESS"}]}}},'
    fi
    if [[ $* == *r40:* ]]; then
      lookback='"r40":{"databaseId":40,"checkSuite":{"checkRuns":{"totalCount":101},"gate":{"nodes":[{"completedAt":"2026-11-29T20:30:00Z"}]},"check":{"nodes":[{"conclusion":"FAILURE"}]}}},'
    fi
    echo '{"data":{'"$lookback"'"r42":{"databaseId":42,"checkSuite":{"checkRuns":{"totalCount":1},"gate":{"nodes":[]},"check":{"nodes":[]}}},
      "r44":{"databaseId":44,"checkSuite":{"checkRuns":{"totalCount":1},"gate":{"nodes":[]},"check":{"nodes":[]}}},
      "r43":{"databaseId":43,"checkSuite":{"checkRuns":{"totalCount":101},"gate":{"nodes":[{"completedAt":"2027-01-02T21:08:00Z"}]},"check":{"nodes":[{"conclusion":"FAILURE"}]}}}}}' ;;
  *runs/44/attempts/1)
    echo '{"id":44,"run_attempt":1,"head_sha":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","conclusion":"failure","updated_at":"2027-01-04T09:10:00Z"}' ;;
  *runs/42/attempts/1)
    if [[ $FAIL == yes ]]; then touch "$FAILED"; exit 17; fi
    echo '{"id":42,"run_attempt":1,"head_sha":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","conclusion":"failure","updated_at":"2027-01-03T21:10:00Z"}' ;;
  *workflows/project-metrics.yml*)
    # With SECOND_RUN=retry, run 55 is retried after run 56 and its attempt 4 holds the highest ID.
    attempt=3; if [[ ${SECOND_RUN:-} == retry ]]; then attempt=4; fi
    run55='{"id":55,"head_branch":"main","head_sha":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","event":"schedule","created_at":"2027-01-04T09:41:00Z","status":"completed","conclusion":"success","run_attempt":'"$attempt"'}'
    # A newer producer whose attempt 1 holds a higher artifact ID than run 55's
    # attempt 3. It failed after uploading, so status=success would hide it.
    run56='{"id":56,"head_branch":"main","head_sha":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","event":"workflow_dispatch","created_at":"2027-01-04T09:50:00Z","status":"completed","conclusion":"failure","run_attempt":1}'
    if [[ ${SECOND_RUN:-no} != no && $* != *status=success* ]]; then
      echo '{"total_count":2,"workflow_runs":['"$run56,$run55"']}'
    else
      echo '{"total_count":1,"workflow_runs":['"$run55"']}'
    fi ;;
  *runs/56/artifacts?per_page=100)
    echo '{"total_count":1,"artifacts":[{"id":80,"name":"project-metrics-ci-tests-1","expired":false}]}' ;;
  'run download 56 '*'-n project-metrics-ci-tests-1 '*)
    mkdir -p "$9"
    jq -c '.tests_top = 7' "$HARVEST/ci-test-daily.json" > "$9/ci-test-daily.json" ;;
  *runs/55/artifacts?per_page=100)
    older='{"id":78,"name":"project-metrics-ci-tests-2","expired":false}'
    newer='{"id":79,"name":"project-metrics-ci-tests-3","expired":false}'
    if [[ ${NEWER_FIRST:-} == yes ]]; then pair="$newer,$older"; else pair="$older,$newer"; fi
    if [[ ${SECOND_RUN:-} == retry ]]; then
      echo '{"total_count":4,"artifacts":[{"id":77,"name":"project-metrics-ci-tests-1","expired":false},'"$pair"',{"id":81,"name":"project-metrics-ci-tests-4","expired":false}]}'
    else
      echo '{"total_count":3,"artifacts":[{"id":77,"name":"project-metrics-ci-tests-1","expired":false},'"$pair"']}'
    fi ;;
  'run download 55 '*'-n project-metrics-ci-tests-4 '*)
    mkdir -p "$9"
    jq -c '.tests_top = 9' "$HARVEST/ci-test-daily.json" > "$9/ci-test-daily.json" ;;
  'run download 55 '*'-n project-metrics-ci-tests-1 '*)
    mkdir -p "$9"
    sed 's/2027-01-03/2026-12-30/' "$HARVEST/ci-test-daily.json" > "$9/ci-test-daily.json" ;;
  'run download 55 '*'-n project-metrics-ci-tests-3 '*)
    mkdir -p "$9"
    jq -c '.tests_top = 3' "$HARVEST/ci-test-daily.json" > "$9/ci-test-daily.json" ;;
  'run download 55 '*'-n project-metrics-ci-tests-2 '*)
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
	metricsHistory(t)
	if out, status := swapRun(t, "", "bash", "project-metrics.sh", "harvest", root); status != 0 {
		t.Fatalf("harvest: %s", out)
	}
	t.Run("used directory rejected before API calls", func(t *testing.T) {
		dir := t.TempDir()
		swapWrite(t, filepath.Join(dir, "public/summary.txt"), "existing")
		marker := filepath.Join(dir, "called")
		t.Setenv("UNEXPECTED_CALL", marker)
		out, status := swapRun(t, "", "bash", "project-metrics.sh", "collect", dir)
		if _, err := os.Stat(marker); status != 2 || !os.IsNotExist(err) || !strings.Contains(out, "[NVKR-E-USAGE]") || !strings.Contains(out, "already holds metrics") {
			t.Fatalf("collector reached API or accepted used directory: exit %d: %s", status, out)
		}
	})
	t.Run("usage errors are coded", func(t *testing.T) {
		for _, args := range [][]string{{}, {"harvest"}, {"other", t.TempDir()}} {
			out, status := swapRun(t, "", "bash", append([]string{"project-metrics.sh"}, args...)...)
			if status != 2 || !strings.Contains(out, "[NVKR-E-USAGE]") {
				t.Fatalf("%q: exit %d: %s", args, status, out)
			}
		}
	})
	t.Run("harvest never replaces a summary", func(t *testing.T) {
		before := swapRead(t, filepath.Join(root, "ci-test-daily.json"))
		out, status := swapRun(t, "", "bash", "project-metrics.sh", "harvest", root)
		if status != 2 || !strings.Contains(out, "already exists") || swapRead(t, filepath.Join(root, "ci-test-daily.json")) != before {
			t.Fatalf("second harvest: exit %d: %s", status, out)
		}
	})
	for _, tc := range []struct{ name, env, want string }{
		{"repeated pull request cursor", "CURSOR_LOOP", "repeated pull request cursor"},
		{"repeated timeline cursor", "TIMELINE_LOOP", "repeated timeline cursor for pull request #7"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("FAIL", "no")
			t.Setenv(tc.env, "yes")
			dir := t.TempDir()
			t.Setenv("RETRY_MARKER", filepath.Join(dir, "retried"))
			out, status := swapRun(t, "", "bash", "project-metrics.sh", "collect", dir)
			if status == 0 || !strings.Contains(out, tc.want) {
				t.Fatalf("exit %d: %s", status, out)
			}
		})
	}
	for _, tc := range []struct{ fault, want string }{
		{"missing ref", "cannot resolve main history"},
		{"shallow", "full history required"},
		{"empty diff", "expected deleted lines in repair diff"},
		{"empty blame", "incomplete repair attribution"},
	} {
		t.Run(tc.fault, func(t *testing.T) {
			dir := t.TempDir()
			marker := filepath.Join(dir, "called")
			t.Setenv("UNEXPECTED_CALL", marker)
			t.Setenv("HISTORY_FAULT", tc.fault)
			t.Setenv("ORIGINAL_PATH", os.Getenv("PATH"))
			swapWrite(t, filepath.Join(dir, "git"), `#!/bin/sh
case "$HISTORY_FAULT:$*" in
  shallow:*--is-shallow-repository) echo true; exit 0 ;;
  "empty diff:"*" diff "*|"empty blame:"*" blame "*) exit 0 ;;
esac
PATH=$ORIGINAL_PATH exec git "$@"
`)
			t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
			if tc.fault == "missing ref" {
				t.Setenv("METRICS_MAIN_REF", "refs/heads/absent")
			}
			out, status := swapRun(t, "", "bash", "project-metrics.sh", "collect", dir)
			if _, err := os.Stat(marker); status == 0 || !os.IsNotExist(err) ||
				!strings.Contains(out, "NVKR-E-VERIFY-FAILED") || !strings.Contains(out, tc.want) {
				t.Fatalf("expected %q before API calls: exit %d: %s", tc.want, status, out)
			}
		})
	}
	for _, tc := range []struct {
		name, fail, newerFirst, secondRun, row, lookback, restore string
	}{
		{"failed request stops collection", "yes", "no", "no", "", "no", ""},
		// Same-day artifacts in both API orders: the highest ID wins either way.
		{"high rates are report only, newer artifact last", "no", "no", "no", "| 2026-12-28 | 1 / 2 | 0.5 | 2 / 4 | 0.5 | 2 | 0 | 2 |", "no", "| Time to restore main p90 (min) | 180 | 1 | warning (changed) | healthy |"},
		{"high rates are report only, newer artifact first", "no", "yes", "no", "| 2026-12-28 | 1 / 2 | 0.5 | 2 / 4 | 0.5 | 2 | 0 | 2 |", "no", "| Time to restore main p90 (min) | 180 | 1 | warning (changed) | healthy |"},
		// Attempt numbers are per run: run 56 attempt 1 (ID 80) beats run 55 attempt 3 (ID 79).
		{"highest artifact ID wins across producer runs", "no", "no", "yes", "| 2026-12-28 | 1 / 2 | 0.5 | 2 / 8 | 0.25 | 2 | 0 | 4 |", "no", "| Time to restore main p90 (min) | 180 | 1 | warning (changed) | healthy |"},
		// A main push that failed in the lookback week is listed only by the main-push lookback request.
		{"lookback outage carries into the reported weeks", "no", "no", "no", "| 2026-12-28 | 1 / 2 | 0.5 | 2 / 4 | 0.5 | 2 | 0 | 2 |", "yes", "| Time to restore main p90 (min) | — | 0 | warning | — | 2026-11-30 |"},
		// With no main verdict before the reported weeks, an outage may predate the first one,
		// so weeks up to it are incomplete: a breach still warns, but an empty week is not healthy.
		{"unknown start before the first main verdict", "no", "no", "no", "| 2026-12-28 | 1 / 2 | 0.5 | 2 / 4 | 0.5 | 2 | 0 | 2 |", "none", "| Time to restore main p90 (min) | 180 (incomplete) | 1 | warning | — | 2026-12-28 | — (incomplete) / — (incomplete) / — (incomplete) / 180 (incomplete) |"},
		// Selection is global: a later retry of the older run 55 (ID 81) beats the newer run 56 (ID 80).
		{"later retry of an older producer wins", "no", "no", "retry", "| 2026-12-28 | 1 / 2 | 0.5 | 2 / 10 | 0.2 | 2 | 0 | 5 |", "no", "| Time to restore main p90 (min) | 180 | 1 | warning (changed) | healthy |"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("FAIL", tc.fail)
			t.Setenv("NEWER_FIRST", tc.newerFirst)
			t.Setenv("SECOND_RUN", tc.secondRun)
			t.Setenv("LOOKBACK", tc.lookback)
			dir := t.TempDir()
			t.Setenv("RETRY_MARKER", filepath.Join(dir, "retried"))
			t.Setenv("FAILED", filepath.Join(dir, "failed"))
			out, status := swapRun(t, "", "bash", "project-metrics.sh", "collect", dir)
			if tc.fail == "yes" {
				if status == 0 || !strings.Contains(out, "NVKR-E-VERIFY-FAILED") {
					t.Fatalf("missing collection error: exit %d: %s", status, out)
				}
				if _, err := os.Stat(filepath.Join(dir, "failed")); err != nil {
					t.Fatalf("collector stopped before the injected failure: %s", out)
				}
				if _, err := os.Stat(filepath.Join(dir, "failed.after")); !os.IsNotExist(err) {
					t.Fatalf("collector made a request after the failed one: %s", out)
				}
				return
			}
			if status != 0 {
				t.Fatalf("collect: %s", out)
			}
			out, status = swapRun(t, "", "bash", "project-metrics.sh", "scorecard", dir)
			if status != 0 || !strings.Contains(out, tc.row) ||
				!strings.Contains(out, "| Queue ejection rate | 1 | 1 |") ||
				!strings.Contains(out, "Queue: 1 failed-check removals") ||
				!strings.Contains(out, "Main still red: 73 minutes") ||
				!strings.Contains(out, "| PR cycle p75 (business hours) | 6 | 1 |") ||
				!strings.Contains(out, "| Share of changes repaired | 0.5 (provisional) | 2 |") ||
				!strings.Contains(out, tc.restore) ||
				!strings.Contains(out, "| Code PR gate p90 (min) | 8 | 1 |") ||
				out != swapRead(t, filepath.Join(dir, "public/summary.txt")) {
				t.Fatalf("scorecard: %s", out)
			}
			// Renames in each week pin which feature each fix repaired.
			for week, want := range map[string]string{
				"2026-11-30": "[1,1]", // "add f" alone: it wrote the line a later fix edits
				"2026-12-07": "[1,1]", // "add old" alone: it wrote the file deleted under a later move's destination
				"2026-12-14": "[3,0]", // edited move beside a pure move; "extend f" only appended an untouched line
				"2026-12-21": "[4,0]", // pure move, and a move onto the deleted directory
			} {
				out, status := swapRun(t, "", "jq", "-c", "[.repair_rate_14d.n, .repair_rate_14d.repaired]", filepath.Join(dir, "public", week+".json"))
				if status != 0 || strings.TrimSpace(out) != want {
					t.Fatalf("%s repairs = %s, want %s", week, out, want)
				}
			}
		})
	}
}
