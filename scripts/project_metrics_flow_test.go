// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package scripts_test

import (
	"strings"
	"testing"
)

// The collector reads a bare fixture, never the developer's local main.
// Two removed hunks in a literal path both blame the same feature.
func metricsHistory(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	if out, status := swapRun(t, "", "git", "init", "--bare", "--object-format=sha1", dir); status != 0 {
		t.Fatal(out)
	}
	t.Setenv("GIT_DIR", dir)
	t.Setenv("METRICS_MAIN_REF", "refs/remotes/origin/main")
	const history = `commit refs/remotes/origin/main
committer Fixture <fixture@example.invalid> 1798837200 +0000
data <<END
feat(core)!: initial version
END
M 100644 inline pkg/a [1].go
data <<END
first
unchanged
last
END

commit refs/remotes/origin/main
committer Fixture <fixture@example.invalid> 1798923600 +0000
data <<END
fix: rewrite two lines
END
M 100644 inline pkg/a [1].go
data <<END
new first
unchanged
new last
END

commit refs/remotes/origin/main
committer Fixture <fixture@example.invalid> 1799010000 +0000
data <<END
fix: tests only
END
M 100644 inline pkg/example_test.go
data <<END
example
END

done
`
	if out, status := swapRun(t, history, "git", "fast-import", "--quiet"); status != 0 {
		t.Fatal(out)
	}
}

func TestProjectMetricsFlow(t *testing.T) {
	const setup = `include "project-metrics-flow";
		def elapsed($a;$b): business_seconds($a|fromdateiso8601;$b|fromdateiso8601;.business_hours) / 3600;
		{business_hours:{days:[1,2,3,4,5],start_hour_utc:15,hours:12},repair_window_days:14,repair_min_lines:1} as $p
		| {createdAt:"2027-01-01T15:00:00Z",mergedAt:"2027-01-01T19:00:00Z",ready:{nodes:[]},author:{__typename:"User"}} as $pr
		| ("2027-01-04T00:00:00Z"|fromdateiso8601) as $t
		| {sha:"a",week:"2027-01-04",kind:"feat",t:$t} as $feature
		| {sha:"b",week:"2027-01-18",kind:"revert",t:($t+14*86400)} as $fix
		| {fix:"b",cause:"a",lines:1} as $hit
		| $p | `
	for _, tc := range []struct {
		name, filter, want string
		fail               bool
	}{
		{"weekend", `elapsed("2026-12-11T16:00:00Z";"2026-12-14T16:00:00Z")`, "12", false},
		{"outside hours", `elapsed("2026-12-12T05:00:00Z";"2026-12-13T23:00:00Z")`, "0", false},
		{"Friday crosses midnight", `elapsed("2026-12-12T01:00:00Z";"2026-12-12T04:00:00Z")`, "2", false},
		{"year boundary", `elapsed("2026-12-28T10:00:00Z";"2027-01-04T10:00:00Z")`, "60", false},
		{"empty interval", `business_seconds(100;100;.business_hours)`, "0", false},
		{"creation fallback and exclusions", `[{nodes:[$pr,$pr+{author:{__typename:"Bot"}},$pr+{mergedAt:null}]}
			| merged_prs(0;$t) | .merged - .ready]`, "[14400]", false},
		{"missing ready field", `$pr|del(.ready)|{nodes:[.]}|merged_prs(0;$t)`, "invalid ready", true},
		{"ready after merge", `$pr|.ready.nodes=[{createdAt:"2027-01-02T00:00:00Z"}]|{nodes:[.]}|merged_prs(0;$t)`, "chronology", true},
		{"calendar validation", `.business_hours.days=[5,5]|flow_parameters`, "invalid business", true},
		{"minimum validation", `.repair_min_lines=0|flow_parameters`, "repair window", true},
		{"authored path selection", `["a.go","a_test.go","pkg/testdata/in","docs/a","a.md","a/go.sum","pins.lock.yaml",
			"scripts/package-lock.json",".github/nvkr-run/a",".github/workflows/nvkr-run.yml",".github/workflows/nvkr-dev-cleanup.yml",
			".github/workflows/catalog-refresh.yaml"]|map(select(authored_code))`, `["a.go",".github/workflows/nvkr-dev-cleanup.yml"]`, false},
		{"one line inclusive and distinct", `repaired([$feature,$fix];[$hit,$hit];$p)`, `["a"]`, false},
		{"too late", `repaired([$feature,$fix+{t:($fix.t+1)}];[$hit];$p)`, "[]", false},
		{"no lines", `repaired([$feature,$fix];[];$p)`, "[]", false},
		{"minimum lines", `repaired([$feature,$fix];[$hit];$p+{repair_min_lines:2})`, "[]", false},
		{"wrong repair type", `repaired([$feature,$fix+{kind:"feat"}];[$hit];$p)`, "invalid repair", true},
		{"malformed line count", `repaired([$feature,$fix];[$hit+{lines:null}];$p)`, "invalid repair", true},
		{"outside history", `repaired([$fix];[$hit];$p)`, "[]", false},
		{"earlier date", `repaired([$feature,$fix+{t:($t-1)}];[$hit];$p)`, "[]", false},
		{"lag closes exactly", `[$t+21*86400-1,$t+21*86400] | map(. as $now | [{week_start:"2027-01-04"}] |
			flow_series($now;$p;[];[$feature,$fix];[$hit]) | .[0].repair_rate_14d | [.value,.n,.provisional])`,
			`[[1,1,true],[1,1,false]]`, false},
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
