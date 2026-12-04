// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package validationplan

import (
	"context"
	"errors"
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/lifecycle"
)

func TestAnAdmissionHoldsTheValuesItAdmitted(t *testing.T) {
	planner := &fakePlanner{targets: []Target{runnable("fake", "e2e/a")}}
	planners := map[string]Planner{"fake": planner}
	vars := map[string]map[string]string{"fake": {"x": "admitted"}}
	admission, err := Admit(writePlanners(t, oneE2E), vars, planners)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = admission.Close() }()
	// A caller that changes its map after admission changes nothing that runs.
	vars["fake"]["x"] = "changed"
	vars["fake"]["extra"] = "added"
	if _, err := Build(context.Background(), Request{Release: Release{Reference: reference}, Admission: admission}); err != nil {
		t.Fatal(err)
	}
	if got := planner.got.Vars; len(got) != 1 || got["x"] != "admitted" {
		t.Fatalf("the planner got %v, want only the admitted value", got)
	}
}

func TestBuildRefusesAnAdmissionThatIsNotLive(t *testing.T) {
	planners := map[string]Planner{"fake": &fakePlanner{targets: []Target{runnable("fake", "e2e/a")}}}
	closed, err := Admit(writePlanners(t, oneE2E), nil, planners)
	if err != nil {
		t.Fatal(err)
	}
	if err := closed.Close(); err != nil {
		t.Fatal(err)
	}
	if err := closed.Close(); err != nil {
		t.Fatalf("a second Close failed: %v", err)
	}
	for name, admission := range map[string]*Admission{"none": nil, "a zero value": {}, "a closed one": closed} {
		t.Run(name, func(t *testing.T) {
			plan, err := Build(context.Background(), Request{Release: Release{Reference: reference}, Admission: admission})
			if err == nil || codeOf(t, err) != e.CodeUsage {
				t.Fatalf("plan = %+v, err = %v, want a usage error", plan, err)
			}
		})
	}
}

// failingAdmitter is a planner whose own check fails with the given error.
type failingAdmitter struct {
	fakePlanner
	failure error
}

func (f *failingAdmitter) Admit(string, string, map[string]string) error { return f.failure }

func TestAnAdmitterFailureIsCodedAndNamesThePlanner(t *testing.T) {
	tests := []struct {
		name    string
		failure error
		want    e.Code
	}{
		{"an error with no code", errors.New("bad file"), e.CodeUsage},
		{"an error that has one", e.New(e.CodeVerifyFailed, "bad file"), e.CodeVerifyFailed},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			planners := map[string]Planner{"fake": &failingAdmitter{failure: tc.failure}}
			_, err := Admit(writePlanners(t, oneE2E), nil, planners)
			if err == nil || codeOf(t, err) != tc.want {
				t.Fatalf("err = %v, want code %s", err, tc.want)
			}
			if !strings.Contains(err.Error(), `planner "fake"`) || !strings.Contains(err.Error(), "bad file") {
				t.Fatalf("err = %v, want the planner's name and the cause", err)
			}
		})
	}
}

func TestATargetWithABlankTestEnvIsRefused(t *testing.T) {
	for _, blank := range []string{"", " ", "\t\n"} {
		target := runnable("p", "e2e/a")
		target.Inputs.TestEnv = blank
		if err := checkInputs(target); err == nil || codeOf(t, err) != e.CodeUsage {
			t.Errorf("testEnv %q: err = %v, want a usage error", blank, err)
		}
	}
}

