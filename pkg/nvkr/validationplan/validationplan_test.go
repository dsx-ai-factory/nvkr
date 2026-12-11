// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package validationplan

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/lifecycle"
)

const reference = "registry.example.test/nvkr/releases@sha256:" +
	"1111111111111111111111111111111111111111111111111111111111111111"

func digest(c string) string { return "sha256:" + strings.Repeat(c, 64) }

func codeOf(t *testing.T, err error) e.Code {
	t.Helper()
	var coded *e.Error
	if !errors.As(err, &coded) {
		t.Fatalf("error %v carries no code", err)
	}
	return coded.Code
}

func writePlanners(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ConfigFile), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	// Admission reads each planner's own configuration file, so the files a
	// configuration names exist.
	for _, m := range regexp.MustCompile(`config:\s*(\S+)`).FindAllStringSubmatch(body, -1) {
		if !filepath.IsLocal(m[1]) {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, m[1])), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, m[1]), []byte("{}"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

const oneE2E = `apiVersion: nvkr.dev/validation-planners/v1
kind: ValidationPlanners
planners:
  - name: fake
    executor: nvke-e2e-gotest
    config: fake/planner.json
`

const twoPlanners = `apiVersion: nvkr.dev/validation-planners/v1
kind: ValidationPlanners
planners:
  - name: b-fake
    executor: nvke-e2e-gotest
    config: b/planner.json
  - name: a-fake
    executor: nvke-e2e-gotest
    config: a/planner.json
`

// fakePlanner returns what it is given and records what it received.
type fakePlanner struct {
	name    string
	targets []Target
	plans   []PlannerPlan
	err     error
	got     Input
}

func (f *fakePlanner) Plan(_ context.Context, in Input) (Result, error) {
	f.got = in
	return Result{Targets: f.targets, Plans: f.plans}, f.err
}

func e2eTarget(planner, id string) Target {
	return Target{
		ID:     id,
		Inputs: Inputs{Suite: "nvke/e2e", TestEnv: "env", Components: map[string]Component{"cli": {Reference: "registry.example.test/nvkectl@sha256:" + strings.Repeat("a", 64) + "", Origin: OriginRelease}}},
		Source: Source{Planner: planner},
	}
}

func validatorTarget(planner, id string) Target {
	return Target{
		ID:     id,
		Inputs: Inputs{Suite: "nvke/nvkectl/cli", TestEnv: "hermetic", Components: map[string]Component{"executable": {Reference: "registry.example.test/nvkectl@sha256:" + strings.Repeat("a", 64) + "", Origin: OriginRelease}}},
		Source: Source{Planner: planner},
	}
}

// fixtureRelease is a release that holds the output the fixture targets name, so
// a target built from it matches what the release vouches for.
func fixtureRelease() Release {
	return Release{Reference: reference, Outputs: []Output{{Name: "nvkectl", Reference: "registry.example.test/nvkectl@sha256:" + strings.Repeat("a", 64)}}}
}

// testRequest is a request before it is admitted. The test helper admits the
// directory, builds from the admission and closes it.
type testRequest struct {
	Release     Release
	PlannersDir string
	Vars        map[string]map[string]string
}

func req(dir string) testRequest {
	return testRequest{Release: fixtureRelease(), PlannersDir: dir}
}

func buildFrom(ctx context.Context, r testRequest, planners map[string]Planner) (*Plan, error) {
	admission, err := Admit(r.PlannersDir, r.Vars, planners)
	if err != nil {
		return nil, err
	}
	defer func() { _ = admission.Close() }()
	return Build(ctx, Request{Release: r.Release, Admission: admission})
}

func TestBuildJoinsSortsAndAssignsExecutors(t *testing.T) {
	dir := writePlanners(t, twoPlanners)
	embedded, err := NewPlannerPlan("b-fake", map[string]string{"k": "v"})
	if err != nil {
		t.Fatal(err)
	}
	b := &fakePlanner{targets: []Target{e2eTarget("b-fake", "e2e/two"), e2eTarget("b-fake", "e2e/one")}, plans: []PlannerPlan{embedded}}
	a := &fakePlanner{targets: []Target{validatorTarget("a-fake", "artifacts/cli")}}

	plan, err := buildFrom(context.Background(), req(dir), map[string]Planner{"b-fake": b, "a-fake": a})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, target := range plan.Targets {
		got = append(got, target.ID+"="+target.Executor)
	}
	want := "artifacts/cli=nvke-e2e-gotest,e2e/one=nvke-e2e-gotest,e2e/two=nvke-e2e-gotest"
	if strings.Join(got, ",") != want {
		t.Fatalf("targets = %v, want %s", got, want)
	}
	if plan.QualificationAuthority != AuthorityNone || plan.SchemaVersion != SchemaVersion || plan.Release.Reference != reference {
		t.Fatalf("header = %+v", plan)
	}
	if len(plan.PlannerPlans) != 1 || plan.PlannerPlans[0].Planner != "b-fake" {
		t.Fatalf("plans = %+v", plan.PlannerPlans)
	}
	// The planner reads its files from the admitted copy and never from the
	// directory it was admitted from.
	if b.got.Root == "" || b.got.Root == dir || b.got.Config != filepath.Join(b.got.Root, "b", "planner.json") {
		t.Errorf("planner root = %q, config = %q, want the config inside a copy of %q", b.got.Root, b.got.Config, dir)
	}
}

func TestBuildGivesEachPlannerOnlyItsOwnValues(t *testing.T) {
	dir := writePlanners(t, twoPlanners)
	a := &fakePlanner{name: "a-fake"}
	b := &fakePlanner{name: "b-fake"}
	r := req(dir)
	r.Vars = map[string]map[string]string{"a-fake": {"x": "1"}, "b-fake": {"y": "2"}}
	if _, err := buildFrom(context.Background(), r, map[string]Planner{"a-fake": a, "b-fake": b}); err != nil {
		t.Fatal(err)
	}
	if len(a.got.Vars) != 1 || a.got.Vars["x"] != "1" || len(b.got.Vars) != 1 || b.got.Vars["y"] != "2" {
		t.Fatalf("a got %v, b got %v", a.got.Vars, b.got.Vars)
	}
}

func TestBuildIsDeterministic(t *testing.T) {
	dir := writePlanners(t, twoPlanners)
	build := func() []byte {
		a := &fakePlanner{targets: []Target{validatorTarget("a-fake", "artifacts/cli")}}
		b := &fakePlanner{targets: []Target{e2eTarget("b-fake", "e2e/two"), e2eTarget("b-fake", "e2e/one")}}
		plan, err := buildFrom(context.Background(), req(dir), map[string]Planner{"b-fake": b, "a-fake": a})
		if err != nil {
			t.Fatal(err)
		}
		raw, err := plan.Encode()
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	first, second := build(), build()
	if string(first) != string(second) {
		t.Fatal("two builds of the same inputs differ")
	}
}

func TestBuildFailsClosed(t *testing.T) {
	embedded, err := NewPlannerPlan("fake", map[string]string{"k": "v"})
	if err != nil {
		t.Fatal(err)
	}
	wrongPlan := embedded
	wrongPlan.Planner = "other"

	tests := []struct {
		name    string
		config  string
		planner *fakePlanner
		set     map[string]map[string]string
		omit    bool
		want    e.Code
	}{
		{"a planner that is not built in", oneE2E, nil, nil, true, e.CodeUnsupported},
		{"values for an unlisted planner", oneE2E, &fakePlanner{}, map[string]map[string]string{"ghost": {"k": "v"}}, false, e.CodeUsage},
		{"an uncoded planner failure", oneE2E, &fakePlanner{err: errors.New("boom")}, nil, false, e.CodeInternal},
		{"a target attributed to another planner", oneE2E, &fakePlanner{targets: []Target{e2eTarget("other", "e2e/a")}}, nil, false, e.CodeInternal},
		{"an embedded plan attributed to another planner", oneE2E, &fakePlanner{targets: []Target{e2eTarget("fake", "e2e/a")}, plans: []PlannerPlan{wrongPlan}}, nil, false, e.CodeInternal},
		{"a target missing an input its executor requires", oneE2E, &fakePlanner{targets: []Target{{ID: "e2e/a", Source: Source{Planner: "fake"}, Inputs: Inputs{Suite: "nvke/e2e"}}}}, nil, false, e.CodeUsage},
		{"two targets with one id", oneE2E, &fakePlanner{targets: []Target{e2eTarget("fake", "e2e/a"), e2eTarget("fake", "e2e/a")}}, nil, false, e.CodeUsage},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			planners := map[string]Planner{}
			if !tc.omit {
				planners["fake"] = tc.planner
			}
			r := req(writePlanners(t, tc.config))
			r.Vars = tc.set
			plan, err := buildFrom(context.Background(), r, planners)
			if err == nil {
				t.Fatalf("a plan was built: %+v", plan)
			}
			if got := codeOf(t, err); got != tc.want {
				t.Fatalf("code = %s, want %s (%v)", got, tc.want, err)
			}
			if plan != nil {
				t.Fatal("a failure returned a plan")
			}
		})
	}
}

