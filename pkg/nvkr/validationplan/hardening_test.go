// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package validationplan

import (
	"context"
	"encoding/json"
	"math"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

// shifting marshals to a different body each time it is asked.
type shifting struct{ calls *int }

func (s shifting) MarshalJSON() ([]byte, error) {
	*s.calls++
	return []byte(`{"n":` + string(rune('0'+*s.calls)) + `}`), nil
}

func TestAPlannerPlansDigestDescribesItsStoredBody(t *testing.T) {
	calls := 0
	pp, err := NewPlannerPlan("p", shifting{&calls})
	if err != nil {
		t.Fatal(err)
	}
	want, err := canonical.Digest(canonical.KindPlannerPlan, pp.Plan)
	if err != nil {
		t.Fatal(err)
	}
	if pp.Digest != want {
		t.Fatalf("digest %s does not describe the stored body %s", pp.Digest, pp.Plan)
	}
}

func planOf(t Target, kept ...PlannerPlan) Plan {
	return Plan{
		SchemaVersion: SchemaVersion, QualificationAuthority: AuthorityNone,
		Release:      ReleaseRef{Reference: reference},
		Targets:      []Target{t},
		PlannerPlans: kept,
	}
}

func TestPlanValidateHoldsComponentsToTheirContract(t *testing.T) {
	pinned := "registry.example.test/nvkr/tool@" + digest("a")
	tests := []struct {
		name string
		c    Component
		ok   bool
	}{
		{"a digest-pinned release reference", Component{Reference: pinned, Origin: OriginRelease}, true},
		{"a release component served at a url with its raw digest", Component{Reference: pinned, URL: "https://cdn.example.test/a", PayloadDigest: digest("b"), Origin: OriginRelease}, true},
		{"a resolved url alone", Component{URL: "https://cdn.example.test/boot.efi", Origin: OriginResolved}, true},
		{"a version alone", Component{Version: "v1", Origin: OriginDeclared}, true},
		{"a reference that names no registry", Component{Reference: "local/attempt/out@" + digest("a"), Origin: OriginRelease}, false},
		{"a reference with no repository", Component{Reference: "@" + digest("a"), Origin: OriginRelease}, false},
		{"a tag-only release reference", Component{Reference: "registry.example.test/nvkr/tool:latest", Origin: OriginRelease}, false},
		{"a release reference with a malformed digest", Component{Reference: "registry.example.test/nvkr/tool@sha256:aa", Origin: OriginRelease}, false},
		{"a release component served at a url with no raw digest", Component{Reference: pinned, URL: "https://cdn.example.test/a", Origin: OriginRelease}, false},
		{"a malformed raw digest", Component{Reference: pinned, PayloadDigest: "sha256:zz", Origin: OriginRelease}, false},
		{"a url with a query", Component{URL: "https://cdn.example.test/a?token=x", Origin: OriginResolved}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			target := runnable("p", "e2e/a")
			target.Inputs.Components = map[string]Component{"c": tc.c}
			err := planOf(target).Validate()
			if tc.ok && err != nil {
				t.Fatalf("a valid component was refused: %v", err)
			}
			if !tc.ok && (err == nil || codeOf(t, err) != e.CodeUsage) {
				t.Fatalf("err = %v, want a usage error", err)
			}
		})
	}
}

