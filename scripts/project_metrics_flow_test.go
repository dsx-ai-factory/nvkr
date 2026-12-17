// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package scripts_test

import (
	"strings"
	"testing"
)

// The collector reads a bare fixture, never the developer's local main.
// Two removed hunks in a literal path both blame the same feature. Earlier
// weeks hold renames: a pure move repairs nothing, a move with one edited
// line repairs only the commit that wrote that line, even beside a second
// rename in the same fix, and a move onto a deleted directory repairs only
// the deleted file's feature. The feature that wrote the edited line is alone
// in its week; the later feature that only appended to that file is in another
// week, so the week counts name the commit the fix repaired. The deleted
// file's feature also has a week to itself, and the weeks with the fixes
// expect no repairs, so a wrong credit cannot offset a missed one.
func metricsHistory(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	if out, status := swapRun(t, "", "git", "init", "--bare", "--object-format=sha1", dir); status != 0 {
		t.Fatal(out)
	}
	t.Setenv("GIT_DIR", dir)
	t.Setenv("METRICS_MAIN_REF", "refs/remotes/origin/main")
	const history = `commit refs/remotes/origin/main
committer Fixture <fixture@example.invalid> 1796385600 +0000
data <<END
feat: add f
END
M 100644 inline pkg/f.go
data <<END
f one
f two
f three
END

commit refs/remotes/origin/main
committer Fixture <fixture@example.invalid> 1796904000 +0000
data <<END
feat: add old
END
M 100644 inline pkg/hb/old.go
data <<END
old one
old two
old three
old four
END

commit refs/remotes/origin/main
committer Fixture <fixture@example.invalid> 1797332400 +0000
data <<END
feat: add b
END
M 100644 inline pkg/b.go
data <<END
b one
b two
END

commit refs/remotes/origin/main
committer Fixture <fixture@example.invalid> 1797337800 +0000
data <<END
feat: extend f
END
M 100644 inline pkg/f.go
data <<END
f one
f two
f three
f four
END

commit refs/remotes/origin/main
committer Fixture <fixture@example.invalid> 1797422400 +0000
data <<END
fix: move b, move f and edit one line
END
R pkg/b.go pkg/c.go
R pkg/f.go pkg/g.go
M 100644 inline pkg/g.go
data <<END
f one
g two
f three
f four
END

commit refs/remotes/origin/main
committer Fixture <fixture@example.invalid> 1797854400 +0000
data <<END
feat: add d
END
M 100644 inline pkg/d.go
data <<END
d one
d two
d three
END

commit refs/remotes/origin/main
committer Fixture <fixture@example.invalid> 1797930000 +0000
data <<END
fix: move d
END
R pkg/d.go pkg/e.go

commit refs/remotes/origin/main
committer Fixture <fixture@example.invalid> 1797937200 +0000
data <<END
feat: add h
END
M 100644 inline pkg/h.go
data <<END
h one
h two
h three
END

commit refs/remotes/origin/main
committer Fixture <fixture@example.invalid> 1798027200 +0000
data <<END
fix: replace hb with h
END
D pkg/hb/old.go
R pkg/h.go pkg/hb

commit refs/remotes/origin/main
committer Fixture <fixture@example.invalid> 1798837200 +0000
data <<END
feat(core)!: initial version
END
M 100644 inline "pkg/a [1]\tb\nc.go"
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
M 100644 inline "pkg/a [1]\tb\nc.go"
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

func TestProjectMetricsLaggedTransitions(t *testing.T) {
	const render = `include "project-metrics";
		("2027-01-25" | midnight | weeks) as $weeks
		| {healthy:{op:"<=",value:0.35},warning:{op:">",value:0.5,consecutive_weeks:2},min_n:10} as $rule
		| to_entries | map({week_start:$weeks[.key], n:20, value:.value, provisional:(.key >= 3)})
		| states($rule; $weeks[-1])
		| map({week_start,repair_rate_14d:.})
		| overview | select(startswith("| Share of changes repaired |"))`
	for _, tc := range []struct{ name, values, want string }{
		{"clear at close", `[0.6,0.7,0.2,0.4,0.3,0.9]`, `0.3 (provisional) | 20 | healthy (changed) | warning | 2027-01-04 |`},
		{"warn at close", `[0.2,0.7,0.6,0.4,0.3,0.1]`, `0.3 (provisional) | 20 | warning (changed) | between | 2027-01-04 |`},
		{"early warning", `[0.2,0.2,0.7,0.6,0.3,0.1]`, `0.3 (provisional) | 20 | warning (changed) | between | 2027-01-11 |`},
		{"old change expires", `[0.4,0.2,0.2,0.4,0.3,0.9]`, `0.3 (provisional) | 20 | healthy | healthy | 2027-01-04 |`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, status := swapRun(t, tc.values, "jq", "-L", ".", "-er", render)
			if status != 0 || !strings.Contains(out, tc.want) {
				t.Fatalf("want %s, exit %d: %s", tc.want, status, out)
			}
		})
	}
}

func TestProjectMetricsFlow(t *testing.T) {
	const setup = `include "project-metrics";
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
		{"creation fallback and exclusions", `[{nodes:[$pr,$pr+{author:{__typename:"Bot"}},$pr+{author:null},$pr+{mergedAt:null}]}
			| merged_prs(0;$t) | .merged - .ready]`, "[14400]", false},
		{"unknown actor", `{nodes:[$pr+{author:{__typename:"Unknown"}}]} | merged_prs(0;$t)`, "unknown PR author", true},
		{"missing author field", `{nodes:[$pr|del(.author)]} | merged_prs(0;$t)`, "unknown PR author", true},
		{"invalid numstat", `("a"*40+" 1 fix: example\u0000bogus") | changes(0;$t)`, "invalid numstat", true},
		{"literal lockfile dot", `"package-lockXjson" | authored_code`, "true", false},
		{"missing ready field", `$pr|del(.ready)|{nodes:[.]}|merged_prs(0;$t)`, "invalid ready", true},
		{"ready after merge", `$pr|.ready.nodes=[{createdAt:"2027-01-02T00:00:00Z"}]|{nodes:[.]}|merged_prs(0;$t)`, "chronology", true},
		{"calendar validation", `.business_hours.days=[5,5]|flow_parameters`, "invalid business", true},
		{"fractional start hour", `.business_hours.start_hour_utc=15.5|flow_parameters`, "invalid business", true},
		{"negative day", `.business_hours.days=[-1]|flow_parameters`, "invalid business", true},
		{"nonnumeric day", `.business_hours.days=["1"]|flow_parameters`, "invalid business", true},
		{"day past Saturday", `.business_hours.days=[7]|flow_parameters`, "invalid business", true},
		{"latest start hour", `.business_hours.start_hour_utc=23|flow_parameters|.business_hours.start_hour_utc`, "23", false},
		{"Sunday and midnight", `.business_hours.days=[0]|.business_hours.start_hour_utc=0|flow_parameters|[.business_hours.days[0],.business_hours.start_hour_utc]`, "[0,0]", false},
		{"minimum validation", `.repair_min_lines=0|flow_parameters`, "repair window", true},
		{"authored path selection", `["a.go","a_test.go","pkg/testdata/in","docs/a","a.md","a/go.sum","pins.lock.yaml",
			"scripts/package-lock.json",".gitlab/nvkr-run/a.yml",".github/nvkr-run/a",".github/workflows/nvkr-run.yml",".github/workflows/nvkr-dev-cleanup.yml",
			".github/workflows/catalog-refresh.yaml",".gitlab-ci.yml"]|map(select(authored_code))`, `["a.go",".github/workflows/nvkr-dev-cleanup.yml",".gitlab-ci.yml"]`, false},
		// 24 hours and two minutes breaches a "> 24" rule; display rounds, the comparison does not.
		{"cycle hours unrounded", `[{week_start:"2027-01-04"}] | flow_series($t;$p;[{week:"2027-01-04",created:0,ready:0,merged:86520}];[];[])
			| .[0].pr_cycle_hours_p75.calendar_from_creation_p75 > 24`, "true", false},
		{"one line inclusive and distinct", `repaired([$feature,$fix];[$hit,$hit];$p)`, `["a"]`, false},
		{"too late", `repaired([$feature,$fix+{t:($fix.t+1)}];[$hit];$p)`, "[]", false},
		{"no lines", `repaired([$feature,$fix];[];$p)`, "[]", false},
		{"minimum lines", `repaired([$feature,$fix];[$hit];$p+{repair_min_lines:2})`, "[]", false},
		{"wrong repair type", `repaired([$feature,$fix+{kind:"feat"}];[$hit];$p)`, "invalid repair", true},
		{"malformed line count", `repaired([$feature,$fix];[$hit+{lines:null}];$p)`, "invalid repair", true},
		{"outside history", `repaired([$fix];[$hit];$p)`, "[]", false},
		{"fix share includes insertions", `[{week_start:"2027-01-04"}] | flow_series($t;$p;[];
			[$feature,$feature+{kind:"fix",sha:"c"}];[]) | .[0].repair_rate_14d | [.value,.fix_revert_share]`, "[0,0.5]", false},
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
