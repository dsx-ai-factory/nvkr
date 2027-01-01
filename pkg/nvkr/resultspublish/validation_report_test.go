// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package resultspublish_test

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/resultspublish"
)

func junitOf(cases ...string) string {
	return `<?xml version="1.0" encoding="UTF-8"?>` + "\n<testsuites>\n<testsuite name=\"s\">\n" +
		strings.Join(cases, "\n") + "\n</testsuite>\n</testsuites>\n"
}

const (
	passingJUnitCase = `<testcase name="TestPasses" classname="s"></testcase>`
	failingJUnitCase = `<testcase name="TestFails" classname="s"><failure message="boom">first line` + "\n" +
		`second line</failure></testcase>`
)

// reportOf is a report whose digest and length are those of its bytes.
func reportOf(raw string) *resultspublish.ValidationReport {
	sum := sha256.Sum256([]byte(raw))
	return &resultspublish.ValidationReport{Bytes: []byte(raw), Digest: "sha256:" + hex.EncodeToString(sum[:]), ByteLength: int64(len(raw))}
}

func reportPath() string {
	return "groups/nvkr/" + validationDashboard + "/" + validationTab + "/" + validationBuild + "/artifacts/junit.xml"
}

// A build with a report writes started.json, then the rewritten report, then
// finished.json, so the build is complete only once its last object exists.
func TestPublishValidationWritesTheReportBetweenTheHeaders(t *testing.T) {
	for _, tc := range []struct {
		name    string
		verdict resultspublish.Verdict
		report  string
	}{
		{"a passed build with a passing report", resultspublish.VerdictPassed, junitOf(passingJUnitCase)},
		{"a failed build with a failing report", resultspublish.VerdictFailed, junitOf(passingJUnitCase, failingJUnitCase)},
		{"an execution error with a failing report", resultspublish.VerdictExecutionError, junitOf(failingJUnitCase)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			build := validationOf()
			build.Dashboard, build.Verdict, build.Report = validationDashboard, tc.verdict, reportOf(tc.report)
			store := newMemStore()
			if err := resultspublish.PublishValidation(t.Context(), store, build); err != nil {
				t.Fatal(err)
			}
			started, finished := validationPaths(validationDashboard, validationTab, validationBuild)
			if got, want := store.createdPaths(), []string{started, reportPath(), finished}; !slices.Equal(got, want) {
				t.Fatalf("created %q, want %q", got, want)
			}
			uploaded := string(store.objects[reportPath()])
			for _, name := range []string{"TestPasses", "TestFails"} {
				if strings.Contains(tc.report, name) && !strings.Contains(uploaded, name) {
					t.Fatalf("the uploaded report lost %s: %q", name, uploaded)
				}
			}
			if strings.Contains(tc.report, "TestFails") && !strings.Contains(uploaded, `<failure message="boom"></failure><system-err>boom`+"\n"+`first line`) {
				t.Fatalf("the failure was not rewritten: %q", uploaded)
			}
		})
	}
}

// A report is checked before any write: its size, its length and digest against
// the result, its form, and a passed verdict against its tests.
func TestPublishValidationRefusesAReportBeforeAnyWrite(t *testing.T) {
	passing := junitOf(passingJUnitCase)
	for _, tc := range []struct {
		name   string
		mutate func(*resultspublish.ValidationBuild)
	}{
		{"a report over the read-back bound", func(b *resultspublish.ValidationBuild) {
			b.Report = reportOf(passing + strings.Repeat(" ", resultspublish.MaxReadBytes))
		}},
		{"a length the result did not record", func(b *resultspublish.ValidationBuild) { b.Report.ByteLength++ }},
		{"a digest the result did not record", func(b *resultspublish.ValidationBuild) {
			b.Report.Digest = "sha256:" + strings.Repeat("0", 64)
		}},
		{"a digest in another spelling", func(b *resultspublish.ValidationBuild) {
			b.Report.Digest = strings.ToUpper(b.Report.Digest)
		}},
		{"bytes changed after the result recorded them", func(b *resultspublish.ValidationBuild) {
			b.Report.Bytes = []byte(strings.Replace(passing, "TestPasses", "TestPassed", 1))
		}},
		{"a report that is not XML", func(b *resultspublish.ValidationBuild) { b.Report = reportOf("not xml") }},
		{"a report that is not JUnit", func(b *resultspublish.ValidationBuild) { b.Report = reportOf("<report/>") }},
		{"a passed verdict over a failing case", func(b *resultspublish.ValidationBuild) {
			b.Report = reportOf(junitOf(passingJUnitCase, failingJUnitCase))
		}},
		{"a passed verdict over a report with no test", func(b *resultspublish.ValidationBuild) { b.Report = reportOf(junitOf()) }},
		{"a passed verdict over a suite that counts failures", func(b *resultspublish.ValidationBuild) {
			b.Report = reportOf(strings.Replace(passing, `<testsuite name="s">`, `<testsuite name="s" failures="1">`, 1))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			build := validationOf()
			build.Report = reportOf(passing)
			tc.mutate(&build)
			requireCode(t, resultspublish.CheckValidationBuild(t.Context(), build), e.CodeVerifyFailed)
			store := newMemStore()
			requireCode(t, resultspublish.PublishValidation(t.Context(), store, build), e.CodeVerifyFailed)
			if len(store.calls) != 0 {
				t.Fatalf("wrote %q before refusing", store.calls)
			}
		})
	}
}