func TestPlanValidateHoldsTargetsAndSidecarsToTheirContract(t *testing.T) {
	pp, err := NewPlannerPlan("p", map[string]string{"k": "v"})
	if err != nil {
		t.Fatal(err)
	}
	t.Run("a plannerPlanDigest that is not a digest needs no sidecar to be refused", func(t *testing.T) {
		target := runnable("p", "e2e/a")
		target.Source.PlannerPlanDigest = "not-a-digest"
		if err := planOf(target).Validate(); err == nil || codeOf(t, err) != e.CodeUsage {
			t.Fatalf("err = %v, want a usage error", err)
		}
	})
	t.Run("a test origin on a branch name", func(t *testing.T) {
		target := runnable("p", "e2e/a")
		target.Inputs.TestOrigin = &TestOrigin{Repo: "https://example.test/src", Commit: "main", TreeHash: strings.Repeat("d", 40)}
		if err := planOf(target).Validate(); err == nil || codeOf(t, err) != e.CodeUsage {
			t.Fatalf("err = %v, want a usage error", err)
		}
	})
	t.Run("a test origin at a full commit", func(t *testing.T) {
		target := runnable("p", "e2e/a")
		target.Inputs.TestOrigin = &TestOrigin{Repo: "https://example.test/src", Commit: strings.Repeat("c", 40), TreeHash: strings.Repeat("d", 40)}
		if err := planOf(target).Validate(); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("a test origin with no tree hash or a short one", func(t *testing.T) {
		for _, tree := range []string{"", "abc", strings.Repeat("D", 40)} {
			target := runnable("p", "e2e/a")
			target.Inputs.TestOrigin = &TestOrigin{Repo: "https://example.test/src", Commit: strings.Repeat("c", 40), TreeHash: tree}
			if err := planOf(target).Validate(); err == nil || codeOf(t, err) != e.CodeUsage {
				t.Fatalf("tree hash %q: err = %v, want a usage error", tree, err)
			}
		}
	})
	t.Run("a planner plan whose bytes are not canonical", func(t *testing.T) {
		loose := PlannerPlan{Planner: "p", Plan: json.RawMessage(`{ "k": "v" }`)}
		loose.Digest = pp.Digest
		if err := planOf(runnable("p", "e2e/a"), loose).Validate(); err == nil || codeOf(t, err) != e.CodeVerifyFailed {
			t.Fatalf("err = %v, want a verify failure, since the file is written as stored", err)
		}
	})
	t.Run("a plan with no targets encodes a list", func(t *testing.T) {
		p := Plan{SchemaVersion: SchemaVersion, QualificationAuthority: AuthorityNone, Release: ReleaseRef{Reference: reference}}
		raw, err := p.Encode()
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(raw), `"targets":[]`) {
			t.Fatalf("encoding = %s, want an empty list", raw)
		}
	})
}

func TestBuildRefusesATargetLinkedToAPlanNoPlannerReturned(t *testing.T) {
	linked := e2eTarget("fake", "e2e/a")
	linked.Source.PlannerPlanDigest = digest("0")
	for name, plans := range map[string][]PlannerPlan{
		"no sidecar at all":    nil,
		"an unrelated sidecar": {mustPlannerPlan(t, "fake", map[string]string{"k": "v"})},
	} {
		t.Run(name, func(t *testing.T) {
			dir := writePlanners(t, oneE2E)
			_, err := buildFrom(context.Background(), req(dir), map[string]Planner{"fake": &fakePlanner{targets: []Target{linked}, plans: plans}})
			if err == nil || codeOf(t, err) != e.CodeVerifyFailed {
				t.Fatalf("err = %v, want a verify failure, whatever sidecars came back", err)
			}
		})
	}
}

func mustPlannerPlan(t *testing.T, planner string, value any) PlannerPlan {
	t.Helper()
	pp, err := NewPlannerPlan(planner, value)
	if err != nil {
		t.Fatal(err)
	}
	return pp
}

func TestPlanValidateAcceptsAWholeSuiteOnlyWhenItHasAName(t *testing.T) {
	target := runnable("p", "e2e/a")
	target.Inputs.Suite = "  "
	if err := planOf(target).Validate(); err == nil || codeOf(t, err) != e.CodeUsage {
		t.Fatalf("err = %v, want a usage error for a blank suite", err)
	}
}

func TestReadFileBoundaries(t *testing.T) {
	dir := writePlanners(t, "x")
	t.Run("a limit that cannot hold the extra byte", func(t *testing.T) {
		if _, err := ReadFile(dir, ConfigFile, math.MaxInt64); err == nil || codeOf(t, err) != e.CodeUsage {
			t.Fatalf("err = %v, want a usage error", err)
		}
	})
	t.Run("a directory that does not exist is coded", func(t *testing.T) {
		if _, err := ReadFile(filepath.Join(dir, "absent"), ConfigFile, 10); err == nil || codeOf(t, err) != e.CodeUsage {
			t.Fatalf("err = %v, want a usage error", err)
		}
	})
}

func TestAWideMappingIsRefusedBeforeTheTypedDecode(t *testing.T) {
	var b strings.Builder
	b.WriteString("apiVersion: nvkr.dev/validation-planners/v1\nkind: ValidationPlanners\nplanners:\n  - {name: a, executor: nvke-e2e-gotest, config: a.json}\n")
	for i := 0; i < 200; i++ {
		b.WriteString("k")
		b.WriteString(strings.Repeat("x", i%7))
		b.WriteString(string(rune('a'+i%26)) + string(rune('a'+i/26)) + ": 1\n")
	}
	_, err := LoadConfig(writePlanners(t, b.String()))
	if err == nil || codeOf(t, err) != e.CodeUsage || !strings.Contains(err.Error(), "more than") {
		t.Fatalf("err = %v, want a refusal of the mapping's width", err)
	}
}

func TestComponentVersionsOmitAComponentWhoseSourcesDisagree(t *testing.T) {
	sources := []BuiltSource{
		{Repo: "a", Tag: "v1", Components: []string{"shared", "one"}},
		{Repo: "b", Tag: "v2", Components: []string{"shared"}},
	}
	got := componentVersions([]string{"shared", "one"}, sources)
	if _, has := got["shared"]; has || got["one"] != "v1" {
		t.Fatalf("versions = %v, want the disputed component absent and the other kept", got)
	}
}

func TestAnUntaggedContributingSourceLeavesAComponentWithNoVersion(t *testing.T) {
	tagged := BuiltSource{Repo: "a", Tag: "v1", Components: []string{"shared"}}
	untagged := BuiltSource{Repo: "b", Components: []string{"shared"}}
	for name, sources := range map[string][]BuiltSource{
		"tagged first":   {tagged, untagged},
		"untagged first": {untagged, tagged},
	} {
		t.Run(name, func(t *testing.T) {
			if got := componentVersions([]string{"shared"}, sources); got != nil {
				t.Fatalf("versions = %v, want none, since one contributing source has no tag", got)
			}
		})
	}
	if got := componentVersions([]string{"shared"}, []BuiltSource{tagged, {Repo: "c", Tag: "v1", Components: []string{"shared"}}}); got["shared"] != "v1" {
		t.Fatalf("versions = %v, want the tag every contributing source carries", got)
	}
}

func TestPlanAndBuildRefuseAReleaseReferenceThatIsNotDigestPinned(t *testing.T) {
	for name, ref := range map[string]string{
		"a tag":                       "registry.example.test/nvkr/releases:latest",
		"a repository only":           "registry.example.test/nvkr/releases",
		"a digest with no repository": "@" + digest("a"),
		"a malformed digest":          "registry.example.test/nvkr/releases@sha256:aa",
	} {
		t.Run(name, func(t *testing.T) {
			plan := planOf(runnable("p", "e2e/a"))
			plan.Release.Reference = ref
			if err := plan.Validate(); err == nil || codeOf(t, err) != e.CodeUnverifiedRef {
				t.Fatalf("Validate err = %v, want an unverified-reference error", err)
			}
			if _, err := plan.Encode(); err == nil {
				t.Fatal("a plan that names a mutable release was encoded")
			}
			dir := writePlanners(t, oneE2E)
			if _, err := buildFrom(context.Background(), testRequest{Release: Release{Reference: ref}, PlannersDir: dir}, map[string]Planner{"fake": &fakePlanner{}}); err == nil || codeOf(t, err) != e.CodeUnverifiedRef {
				t.Fatalf("Build err = %v, want an unverified-reference error", err)
			}
		})
	}
}

func TestATestOriginNamingAComponentIsHeldToThatComponent(t *testing.T) {
	origin := func(component string) *TestOrigin {
		return &TestOrigin{Repo: "https://example.test/src", Commit: strings.Repeat("c", 40), TreeHash: strings.Repeat("d", 40), Component: component}
	}
	pinned := "registry.example.test/nvkr/controller@" + digest("a")
	tests := []struct {
		name       string
		component  string
		components map[string]Component
		want       e.Code
	}{
		{"no component named", "", map[string]Component{"controller": {Reference: pinned, Origin: OriginRelease}}, ""},
		{"a component the target lists", "controller", map[string]Component{"controller": {Reference: pinned, Origin: OriginRelease}}, ""},
		{"a component the target does not list", "nonesuch", map[string]Component{"controller": {Reference: pinned, Origin: OriginRelease}}, e.CodeUsage},
		{"a component whose value was supplied for the run", "controller", map[string]Component{"controller": {Version: "v9", Origin: OriginOverride}}, e.CodeUsage},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			target := runnable("p", "e2e/a")
			target.Inputs.Components = tc.components
			target.Inputs.TestOrigin = origin(tc.component)
			err := planOf(target).Validate()
			if tc.want == "" {
				if err != nil {
					t.Fatalf("a valid origin was refused: %v", err)
				}
				return
			}
			if err == nil || codeOf(t, err) != tc.want {
				t.Fatalf("err = %v, want code %s", err, tc.want)
			}
			// Build holds a planner's targets to the same contract.
			target.Source.Planner = "fake"
			dir := writePlanners(t, oneE2E)
			if _, err := buildFrom(context.Background(), req(dir), map[string]Planner{"fake": &fakePlanner{targets: []Target{target}}}); err == nil || codeOf(t, err) != tc.want {
				t.Fatalf("Build err = %v, want code %s", err, tc.want)
			}
		})
	}
}