func TestBuildAdmitsBeforeWork(t *testing.T) {
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	planner := &fakePlanner{}
	tests := []struct {
		name string
		ctx  context.Context
		req  testRequest
		want e.Code
	}{
		{"a canceled context", canceled, req(writePlanners(t, oneE2E)), e.CodeTimeout},
		{"no release reference", context.Background(), testRequest{PlannersDir: writePlanners(t, oneE2E)}, e.CodeUsage},
		{"no planners directory", context.Background(), testRequest{Release: Release{Reference: reference}}, e.CodeUsage},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := buildFrom(tc.ctx, tc.req, map[string]Planner{"fake": planner})
			if err == nil || codeOf(t, err) != tc.want {
				t.Fatalf("err = %v, want code %s", err, tc.want)
			}
		})
	}
	if planner.got.Config != "" {
		t.Fatal("a planner ran although admission failed")
	}
}

func TestLoadConfigRejects(t *testing.T) {
	good := "apiVersion: nvkr.dev/validation-planners/v1\nkind: ValidationPlanners\n"
	tests := []struct {
		name string
		body string
		want e.Code
	}{
		{"another schema", "apiVersion: nvkr.dev/other/v1\nkind: ValidationPlanners\nplanners:\n  - {name: a, executor: nvke-e2e-gotest, config: a.json}\n", e.CodeUnsupported},
		{"no planners", good + "planners: []\n", e.CodeUsage},
		{"an unknown field", good + "planners:\n  - {name: a, executor: nvke-e2e-gotest, config: a.json, extra: x}\n", e.CodeUsage},
		{"an unknown executor", good + "planners:\n  - {name: a, executor: sudo, config: a.json}\n", e.CodeUnsupported},
		{"a repeated planner", good + "planners:\n  - {name: a, executor: nvke-e2e-gotest, config: a.json}\n  - {name: a, executor: nvke-e2e-gotest, config: b.json}\n", e.CodeUsage},
		{"a config that leaves the directory", good + "planners:\n  - {name: a, executor: nvke-e2e-gotest, config: ../a.json}\n", e.CodeUsage},
		{"an absolute config", good + "planners:\n  - {name: a, executor: nvke-e2e-gotest, config: /etc/passwd}\n", e.CodeUsage},
		{"an anchor", good + "planners:\n  - &x {name: a, executor: nvke-e2e-gotest, config: a.json}\n", e.CodeUsage},
		{"two documents", good + "planners:\n  - {name: a, executor: nvke-e2e-gotest, config: a.json}\n---\nx: y\n", e.CodeUsage},
		{"a repeated key", good + "planners:\n  - {name: a, name: b, executor: nvke-e2e-gotest, config: a.json}\n", e.CodeUsage},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := LoadConfig(writePlanners(t, tc.body))
			if err == nil {
				t.Fatal("the configuration was accepted")
			}
			if got := codeOf(t, err); got != tc.want {
				t.Fatalf("code = %s, want %s (%v)", got, tc.want, err)
			}
		})
	}
	t.Run("a missing file", func(t *testing.T) {
		if _, err := LoadConfig(t.TempDir()); err == nil || codeOf(t, err) != e.CodeUsage {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestShippedPlannersConfigsLoad(t *testing.T) {
	for _, dir := range []string{"../../../inputs/testing/planners"} {
		t.Run(dir, func(t *testing.T) {
			cfg, err := LoadConfig(dir)
			if err != nil {
				t.Fatal(err)
			}
			if len(cfg.Planners) == 0 {
				t.Fatal("the shipped configuration lists no planner")
			}
		})
	}
}

// runnable is a target an executor can take, so a plan holding it validates.
func runnable(planner, id string) Target {
	t := e2eTarget(planner, id)
	t.Executor = ExecutorNVKEE2EGoTest
	return t
}

func TestPlanValidate(t *testing.T) {
	embedded, err := NewPlannerPlan("p", map[string]string{"k": "v"})
	if err != nil {
		t.Fatal(err)
	}
	valid := func() Plan {
		return Plan{
			SchemaVersion: SchemaVersion, QualificationAuthority: AuthorityNone,
			Release:      ReleaseRef{Reference: reference},
			Targets:      []Target{runnable("p", "e2e/a")},
			PlannerPlans: []PlannerPlan{embedded},
		}
	}
	if err := valid().Validate(); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name   string
		mutate func(*Plan)
		want   e.Code
	}{
		{"another schema", func(p *Plan) { p.SchemaVersion = "x" }, e.CodeUnsupported},
		{"authority claimed", func(p *Plan) { p.QualificationAuthority = "qualified" }, e.CodeUsage},
		{"no release", func(p *Plan) { p.Release.Reference = "" }, e.CodeUsage},
		{"a target with no id", func(p *Plan) { p.Targets[0].ID = "" }, e.CodeUsage},
		{"a target with no executor", func(p *Plan) { p.Targets[0].Executor = "" }, e.CodeUsage},
		{"a target that names an executor nothing runs", func(p *Plan) { p.Targets[0].Executor = "nonesuch" }, e.CodeUnsupported},
		{"a target with empty inputs", func(p *Plan) { p.Targets[0].Inputs = Inputs{} }, e.CodeUsage},
		{"a target whose executor lacks its components", func(p *Plan) { p.Targets[0].Inputs.Components = nil }, e.CodeUsage},
		{"a planner plan whose digest does not match its bytes", func(p *Plan) { p.PlannerPlans[0].Plan = []byte(`{"k":"other"}`) }, e.CodeVerifyFailed},
		{"a target that names a plan its planner did not make", func(p *Plan) {
			p.Targets[0].Source.PlannerPlanDigest = "sha256:" + strings.Repeat("0", 64)
		}, e.CodeVerifyFailed},
		{"a component reference that is a URL", func(p *Plan) {
			p.Targets[0].Inputs.Components = map[string]Component{"c": {Reference: "http://x.example.test/a", Origin: OriginRelease}}
		}, e.CodeUsage},
		{"a component url that is not https", func(p *Plan) {
			p.Targets[0].Inputs.Components = map[string]Component{"c": {URL: "http://x.example.test/a", Origin: OriginResolved}}
		}, e.CodeUsage},
		{"a component url with credentials", func(p *Plan) {
			p.Targets[0].Inputs.Components = map[string]Component{"c": {URL: "https://user:pw@x.example.test/a", Origin: OriginResolved}}
		}, e.CodeUsage},
		{"a component url with no host", func(p *Plan) {
			p.Targets[0].Inputs.Components = map[string]Component{"c": {URL: "https://:443/a", Origin: OriginResolved}}
		}, e.CodeUsage},
		{"a target with no planner", func(p *Plan) { p.Targets[0].Source.Planner = "" }, e.CodeUsage},
		{"a test origin with no commit", func(p *Plan) {
			p.Targets[0].Inputs.TestOrigin = &TestOrigin{Repo: "https://example.test/src"}
		}, e.CodeUsage},
		{"a component with no origin", func(p *Plan) {
			p.Targets[0].Inputs.Components = map[string]Component{"c": {Version: "1"}}
		}, e.CodeUsage},
		{"a component with an unknown origin", func(p *Plan) {
			p.Targets[0].Inputs.Components = map[string]Component{"c": {Version: "1", Origin: "guess"}}
		}, e.CodeUsage},
		{"a component that carries nothing", func(p *Plan) {
			p.Targets[0].Inputs.Components = map[string]Component{"c": {Origin: OriginRelease}}
		}, e.CodeUsage},
		{"a planner plan that is not a digest", func(p *Plan) { p.PlannerPlans[0].Digest = "sha256:short" }, e.CodeUsage},
		{"two plans from one planner", func(p *Plan) { p.PlannerPlans = append(p.PlannerPlans, embedded) }, e.CodeUsage},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p := valid()
			tc.mutate(&p)
			err := p.Validate()
			if err == nil || codeOf(t, err) != tc.want {
				t.Fatalf("err = %v, want code %s", err, tc.want)
			}
		})
	}
}

