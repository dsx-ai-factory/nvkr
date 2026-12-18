// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package validation

import (
	"bytes"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/provenance"
)

// Source-built inputs are grouped by repository, whatever its spelling, and
// every input of a repository built at more than one commit is listed, by
// repository and then role. Acquired inputs are not compared.
func TestSourceMismatches(t *testing.T) {
	const nvke, nico = "https://github.com/dsx-ai-factory/nvke", "https://github.com/dsx-ai-factory/cluster-api-provider-nico"
	one, two := strings.Repeat("1", 40), strings.Repeat("3", 40)
	built := func(component, repository, commit string) selectedInput {
		return selectedInput{producer: provenance.Producer{Component: component,
			Source: &provenance.Revision{Repository: repository, Commit: commit, Tree: strings.Repeat("2", 40)}}}
	}
	acquired := selectedInput{producer: provenance.Producer{Component: "postgresql", AcquisitionDigest: fixtureSubject}}
	for _, tc := range []struct {
		name   string
		chosen map[string]selectedInput
		want   []SourceMismatch
	}{
		{"aligned", map[string]selectedInput{
			"executable": built("nvkectl", nvke, one), "controller": built("nvke-controller", nvke+".git", one),
			"capnico": built("capnico", nico, two), "database": acquired}, nil},
		// Different repositories may be at different commits.
		{"one input per repository", map[string]selectedInput{
			"executable": built("nvkectl", nvke, one), "capnico": built("capnico", nico, two)}, nil},
		{"test origin's repository", map[string]selectedInput{
			"executable": built("nvkectl", nvke, one), "controller": built("nvke-controller", nvke+".git", two),
			"provider": built("provisioned", nvke+"/", one), "database": acquired},
			[]SourceMismatch{
				{Repository: nvke + ".git", Role: "controller", Component: "nvke-controller", Commit: two},
				{Repository: nvke, Role: "executable", Component: "nvkectl", Commit: one},
				{Repository: nvke + "/", Role: "provider", Component: "provisioned", Commit: one}}},
		// A repository other than the test origin's is held to one commit too.
		{"another repository", map[string]selectedInput{
			"executable": built("nvkectl", nvke, one), "capnico": built("capnico", nico, one), "capnico-chart": built("capnico-chart", nico, two)},
			[]SourceMismatch{
				{Repository: nico, Role: "capnico", Component: "capnico", Commit: one},
				{Repository: nico, Role: "capnico-chart", Component: "capnico-chart", Commit: two}}},
		{"similarly named fork", map[string]selectedInput{
			"executable": built("nvkectl", nvke, one), "fork": built("fork", "https://github.com/example/nvke", two)}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := sourceMismatches(tc.chosen); !slices.Equal(got, tc.want) {
				t.Fatalf("mismatches %+v\nwant       %+v", got, tc.want)
			}
		})
	}
}

// An image built from the executable's repository at another commit is bound
// anyway, and the bound suite lists both inputs of that repository.
func TestBindListsSourceMismatches(t *testing.T) {
	other := strings.Repeat("3", 40)
	for _, tc := range []struct {
		name   string
		commit string
		want   []SourceMismatch
	}{
		{"aligned", strings.Repeat("1", 40), nil},
		{"misaligned", other, []SourceMismatch{
			{Repository: "https://github.com/dsx-ai-factory/nvke.git", Role: "controller", Component: "nvke-controller", Commit: other},
			{Repository: "https://github.com/dsx-ai-factory/nvke", Role: "executable", Component: "nvkectl", Commit: strings.Repeat("1", 40)}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run, opened := imageRun(), []string{}
			for i := range run.provenance.Outputs[1].Children {
				run.provenance.Outputs[1].Children[i].Producers[0].Source = &provenance.Revision{
					Repository: "https://github.com/dsx-ai-factory/nvke.git", Commit: tc.commit, Tree: strings.Repeat("2", 40)}
			}
			bound, err := imagePrepared(t, controllerStamp).bind(t.Context(), ".nvkr/runs/build-001", opener(run, &opened))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = bound.Close() })
			if got := bound.Suites()[0].SourceMismatches; !slices.Equal(got, tc.want) {
				t.Fatalf("mismatches %+v, want %+v", got, tc.want)
			}
		})
	}
}