// Refusals that hold whatever the verdict, so a failed build cannot carry a
// report the board could not read or one past the bound.
func TestPublishValidationRefusesAReportWhateverTheVerdict(t *testing.T) {
	// A failing report over the bound whose rewrite fits: the padding inside its
	// system-err is trimmed when the failure text moves there.
	padded := junitOf(`<testcase name="T"><failure message="boom">first` + "\n" + `second</failure><system-err>` +
		strings.Repeat(" ", resultspublish.MaxReadBytes) + `x</system-err></testcase>`)
	for _, tc := range []struct{ name, report, message string }{
		{"a report that is not XML", "not xml", "not well-formed JUnit XML"},
		{"a report that is not JUnit", "<report/>", "not well-formed JUnit XML"},
		{"a report over the bound whose rewrite would fit", padded, "report is larger than"},
	} {
		for _, verdict := range []resultspublish.Verdict{resultspublish.VerdictFailed, resultspublish.VerdictExecutionError} {
			t.Run(tc.name+" "+string(verdict), func(t *testing.T) {
				build := validationOf()
				build.Verdict, build.Report = verdict, reportOf(tc.report)
				store := newMemStore()
				err := resultspublish.PublishValidation(t.Context(), store, build)
				requireCode(t, err, e.CodeVerifyFailed)
				if !strings.Contains(err.Error(), tc.message) || len(store.calls) != 0 {
					t.Fatalf("%v, calls %q", err, store.calls)
				}
			})
		}
	}
}

// A report that fits the bound can grow past it when its failure text moves to
// system-err, and that rewrite is refused before any write.
func TestPublishValidationRefusesARewriteOverTheBound(t *testing.T) {
	message := strings.Repeat("m", 1000)
	one := `<testcase name="T"><failure message="` + message + `"></failure></testcase>`
	// junitOf joins the cases with a newline, so each adds its length and one byte.
	count := (resultspublish.MaxReadBytes - len(junitOf())) / (len(one) + 1)
	cases := make([]string, count)
	for i := range cases {
		cases[i] = one
	}
	build := validationOf()
	build.Verdict, build.Report = resultspublish.VerdictFailed, reportOf(junitOf(cases...))
	if len(build.Report.Bytes) > resultspublish.MaxReadBytes {
		t.Fatal("the fixture is over the bound before its rewrite")
	}
	store := newMemStore()
	err := resultspublish.PublishValidation(t.Context(), store, build)
	requireCode(t, err, e.CodeVerifyFailed)
	if !strings.Contains(err.Error(), "rewritten validation report is larger") || len(store.calls) != 0 {
		t.Fatalf("%v, calls %q", err, store.calls)
	}
}

// A retry after a publish that stopped before finished.json completes the build,
// reading the report back instead of writing it again.
func TestPublishValidationResumesAfterTheReport(t *testing.T) {
	build := validationOf()
	build.Dashboard, build.Verdict, build.Report = validationDashboard, resultspublish.VerdictFailed, reportOf(junitOf(failingJUnitCase))
	_, finished := validationPaths(validationDashboard, validationTab, validationBuild)
	store := newMemStore()
	store.failCreateAt = 3
	requireCode(t, resultspublish.PublishValidation(t.Context(), store, build), e.CodeUnavailable)
	uploaded, ok := store.objects[reportPath()]
	if _, done := store.objects[finished]; done || !ok || len(store.objects) != 2 {
		t.Fatalf("after the failed write the store holds %d objects, want started.json and the report", len(store.objects))
	}
	store.failCreateAt, store.calls = 0, nil
	if err := resultspublish.PublishValidation(t.Context(), store, build); err != nil {
		t.Fatal(err)
	}
	if _, done := store.objects[finished]; !done || len(store.objects) != 3 || string(store.objects[reportPath()]) != string(uploaded) ||
		!slices.Contains(store.calls, "read "+reportPath()) {
		t.Fatalf("the retry did not complete the build from the same report: %q", store.calls)
	}
}

// The headers do not record a report, so a retry that omits it completes the
// build with the report an earlier call wrote, as the Report field documents.
func TestPublishValidationRetryWithoutTheReportKeepsTheStoredOne(t *testing.T) {
	build := validationOf()
	build.Dashboard, build.Verdict, build.Report = validationDashboard, resultspublish.VerdictFailed, reportOf(junitOf(failingJUnitCase))
	_, finished := validationPaths(validationDashboard, validationTab, validationBuild)
	store := newMemStore()
	store.failCreateAt = 3
	requireCode(t, resultspublish.PublishValidation(t.Context(), store, build), e.CodeUnavailable)
	stored, ok := store.objects[reportPath()]
	if _, done := store.objects[finished]; done || !ok {
		t.Fatal("the first call did not stop after the report and before finished.json")
	}
	store.failCreateAt = 0
	build.Report = nil
	if err := resultspublish.PublishValidation(t.Context(), store, build); err != nil {
		t.Fatal(err)
	}
	if got, ok := store.objects[reportPath()]; !ok || string(got) != string(stored) {
		t.Fatal("the stored report changed or is gone")
	}
	if _, ok := store.objects[finished]; !ok || len(store.objects) != 3 {
		t.Fatalf("the retry left %d objects", len(store.objects))
	}
}