func TestNewPlannerPlanBindsItsDigest(t *testing.T) {
	value := map[string]string{"b": "2", "a": "1"}
	pp, err := NewPlannerPlan("p", value)
	if err != nil {
		t.Fatal(err)
	}
	want, err := canonical.Digest(canonical.KindPlannerPlan, value)
	if err != nil {
		t.Fatal(err)
	}
	if pp.Digest != want || string(pp.Plan) != `{"a":"1","b":"2"}` {
		t.Fatalf("plan = %+v", pp)
	}
}

func TestPlannerPlansAreNotPartOfThePlanEncoding(t *testing.T) {
	pp, err := NewPlannerPlan("p", map[string]string{"k": "v"})
	if err != nil {
		t.Fatal(err)
	}
	plan := Plan{
		SchemaVersion: SchemaVersion, QualificationAuthority: AuthorityNone,
		Release:      ReleaseRef{Reference: reference},
		Targets:      []Target{func() Target { t := runnable("p", "e2e/a"); t.Source.PlannerPlanDigest = pp.Digest; return t }()},
		PlannerPlans: []PlannerPlan{pp},
	}
	raw, err := plan.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `"k":"v"`) || strings.Contains(string(raw), "plans") {
		t.Fatalf("the plan carries the planner plan: %s", raw)
	}
	if !strings.Contains(string(raw), pp.Digest) {
		t.Fatalf("the target does not name the planner plan's digest: %s", raw)
	}
	if pp.FileName() != "p.json" || string(pp.Encode()) != `{"k":"v"}`+"\n" {
		t.Fatalf("file = %q %q", pp.FileName(), pp.Encode())
	}
}