// One error names every mismatch, grouped by repository, and the suite's record
// carries the same list without changing its verdict; an aligned suite writes
// and records nothing.
func TestSourceMismatchesAreReportedAndRecorded(t *testing.T) {
	const nvke, nico = "https://github.com/dsx-ai-factory/nvke", "https://github.com/dsx-ai-factory/cluster-api-provider-nico"
	one, two := strings.Repeat("1", 40), strings.Repeat("3", 40)
	suite := BoundSuite{PreparedSuite: PreparedSuite{Registration: Registration{ID: "nvke/e2e/site"}},
		SourceMismatches: []SourceMismatch{
			{Repository: nico, Role: "capnico", Component: "capnico", Commit: one},
			{Repository: nico, Role: "capnico-chart", Component: "capnico-chart", Commit: two},
			{Repository: nvke + ".git", Role: "controller", Component: "nvke-controller", Commit: two},
			{Repository: nvke, Role: "executable", Component: "nvkectl", Commit: one}}}
	var stderr bytes.Buffer
	reportSourceMismatches(&stderr, suite)
	want := `error: suite "nvke/e2e/site": inputs from one repository built at different commits: ` +
		nico + ": capnico (capnico) at " + one + ", capnico-chart (capnico-chart) at " + two + "; " +
		nvke + ": controller (nvke-controller) at " + two + ", executable (nvkectl) at " + one + "\n"
	if stderr.String() != want {
		t.Fatalf("stderr %q\nwant   %q", stderr.String(), want)
	}
	passed := SuiteExecution{ID: suite.ID, State: ExecutionCompleted, Status: StatusPassed}
	record := resultSuite(suite, passed)
	if len(record.SourceMismatches) != 4 || record.SourceMismatches[2] != (ResultSourceMismatch{Repository: nvke + ".git", Role: "controller", Component: "nvke-controller", Commit: two}) ||
		record.Results.Status == nil || *record.Results.Status != StatusPassed {
		t.Fatalf("record %+v", record)
	}

	aligned := suite
	aligned.SourceMismatches = nil
	stderr.Reset()
	reportSourceMismatches(&stderr, aligned)
	raw, err := canonical.Marshal(resultSuite(aligned, passed))
	if err != nil {
		t.Fatal(err)
	}
	if stderr.Len() != 0 || bytes.Contains(raw, []byte("sourceMismatches")) {
		t.Fatalf("aligned suite reported %q or recorded %s", stderr.String(), raw)
	}
	reportSourceMismatches(nil, suite) // no writer, no panic
}

// A decoded result's source mismatches must each name a repository, a role, a
// component and a lowercase 40-hex commit.
func TestDecodeRefusesMalformedSourceMismatches(t *testing.T) {
	const repository = "https://github.com/dsx-ai-factory/nvke"
	commit := strings.Repeat("3", 40)
	for _, tc := range []struct {
		name     string
		mismatch ResultSourceMismatch
		ok       bool
	}{
		{"valid", ResultSourceMismatch{Repository: repository, Role: "controller", Component: "nvke-controller", Commit: commit}, true},
		{"no-repository", ResultSourceMismatch{Role: "controller", Component: "nvke-controller", Commit: commit}, false},
		{"no-role", ResultSourceMismatch{Repository: repository, Component: "nvke-controller", Commit: commit}, false},
		{"no-component", ResultSourceMismatch{Repository: repository, Role: "controller", Commit: commit}, false},
		{"short-commit", ResultSourceMismatch{Repository: repository, Role: "controller", Component: "nvke-controller", Commit: commit[:12]}, false},
		{"uppercase-commit", ResultSourceMismatch{Repository: repository, Role: "controller", Component: "nvke-controller", Commit: strings.ToUpper("a" + commit[1:])}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newRunFixture(t)
			result, err := run(t.Context(), f.request("nvke/nvkectl/cli"), f.invocation())
			if err != nil {
				t.Fatal(err)
			}
			result.Suites[0].SourceMismatches = []ResultSourceMismatch{tc.mismatch}
			raw, err := canonical.Marshal(result)
			if err != nil {
				t.Fatal(err)
			}
			_, err = DecodeResult(raw)
			if tc.ok {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			catalogCode(t, err, e.CodeVerifyFailed)
		})
	}
}

// A run prints the error before any suite starts, still runs the suite, keeps
// its verdict, and records the list; the overall status follows the tests.
func TestRunReportsSourceMismatchesAndStillRuns(t *testing.T) {
	f := newRunFixture(t)
	other := strings.Repeat("3", 40)
	f.run = imageRun()
	f.run.payload = fixturePayload
	f.run.description.Outputs[0].BuildSubjects[0].Digest = payloadDigest(fixturePayload)
	f.run.provenance.Outputs[0].Producers[0].Members[0].Digest = payloadDigest(fixturePayload)
	for i := range f.run.provenance.Outputs[1].Children {
		f.run.provenance.Outputs[1].Children[i].Producers[0].Source = &provenance.Revision{
			Repository: "https://github.com/dsx-ai-factory/nvke", Commit: other, Tree: strings.Repeat("2", 40)}
	}
	request := f.request("nvke/nvkectl/contract")
	writeCatalogFile(t, filepath.Join(request.Catalog, "nvke/nvkectl/contract.yaml"), imageRegistration(t, controllerStamp))
	var stderr bytes.Buffer
	request.Stderr = &stderr
	result, err := run(t.Context(), request, f.invocation())
	if err != nil {
		t.Fatal(err)
	}
	if len(f.executed) != 1 || result.Status != ResultPassed || result.Suites[0].Results.Status == nil || *result.Suites[0].Results.Status != StatusPassed {
		t.Fatalf("suite did not run to its own verdict: executed=%v result=%+v", f.executed, result)
	}
	if got := result.Suites[0].SourceMismatches; len(got) != 2 ||
		got[0] != (ResultSourceMismatch{Repository: "https://github.com/dsx-ai-factory/nvke", Role: "controller", Component: "nvke-controller", Commit: other}) ||
		got[1].Role != "executable" {
		t.Fatalf("recorded %+v", got)
	}
	if lines := strings.Count(stderr.String(), "inputs from one repository built at different commits"); lines != 1 ||
		!strings.HasPrefix(stderr.String(), `error: suite "nvke/nvkectl/contract"`) {
		t.Fatalf("stderr %q", stderr.String())
	}
}