func TestAPlannerNameMustBeOneSafeFileName(t *testing.T) {
	for _, name := range []string{"..", "../x", "a/b", `a\b`, ".hidden", "a b", "", strings.Repeat("a", 65)} {
		t.Run("a plan file for "+name, func(t *testing.T) {
			pp := PlannerPlan{Planner: name, Digest: digest("a"), Plan: []byte(`{"k":"v"}`)}
			err := planOf(runnable("p", "e2e/a"), pp).Validate()
			if err == nil || codeOf(t, err) != e.CodeUsage {
				t.Fatalf("err = %v, want a usage error", err)
			}
		})
		t.Run("a configuration entry for "+name, func(t *testing.T) {
			body := strings.Replace(oneE2E, "name: fake", "name: "+`"`+strings.ReplaceAll(name, `\`, `\\`)+`"`, 1)
			if _, err := LoadConfig(writePlanners(t, body)); err == nil || codeOf(t, err) != e.CodeUsage {
				t.Fatalf("err = %v, want a usage error", err)
			}
		})
	}
	t.Run("two planners whose plan files differ only by case", func(t *testing.T) {
		upper, err := NewPlannerPlan("P", map[string]string{"k": "v"})
		if err != nil {
			t.Fatal(err)
		}
		lower, err := NewPlannerPlan("p", map[string]string{"k": "w"})
		if err != nil {
			t.Fatal(err)
		}
		plan := planOf(runnable("p", "e2e/a"), upper, lower)
		if err := plan.Validate(); err == nil || codeOf(t, err) != e.CodeUsage || !strings.Contains(err.Error(), "case") {
			t.Fatalf("err = %v, want a usage error about case", err)
		}
	})
}

func TestReleaseFromBuildMatchesTheWholeReference(t *testing.T) {
	build := described(reference, output("a", "a"))
	if _, err := ReleaseFromBuild(build, reference); err != nil {
		t.Fatal(err)
	}
	repository, tail, _ := strings.Cut(reference, "@")
	tests := map[string]string{
		"the same digest in another repository": "registry.example.test/other/releases@" + tail,
		"another digest in the same repository": repository + "@" + digest("9"),
		"nothing":                               "",
	}
	for name, requested := range tests {
		t.Run(name, func(t *testing.T) {
			if got, err := ReleaseFromBuild(build, requested); err == nil || codeOf(t, err) != e.CodeVerifyFailed {
				t.Fatalf("release = %+v, err = %v, want a verify failure", got, err)
			}
		})
	}
}

func TestGenerateStillPlansWhenTheReaderReturnsTheRequestedReference(t *testing.T) {
	read := func(_ context.Context, ref, _ string, _ lifecycle.QualificationRuntimeOptions) (lifecycle.ReleaseBuild, error) {
		return described(ref, output("a", "a")), nil
	}
	planner := &fakePlanner{targets: []Target{runnable("fake", "e2e/a")}}
	if _, err := generate(context.Background(), generateReq(writePlanners(t, oneE2E)), map[string]Planner{"fake": planner}, lifecycle.QualificationRuntimeOptions{}, read); err != nil {
		t.Fatal(err)
	}
}

// An Admission can be copied, because it is a plain value. Closing one spends
// every copy of it, so a copy cannot build from a directory that was removed.
func TestClosingAnAdmissionSpendsItsCopies(t *testing.T) {
	planners := map[string]Planner{"fake": &fakePlanner{targets: []Target{runnable("fake", "e2e/a")}}}
	admission, err := Admit(writePlanners(t, oneE2E), nil, planners)
	if err != nil {
		t.Fatal(err)
	}
	copied := *admission
	if err := admission.Close(); err != nil {
		t.Fatal(err)
	}
	plan, err := Build(context.Background(), Request{Release: Release{Reference: reference}, Admission: &copied})
	if err == nil || codeOf(t, err) != e.CodeUsage {
		t.Fatalf("plan = %+v, err = %v, want a usage error for a copy of a closed admission", plan, err)
	}
	if err := copied.Close(); err != nil {
		t.Fatalf("closing the copy of a spent admission failed: %v", err)
	}
}

// Build runs the planner that Admit checked, whatever happens to the registry
// the caller passed to Admit afterwards.
func TestBuildRunsThePlannerThatWasAdmitted(t *testing.T) {
	admitted := &fakePlanner{targets: []Target{runnable("fake", "e2e/a")}}
	substitute := &fakePlanner{targets: []Target{runnable("fake", "e2e/other")}}
	planners := map[string]Planner{"fake": admitted}
	admission, err := Admit(writePlanners(t, oneE2E), nil, planners)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = admission.Close() }()
	planners["fake"] = substitute
	plan, err := Build(context.Background(), Request{Release: Release{Reference: reference}, Admission: admission})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Targets) != 1 || plan.Targets[0].ID != "e2e/a" || substitute.got.Root != "" {
		t.Fatalf("targets = %+v, substitute ran = %v, want only the admitted planner", plan.Targets, substitute.got.Root != "")
	}
}

// Only a release component is required to name its output by digest. Another
// origin carries a reference that nothing here vouches for, and every origin
// refuses a scheme, because a URL belongs in its own field.
func TestAReferenceIsHeldToADigestOnlyForAReleaseComponent(t *testing.T) {
	pinned := "registry.example.test/nvkr/a@" + digest("a")
	tagged := "registry.example.test/nvkr/a:v1.2.3"
	tests := []struct {
		name   string
		origin string
		ref    string
		ok     bool
	}{
		{"a release component by digest", OriginRelease, pinned, true},
		{"a release component by tag", OriginRelease, tagged, false},
		{"a declared component by tag", OriginDeclared, tagged, true},
		{"a resolved component by tag", OriginResolved, tagged, true},
		{"a release component with a scheme", OriginRelease, "oci://" + pinned, false},
		{"a declared component with a scheme", OriginDeclared, "https://registry.example.test/a", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			target := runnable("p", "e2e/a")
			target.Inputs.Components = map[string]Component{"c": {Reference: tc.ref, Origin: tc.origin}}
			err := planOf(target).Validate()
			if tc.ok && err != nil {
				t.Fatalf("err = %v, want it accepted", err)
			}
			if !tc.ok && (err == nil || codeOf(t, err) != e.CodeUsage) {
				t.Fatalf("err = %v, want a usage error", err)
			}
		})
	}
}