// described builds a release whose outputs each record one source at v1.2.3 for
// each of their components.
func described(release string, outputs ...lifecycle.PublishedOutput) lifecycle.ReleaseBuild {
	published := make([]lifecycle.PublishedOutput, 0, len(outputs))
	for _, o := range outputs {
		o.Sources = nil
		for _, component := range o.Components {
			o.Sources = append(o.Sources, recorded(component, "https://example.test/src", "v1.2.3", strings.Repeat("c", 40), strings.Repeat("d", 40)))
		}
		published = append(published, o)
	}
	return lifecycle.ReleaseBuild{Release: release, Outputs: published}
}

func output(name, c string) lifecycle.PublishedOutput {
	return lifecycle.PublishedOutput{
		Name: name, Kind: lifecycle.OutputOCI,
		Reference: "registry.example.test/nvkr/" + name + "@" + digest(c), Digest: digest(c),
		Components: []string{"c-" + name},
	}
}

// cliOutput is the output the fixture targets' cli component names.
func cliOutput() lifecycle.PublishedOutput {
	digest := "sha256:" + strings.Repeat("a", 64)
	return lifecycle.PublishedOutput{Name: "nvkectl-fixture", Kind: lifecycle.OutputOCI, Reference: "registry.example.test/nvkectl@" + digest, Digest: digest}
}

func generateReq(dir string) GenerateRequest {
	return GenerateRequest{Reference: reference, Policy: "policy.yaml", PlannersDir: dir}
}

func TestGenerateReadsTheReleaseThenPlansFromTheDescription(t *testing.T) {
	var read []string
	fast := func(_ context.Context, ref, policy string, _ lifecycle.QualificationRuntimeOptions) (lifecycle.ReleaseBuild, error) {
		read = append(read, ref, policy)
		return described(reference, output("nvkectl", "c"), output("nvke-controller", "a"), cliOutput()), nil
	}
	planner := &fakePlanner{targets: []Target{e2eTarget("fake", "e2e/a")}}
	plan, err := generate(context.Background(), generateReq(writePlanners(t, oneE2E)), map[string]Planner{"fake": planner}, lifecycle.QualificationRuntimeOptions{}, fast)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(read, ",") != reference+",policy.yaml" {
		t.Fatalf("read %v", read)
	}
	if len(planner.got.Release.Sources) != 1 || planner.got.Release.Sources[0].Tag != "v1.2.3" || len(planner.got.Release.Sources[0].Components) != 2 {
		t.Fatalf("release sources = %+v, want the sources the outputs record", planner.got.Release.Sources)
	}
	got := planner.got.Release.Outputs
	if len(got) != 3 || got[0].Name != "nvkectl" || got[0].Digest != digest("c") || got[0].Version != "v1.2.3" {
		t.Fatalf("release outputs = %+v, want the described ones with their versions", got)
	}
	if plan.Release.Reference != reference {
		t.Fatalf("release = %s", plan.Release.Reference)
	}
}