func TestPlanValidateRefusesTargetsThatAreNotSortedByID(t *testing.T) {
	sorted := planOf(runnable("p", "e2e/a"))
	sorted.Targets = append(sorted.Targets, runnable("p", "e2e/b"))
	if err := sorted.Validate(); err != nil {
		t.Fatalf("targets in id order were refused: %v", err)
	}
	unsorted := planOf(runnable("p", "e2e/b"))
	unsorted.Targets = append(unsorted.Targets, runnable("p", "e2e/a"))
	if err := unsorted.Validate(); err == nil || codeOf(t, err) != e.CodeUsage {
		t.Fatalf("err = %v, want a usage error for targets out of id order", err)
	}
	if _, err := unsorted.Encode(); err == nil {
		t.Fatal("a plan with targets out of id order was encoded")
	}
}

// Platform children of one image index can be built at different commits under
// one tag. The output and the component then have no single version, so a suite
// is not given the shared tag for sources that differ.
func TestOneTagAtDifferentCommitsIsNoSingleVersion(t *testing.T) {
	source := func(commit string) BuiltSource {
		return BuiltSource{Repo: "r", Tag: "v1", Commit: commit, Components: []string{"svc"}}
	}
	same := []BuiltSource{source("1"), source("1")}
	split := []BuiltSource{source("1"), source("2")}
	if got := outputVersion([]string{"svc"}, same); got != "v1" {
		t.Errorf("one commit: outputVersion = %q, want v1", got)
	}
	if got := componentVersions([]string{"svc"}, same); got["svc"] != "v1" {
		t.Errorf("one commit: componentVersions = %v, want svc at v1", got)
	}
	if got := outputVersion([]string{"svc"}, split); got != "" {
		t.Errorf("two commits: outputVersion = %q, want none", got)
	}
	if got := componentVersions([]string{"svc"}, split); got != nil {
		t.Errorf("two commits: componentVersions = %v, want none", got)
	}
}