func TestOutputVersionIsTheTagOfTheOneSourceThatBuiltIt(t *testing.T) {
	sources := []BuiltSource{
		{Repo: "nvke", Tag: "v0.23.0", Components: []string{"controller", "capi"}},
		{Repo: "ovn", Tag: "v2.4.2", Components: []string{"cni"}},
	}
	tests := []struct {
		name       string
		components []string
		want       string
	}{
		{"one source", []string{"controller"}, "v0.23.0"},
		{"two components of one source", []string{"controller", "capi"}, "v0.23.0"},
		{"components of two sources at different tags", []string{"controller", "cni"}, ""},
		{"a component built from no source", []string{"tool"}, ""},
		{"one built from source and one not", []string{"controller", "tool"}, "v0.23.0"},
		{"no components", nil, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := outputVersion(tc.components, sources); got != tc.want {
				t.Fatalf("version = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestComponentVersionsMapEachTaggedSourceComponentToItsTag(t *testing.T) {
	sources := []BuiltSource{
		{Repo: "nvke", Tag: "v0.23.0", Components: []string{"os-image"}},
		{Repo: "ovn", Tag: "v2.4.2", Components: []string{"cni"}},
		{Repo: "untagged", Components: []string{"loose"}},
	}
	got := componentVersions([]string{"os-image", "cni", "loose", "tool"}, sources)
	if len(got) != 2 || got["os-image"] != "v0.23.0" || got["cni"] != "v2.4.2" {
		t.Fatalf("versions = %v, want only the components built from tagged sources", got)
	}
	if componentVersions([]string{"tool"}, sources) != nil {
		t.Fatal("a component built from no source got a version")
	}
}

func TestGenerateFailsClosed(t *testing.T) {
	other := "registry.example.test/nvkr/releases@" + digest("9")
	bad := output("nvkectl", "c")
	bad.Digest = "not-a-digest"
	noReference := output("nvkectl", "c")
	noReference.Reference = ""

	tests := []struct {
		name    string
		req     func(t *testing.T) GenerateRequest
		read    lifecycle.ReleaseBuild
		readE   error
		want    e.Code
		reached bool
	}{
		{"the read fails", func(t *testing.T) GenerateRequest { return generateReq(writePlanners(t, oneE2E)) }, lifecycle.ReleaseBuild{}, e.New(e.CodeVerifyFailed, "no"), e.CodeVerifyFailed, true},
		{"a different release", func(t *testing.T) GenerateRequest { return generateReq(writePlanners(t, oneE2E)) }, described(other, output("a", "a")), nil, e.CodeVerifyFailed, true},
		{"no release", func(t *testing.T) GenerateRequest { return generateReq(writePlanners(t, oneE2E)) }, described("", output("a", "a")), nil, e.CodeProvenanceMissing, true},
		{"an output with no digest", func(t *testing.T) GenerateRequest { return generateReq(writePlanners(t, oneE2E)) }, described(reference, bad), nil, e.CodeProvenanceMissing, true},
		{"an output with no reference", func(t *testing.T) GenerateRequest { return generateReq(writePlanners(t, oneE2E)) }, described(reference, noReference), nil, e.CodeProvenanceMissing, true},
		{"a reference that is a URL", func(t *testing.T) GenerateRequest {
			r := generateReq(writePlanners(t, oneE2E))
			r.Reference = "https://registry.example.test/x@" + digest("1")
			return r
		}, lifecycle.ReleaseBuild{}, nil, e.CodeUnverifiedRef, false},
		{"no policy", func(t *testing.T) GenerateRequest {
			r := generateReq(writePlanners(t, oneE2E))
			r.Policy = ""
			return r
		}, lifecycle.ReleaseBuild{}, nil, e.CodeUsage, false},
		{"a planners directory with no configuration", func(t *testing.T) GenerateRequest { return generateReq(t.TempDir()) }, lifecycle.ReleaseBuild{}, nil, e.CodeUsage, false},
		{"a planner configuration file that does not exist", func(t *testing.T) GenerateRequest {
			dir := writePlanners(t, oneE2E)
			if err := os.Remove(filepath.Join(dir, "fake", "planner.json")); err != nil {
				t.Fatal(err)
			}
			return generateReq(dir)
		}, lifecycle.ReleaseBuild{}, nil, e.CodeUsage, false},
		{"a planner configuration file that is not a regular file", func(t *testing.T) GenerateRequest {
			dir := writePlanners(t, oneE2E)
			file := filepath.Join(dir, "fake", "planner.json")
			if err := os.Remove(file); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(file, 0o755); err != nil {
				t.Fatal(err)
			}
			return generateReq(dir)
		}, lifecycle.ReleaseBuild{}, nil, e.CodeUsage, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			reached := false
			fast := func(context.Context, string, string, lifecycle.QualificationRuntimeOptions) (lifecycle.ReleaseBuild, error) {
				reached = true
				return tc.read, tc.readE
			}
			planner := &fakePlanner{targets: []Target{e2eTarget("fake", "e2e/a")}}
			plan, err := generate(context.Background(), tc.req(t), map[string]Planner{"fake": planner}, lifecycle.QualificationRuntimeOptions{}, fast)
			if err == nil {
				t.Fatalf("a plan was made: %+v", plan)
			}
			if got := codeOf(t, err); got != tc.want {
				t.Fatalf("code = %s, want %s (%v)", got, tc.want, err)
			}
			if plan != nil {
				t.Fatal("a failure returned a plan")
			}
			if reached != tc.reached {
				t.Fatalf("read reached = %v, want %v: admission must precede registry work", reached, tc.reached)
			}
		})
	}
}

func TestReadFileStaysInsideTheDirectory(t *testing.T) {
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret.yaml"), []byte("outside"), 0o644); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "ok.yaml"), []byte("inside"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sub", "big.yaml"), []byte(strings.Repeat("x", 100)), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "secret.yaml"), filepath.Join(dir, "file-link.yaml")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "dir-link")); err != nil {
		t.Fatal(err)
	}
	if got, err := ReadFile(dir, "ok.yaml", 1024); err != nil || string(got) != "inside" {
		t.Fatalf("a file inside the directory: %q, %v", got, err)
	}
	for name, path := range map[string]string{
		"a parent reference":         "../" + filepath.Base(outside) + "/secret.yaml",
		"an absolute path":           filepath.Join(outside, "secret.yaml"),
		"a link to a file outside":   "file-link.yaml",
		"a link to a directory":      "dir-link/secret.yaml",
		"a directory":                "sub",
		"a file over the limit":      "sub/big.yaml",
		"a file that does not exist": "absent.yaml",
	} {
		limit := int64(1024)
		if name == "a file over the limit" {
			limit = 10
		}
		if _, err := ReadFile(dir, path, limit); err == nil || codeOf(t, err) != e.CodeUsage {
			t.Errorf("%s: err = %v, want a usage error", name, err)
		}
	}
}

// pickyPlanner refuses a value before any release exists.
type pickyPlanner struct{ fakePlanner }

func (*pickyPlanner) Admit(_, _ string, vars map[string]string) error {
	if _, bad := vars["typo"]; bad {
		return e.New(e.CodeUsage, "planner does not take typo")
	}
	return nil
}

func TestGenerateRefusesBadValuesBeforeReachingTheRelease(t *testing.T) {
	reached := false
	read := func(context.Context, string, string, lifecycle.QualificationRuntimeOptions) (lifecycle.ReleaseBuild, error) {
		reached = true
		return described(reference, output("a", "a"), cliOutput()), nil
	}
	planner := &pickyPlanner{fakePlanner{targets: []Target{runnable("fake", "e2e/a")}}}
	for name, tc := range map[string]struct {
		vars     map[string]map[string]string
		planners map[string]Planner
		want     e.Code
	}{
		"a value the planner rejects": {map[string]map[string]string{"fake": {"typo": "x"}}, map[string]Planner{"fake": planner}, e.CodeUsage},
		"a planner the config omits":  {map[string]map[string]string{"other": {"k": "v"}}, map[string]Planner{"fake": planner}, e.CodeUsage},
		"a planner this build lacks":  {nil, map[string]Planner{}, e.CodeUnsupported},
	} {
		req := generateReq(writePlanners(t, oneE2E))
		req.Vars = tc.vars
		if _, err := generate(context.Background(), req, tc.planners, lifecycle.QualificationRuntimeOptions{}, read); err == nil || codeOf(t, err) != tc.want {
			t.Errorf("%s: err = %v, want code %s", name, err, tc.want)
		}
		if reached {
			t.Fatalf("%s: the release was reached before the input was refused", name)
		}
	}
}

func TestGenerateRunsTheConfigurationItAdmitted(t *testing.T) {
	dir := writePlanners(t, oneE2E)
	// The release is acquired after admission, and something replaces the
	// configuration while it is.
	read := func(context.Context, string, string, lifecycle.QualificationRuntimeOptions) (lifecycle.ReleaseBuild, error) {
		other := strings.Replace(oneE2E, "nvke-e2e-gotest", "another-executor", 1)
		if err := os.WriteFile(filepath.Join(dir, ConfigFile), []byte(other), 0o644); err != nil {
			t.Fatal(err)
		}
		return described(reference, output("a", "a"), cliOutput()), nil
	}
	planner := &fakePlanner{targets: []Target{runnable("fake", "e2e/a")}}
	plan, err := generate(context.Background(), generateReq(dir), map[string]Planner{"fake": planner}, lifecycle.QualificationRuntimeOptions{}, read)
	if err != nil {
		t.Fatal(err)
	}
	if got := plan.Targets[0].Executor; got != ExecutorNVKEE2EGoTest {
		t.Fatalf("executor = %q, want the admitted configuration's %q", got, ExecutorNVKEE2EGoTest)
	}
}

func TestAnOutputsVersionComesFromItsOwnSBOMsNotASiblingVariants(t *testing.T) {
	tree := strings.Repeat("e", 40)
	published := func(name, c, tag, commit string) lifecycle.PublishedOutput {
		o := output(name, c)
		o.Components = []string{"os-image"}
		o.Sources = []lifecycle.PublishedSource{recorded("os-image", "https://example.test/nvke", tag, strings.Repeat(commit, 40), tree)}
		return o
	}
	// The release holds the component at two tags.
	build := lifecycle.ReleaseBuild{
		Release: reference,
		Outputs: []lifecycle.PublishedOutput{published("ordinary", "a", "v0.23.0", "a"), published("variant", "b", "v0.99.0", "b")},
	}
	release, err := ReleaseFromBuild(build, reference)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, o := range release.Outputs {
		got[o.Name] = o.Version
		if len(o.Sources) != 1 {
			t.Errorf("%s has %d sources, want only its own", o.Name, len(o.Sources))
		}
	}
	if got["ordinary"] != "v0.23.0" || got["variant"] != "v0.99.0" {
		t.Fatalf("versions = %v, want each output's own tag", got)
	}
	if len(release.Sources) != 2 {
		t.Fatalf("release sources = %d, want the union of both", len(release.Sources))
	}
}

// A tag keeps its module prefix, because a planner that wants the version a
// build stamped has to derive it from the exact tag.
func TestAnOutputsVersionKeepsTheExactTag(t *testing.T) {
	o := output("cli", "a")
	o.Components = []string{"nvkectl"}
	o.Sources = []lifecycle.PublishedSource{recorded("nvkectl", "https://example.test/nvke", "cli/v0.23.0", strings.Repeat("a", 40), strings.Repeat("e", 40))}
	release, err := ReleaseFromBuild(lifecycle.ReleaseBuild{Release: reference, Outputs: []lifecycle.PublishedOutput{o}}, reference)
	if err != nil {
		t.Fatal(err)
	}
	if got := release.Outputs[0].Version; got != "cli/v0.23.0" {
		t.Fatalf("version = %q, want the exact tag", got)
	}
}

func TestReleaseFromBuildPreservesIndexPlatforms(t *testing.T) {
	o := output("cli", "a")
	o.Platforms = []string{"linux/amd64", "linux/arm64"}
	o.Components = []string{"nvkectl"}
	o.Sources = []lifecycle.PublishedSource{recorded("nvkectl", "https://example.test/nvke", "cli/v0.23.0", strings.Repeat("a", 40), strings.Repeat("e", 40))}
	release, err := ReleaseFromBuild(lifecycle.ReleaseBuild{Release: reference, Outputs: []lifecycle.PublishedOutput{o}}, reference)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(release.Outputs[0].Platforms, ",") != "linux/amd64,linux/arm64" {
		t.Fatal("lost index platforms")
	}
	release.Outputs[0].Platforms[0] = "changed"
	if o.Platforms[0] != "linux/amd64" {
		t.Fatal("platform projection aliases its input")
	}
}

func TestBuildRefusesARequestWithNoAdmission(t *testing.T) {
	planner := &fakePlanner{targets: []Target{runnable("fake", "e2e/a")}}
	_, err := Build(context.Background(), Request{Release: Release{Reference: reference}})
	if err == nil || codeOf(t, err) != e.CodeUsage {
		t.Fatalf("err = %v, want a usage error for a request that was never admitted", err)
	}
	if planner.got.Config != "" {
		t.Fatal("a planner ran for a request that was never admitted")
	}
}

// checkingPlanner reads its own file when it is admitted, as a planner checks
// its documents before a release exists.
type checkingPlanner struct {
	fakePlanner
	root, config string
}

func (p *checkingPlanner) Admit(root, config string, _ map[string]string) error {
	p.root, p.config = root, config
	raw, err := ReadFile(root, "fake/planner.json", 1<<10)
	if err != nil {
		return err
	}
	if strings.Contains(string(raw), "malformed") {
		return e.New(e.CodeUsage, "planner file is malformed")
	}
	return nil
}

func TestAdmitLetsAPlannerCheckItsOwnFilesBeforeTheRelease(t *testing.T) {
	dir := writePlanners(t, oneE2E)
	planner := &checkingPlanner{fakePlanner: fakePlanner{targets: []Target{runnable("fake", "e2e/a")}}}
	admission, err := Admit(dir, nil, map[string]Planner{"fake": planner})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = admission.Close() }()
	// The planner is handed the admitted copy and not the original directory.
	if planner.root == "" || planner.root == dir || planner.config != filepath.Join(planner.root, "fake", "planner.json") {
		t.Fatalf("planner root = %q, config = %q, want a copy of %q", planner.root, planner.config, dir)
	}

	if err := os.WriteFile(filepath.Join(dir, "fake", "planner.json"), []byte("malformed"), 0o644); err != nil {
		t.Fatal(err)
	}
	reached := false
	read := func(context.Context, string, string, lifecycle.QualificationRuntimeOptions) (lifecycle.ReleaseBuild, error) {
		reached = true
		return described(reference, output("a", "a"), cliOutput()), nil
	}
	if _, err := generate(context.Background(), generateReq(dir), map[string]Planner{"fake": planner}, lifecycle.QualificationRuntimeOptions{}, read); err == nil || codeOf(t, err) != e.CodeUsage {
		t.Fatalf("err = %v, want the planner's refusal of its own file", err)
	}
	if reached {
		t.Fatal("the release was reached before a malformed planner file was refused")
	}
}

func TestRejectUnknownVars(t *testing.T) {
	tests := []struct {
		name    string
		vars    map[string]string
		allowed []string
		want    e.Code
		message string
	}{
		{"no values", nil, []string{"overrides"}, "", ""},
		{"only allowed values", map[string]string{"overrides": "a=b"}, []string{"overrides", "other"}, "", ""},
		{"a misspelled value", map[string]string{"overides": "a=b"}, []string{"overrides"}, e.CodeUsage, "overides"},
		{"an allowed value and an unknown one", map[string]string{"overrides": "a=b", "extra": "x"}, []string{"overrides"}, e.CodeUsage, "extra"},
		{"a value when none is allowed", map[string]string{"k": "v"}, nil, e.CodeUsage, "k"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := RejectUnknownVars("fake", tc.vars, tc.allowed...)
			if tc.want == "" {
				if err != nil {
					t.Fatalf("err = %v, want none", err)
				}
				return
			}
			if err == nil || codeOf(t, err) != tc.want || !strings.Contains(err.Error(), tc.message) {
				t.Fatalf("err = %v, want code %s naming %q", err, tc.want, tc.message)
			}
		})
	}
}

func TestReleaseOutput(t *testing.T) {
	release := Release{Outputs: []Output{{Name: "a"}, {Name: "b"}, {Name: "dup"}, {Name: "dup"}}}
	tests := []struct {
		name string
		want e.Code
	}{
		{"a", ""},
		{"missing", e.CodeNoMatch},
		{"dup", e.CodeAmbiguous},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := release.Output(tc.name)
			if tc.want == "" {
				if err != nil || got.Name != tc.name {
					t.Fatalf("Output(%q) = %+v, %v, want the output", tc.name, got, err)
				}
				return
			}
			if err == nil || codeOf(t, err) != tc.want {
				t.Fatalf("Output(%q) err = %v, want code %s", tc.name, err, tc.want)
			}
		})
	}
}

// A test origin repository is where a plan keeps the source of its tests, so a
// value that can carry a credential into the plan is refused whether or not it
// parses, while a local path and the conventional scp-style address stay valid.
func TestRepoCredentialProblem(t *testing.T) {
	tests := []struct {
		repo string
		want string
	}{
		{"https://example.test/org/nvke.git", ""},
		{"HTTPS://Example.test/org/nvke/", ""},
		{"file:///tmp/local/repo", ""},
		{"/tmp/local/repo", ""},
		{"/tmp/dir@version/repo", ""},
		{"./relative/repo", ""},
		{"git@example.test:org/nvke.git", ""},
		{"example.test:org/nvke.git", ""},
		{"example.test:repo@v1", ""},
		{"git@example.test:repo@v1.git", ""},
		{"tmp@v1/repo", ""},
		{"dir@v1/sub:dir", ""},
		{"///tmp/local/repo", ""},
		{"///tmp/repo?version", ""},
		{"/tmp/repo?version", ""},
		{"///tmp/dir@version/repo", ""},
		{"https://:443/org/nvke.git", "host"},
		{"http://:8080/org/nvke.git", "host"},
		{"//", "host"},
		{"//:443/org/nvke.git", "host"},
		{"file:///tmp/repo?token=synthetic", "query"},
		{"http:///user:synthetic@example.test/org/nvke.git", "host"},
		{"https:///user:synthetic@example.test/org/nvke.git", "host"},
		{"HTTPS:///user:synthetic@example.test/org/nvke.git", "host"},
		{"ssh:///git@example.test/org/nvke.git", "host"},
		{"https://user@example.test/org/nvke.git", "userinfo"},
		{"https://user:synthetic@example.test/org/nvke.git", "userinfo"},
		{"https://example.test/org/nvke.git?token=synthetic", "query"},
		{"https://example.test/org/nvke.git?", "query"},
		{"https://example.test/org/nvke.git#synthetic", "fragment"},
		{"https://example.test/org/nvke.git#", "fragment"},
		{"https://user:pa/ss@example.test/org/nvke.git", "parses"},
		{"https://example.test:bad/org/nvke.git", "parses"},
		{"//user:synthetic@example.test/org/nvke.git", "userinfo"},
		{"//example.test/org/nvke.git?token=synthetic", "query"},
		{"https::https://user:synthetic@example.test/org/nvke.git", "remote-helper"},
		{"git::https://example.test/org/nvke.git", "remote-helper"},
		{"helper::repo?token=synthetic", "remote-helper"},
		{"helper::repo", "remote-helper"},
		{"1helper::opaque-secret", "remote-helper"},
		{"0::opaque-secret", "remote-helper"},
		{"x:y://user:synthetic@example.test/org/nvke.git", "hierarchical"},
		{"example.test:a@b:c", "scp-style"},
		{"example.test:org/nvke.git?token=synthetic", "scp-style"},
		{"git@example.test:org/nvke.git#synthetic", "scp-style"},
		{"synthetic@example.test:org/nvke.git", "scp-style"},
		{"user:synthetic@example.test:org/nvke.git", "scp-style"},
	}
	for _, tc := range tests {
		t.Run(tc.repo, func(t *testing.T) {
			got := repoCredentialProblem(tc.repo)
			if tc.want == "" {
				if got != "" {
					t.Fatalf("repoCredentialProblem(%q) = %q, want it accepted", tc.repo, got)
				}
				return
			}
			if !strings.Contains(got, tc.want) {
				t.Fatalf("repoCredentialProblem(%q) = %q, want it to say %q", tc.repo, got, tc.want)
			}
			if strings.Contains(got, "synthetic") {
				t.Fatalf("reason %q repeats the value", got)
			}
		})
	}
}

// Encode is where a plan is serialized, so a test origin repository that can
// carry a credential stops there with a coded error that does not repeat it, and
// the values that stay valid still encode.
func TestPlanEncodeRefusesACredentialInATestOriginRepository(t *testing.T) {
	embedded, err := NewPlannerPlan("p", map[string]string{"k": "v"})
	if err != nil {
		t.Fatal(err)
	}
	plan := func(repo string) Plan {
		target := runnable("p", "e2e/a")
		target.Inputs.TestOrigin = &TestOrigin{Repo: repo, Commit: strings.Repeat("c", 40), TreeHash: strings.Repeat("d", 40)}
		return Plan{
			SchemaVersion: SchemaVersion, QualificationAuthority: AuthorityNone,
			Release:      ReleaseRef{Reference: reference},
			Targets:      []Target{target},
			PlannerPlans: []PlannerPlan{embedded},
		}
	}
	for _, repo := range []string{
		"https://user:synthetic@example.test/nvke.git",
		"https://example.test/nvke.git?token=synthetic",
		"https://example.test/nvke.git#synthetic",
		"https://user:pa/ss@example.test/nvke.git",
		"http:///user:synthetic@example.test/nvke.git",
		"https:///user:synthetic@example.test/nvke.git",
		"https://:443/nvke.git",
		"//:443/nvke.git",
		"//user:synthetic@example.test/nvke.git",
		"https::https://user:synthetic@example.test/nvke.git",
		"helper::repo?token=synthetic",
		"1helper::opaque-synthetic",
		"example.test:org/nvke.git?token=synthetic",
		"synthetic@example.test:org/nvke.git",
	} {
		t.Run(repo, func(t *testing.T) {
			raw, err := plan(repo).Encode()
			if err == nil || codeOf(t, err) != e.CodeUsage {
				t.Fatalf("Encode = %v, want code %s", err, e.CodeUsage)
			}
			if raw != nil {
				t.Fatalf("Encode returned %d bytes with its error", len(raw))
			}
			if strings.Contains(err.Error(), "synthetic") || strings.Contains(err.Error(), "pa/ss") {
				t.Fatalf("err = %v, which repeats a credential-shaped value", err)
			}
		})
	}
	for _, repo := range []string{"https://example.test/nvke.git", "git@example.test:org/nvke.git", "git@example.test:repo@v1.git", "example.test:org/nvke.git", "example.test:repo@v1", "///tmp/local/repo", "///tmp/repo?version", "/tmp/repo?version", "/tmp/local/repo", "tmp@v1/repo"} {
		t.Run("valid "+repo, func(t *testing.T) {
			if _, err := plan(repo).Encode(); err != nil {
				t.Fatalf("Encode(%q) = %v, want a plan", repo, err)
			}
		})
	}
}
