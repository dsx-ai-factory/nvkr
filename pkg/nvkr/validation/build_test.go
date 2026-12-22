// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package validation

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/internal/testutil/nvkefixture"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/provenance"
)

// fakeBuild stands in for a compiled, not yet executed local Run.
type fakeBuild struct {
	preview    provenance.Description
	previewErr error
	captureErr error
	executeErr error
	built      builtRun
	executed   int
}

func (b *fakeBuild) Preview() (provenance.Description, error) { return b.preview, b.previewErr }

// asPreview strips what only a completed Run observes: its content subject,
// output digests and members.
func asPreview(d provenance.Description) provenance.Description {
	d = asRecordedPreview(d)
	for i := range d.Outputs {
		for j := range d.Outputs[i].Producers {
			d.Outputs[i].Producers[j].Members = nil
		}
	}
	return d
}

// asRecordedPreview is what lifecycle's RecordedPreview gives for a completed
// Run's description: the same producers, with members named but no observed
// content subject, output digests or member digests.
func asRecordedPreview(d provenance.Description) provenance.Description {
	d.ContentSubject = ""
	d.Outputs = slices.Clone(d.Outputs)
	for i := range d.Outputs {
		out := &d.Outputs[i]
		out.Digest = ""
		out.Producers = slices.Clone(out.Producers)
		for j := range out.Producers {
			p := &out.Producers[j]
			p.Members = slices.Clone(p.Members)
			for k := range p.Members {
				p.Members[k].Digest = ""
			}
		}
	}
	return d
}

func (b *fakeBuild) AdmitCapture() error { return b.captureErr }

func (b *fakeBuild) Execute(context.Context) (builtRun, error) {
	b.executed++
	if b.executeErr != nil {
		return builtRun{}, b.executeErr
	}
	return b.built, nil
}

func fixtureBuild() *fakeBuild {
	run := fixtureRun()
	description := run.description
	return &fakeBuild{preview: asRecordedPreview(run.provenance), built: builtRun{directory: ".nvkr/runs/build-001",
		identity: RunIdentity{Attempt: description.Attempt, PlanDigest: description.PlanDigest, ContentSubject: description.ContentSubject}}}
}

func fixtureBuildRequest() BuildRequest {
	return BuildRequest{Definition: "inputs/definitions/example.yaml", Environment: "inputs/environments/local.yaml",
		Attempt: "build-001", GeneratorVersion: "test"}
}

func planner(build *fakeBuild, planned *[]BuildRequest) func(context.Context, BuildRequest) (plannedBuild, error) {
	return func(_ context.Context, request BuildRequest) (plannedBuild, error) {
		*planned = append(*planned, request)
		return build, nil
	}
}

func TestBuildThenBindNewRun(t *testing.T) {
	build, run, planned, opened := fixtureBuild(), fixtureRun(), []BuildRequest{}, []string{}
	request := fixtureBuildRequest()
	bound, err := preparedFixture(t).build(t.Context(), request, planner(build, &planned), opener(run, &opened))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bound.Close() })
	if len(planned) != 1 || planned[0] != request || build.executed != 1 {
		t.Fatalf("planned %v, executed %d", planned, build.executed)
	}
	// The new attempt is bound through the same path as an existing Run.
	if len(opened) != 1 || opened[0] != ".nvkr/runs/build-001" {
		t.Fatal(opened)
	}
	suites := bound.Suites()
	if len(suites) != 2 || suites[0].Inputs["executable"].Digest != fixtureSubject || suites[1].Image != fixtureImage {
		t.Fatalf("unexpected binding: %+v", suites)
	}
}

func TestBuildRefusedBeforeBuilding(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*fakeBuild)
		code   e.Code
	}{
		{"output-not-in-plan", func(b *fakeBuild) { b.preview.Outputs[0].Name = "other" }, e.CodeProvenanceMissing},
		{"platform-not-declared", func(b *fakeBuild) { b.preview.Outputs[0].Platform = "linux/riscv64" }, e.CodeEngineCapability},
		// A multi-platform index is named before anything is built.
		{"executable-index", func(b *fakeBuild) {
			out := &b.preview.Outputs[0]
			out.Children = []provenance.Child{{Platform: out.Platform, BuildDigest: out.BuildDigest, Producers: out.Producers}}
			out.Platform, out.Producers = "", nil
		}, e.CodeEngineCapability},
		// The declared component must have the planned producer; a CLI variant is not it.
		{"producer-component-variant", func(b *fakeBuild) { b.preview.Outputs[0].Producers[0].Component = "nvkectl-local-site" }, e.CodeProvenanceMissing},
		{"stamp-missing", func(b *fakeBuild) { b.preview.Outputs[0].Producers[0].VersionStamps = nil }, e.CodeInvalidCatalog},
		// The planned version is the bound one, so a launch it cannot fit is refused before building.
		{"version-too-long", func(b *fakeBuild) {
			b.preview.Outputs[0].Producers[0].VersionStamps["NVKECTL_VERSION"] = strings.Repeat("v", maxLaunchStringBytes)
		}, e.CodeEngineCapability},
		{"preview-refused", func(b *fakeBuild) { b.previewErr = e.New(e.CodeInvalidCatalog, "invalid producer") }, e.CodeInvalidCatalog},
		// Binding reads what the Run records, so what it will not record is refused before building:
		// a toolchain image recorded only for a hermetic OCI build, such as none for a Nix build,
		{"toolchain-not-recorded", func(b *fakeBuild) { b.preview.Outputs[0].Producers[0].ToolchainImage = "" }, e.CodeEngineCapability},
		// an executable member only where the package holds one,
		{"member-not-recorded", func(b *fakeBuild) { b.preview.Outputs[0].Producers[0].Members = nil }, e.CodeProvenanceMissing},
		// and no source revision for an acquired producer.
		{"acquired", func(b *fakeBuild) {
			p := &b.preview.Outputs[0].Producers[0]
			p.Source = nil
		}, e.CodeEngineCapability},
		// Capture cannot bind a composite Definition's Run, so it is refused before building.
		{"capture-refused", func(b *fakeBuild) { b.captureErr = e.New(e.CodeEngineCapability, "composite") }, e.CodeEngineCapability},
	} {
		t.Run(tc.name, func(t *testing.T) {
			build, run, planned, opened := fixtureBuild(), fixtureRun(), []BuildRequest{}, []string{}
			tc.mutate(build)
			bound, err := preparedFixture(t).build(t.Context(), fixtureBuildRequest(), planner(build, &planned), opener(run, &opened))
			catalogCode(t, err, tc.code)
			if bound != nil || build.executed != 0 || len(opened) != 0 {
				t.Fatalf("refusal built or bound: executed=%d opened=%v", build.executed, opened)
			}
			if tc.name == "executable-index" && !strings.Contains(err.Error(), `output "nvkectl" is a multi-platform index`) {
				t.Fatalf("build-first does not name the index: %v", err)
			}
		})
	}
	// A compilation failure is returned unchanged; nothing is built.
	failed := func(context.Context, BuildRequest) (plannedBuild, error) {
		return nil, e.New(e.CodeInvalidCatalog, "invalid Definition")
	}
	run, opened := fixtureRun(), []string{}
	_, err := preparedFixture(t).build(t.Context(), fixtureBuildRequest(), failed, opener(run, &opened))
	catalogCode(t, err, e.CodeInvalidCatalog)
	if len(opened) != 0 {
		t.Fatal("compilation failure opened a Run")
	}
}

func TestBuildFailureStartsNoBinding(t *testing.T) {
	build, run, planned, opened := fixtureBuild(), fixtureRun(), []BuildRequest{}, []string{}
	build.executeErr = e.New(e.CodeBuildFailed, "producer failed")
	bound, err := preparedFixture(t).build(t.Context(), fixtureBuildRequest(), planner(build, &planned), opener(run, &opened))
	catalogCode(t, err, e.CodeBuildFailed)
	if bound != nil || build.executed != 1 || len(opened) != 0 {
		t.Fatalf("failed build was bound: executed=%d opened=%v", build.executed, opened)
	}
}

func TestBuildAdmissionBeforeCompiling(t *testing.T) {
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	with := func(change func(*BuildRequest)) BuildRequest {
		request := fixtureBuildRequest()
		change(&request)
		return request
	}
	for _, tc := range []struct {
		name     string
		prepared *PreparedValidation
		ctx      context.Context
		request  BuildRequest
		code     e.Code
	}{
		{"nil-prepared", nil, t.Context(), fixtureBuildRequest(), e.CodeUsage},
		{"nil-context", preparedFixture(t), nil, fixtureBuildRequest(), e.CodeUsage},
		{"canceled", preparedFixture(t), canceled, fixtureBuildRequest(), e.CodeTimeout},
		{"no-definition", preparedFixture(t), t.Context(), with(func(r *BuildRequest) { r.Definition = "" }), e.CodeUsage},
		{"no-environment", preparedFixture(t), t.Context(), with(func(r *BuildRequest) { r.Environment = "" }), e.CodeUsage},
		{"no-attempt", preparedFixture(t), t.Context(), with(func(r *BuildRequest) { r.Attempt = "" }), e.CodeUsage},
		{"no-generator-version", preparedFixture(t), t.Context(), with(func(r *BuildRequest) { r.GeneratorVersion = "" }), e.CodeUsage},
		{"unsafe-attempts-root", preparedFixture(t), t.Context(), with(func(r *BuildRequest) { r.AttemptsRoot = " .nvkr/runs" }), e.CodeUsage},
	} {
		t.Run(tc.name, func(t *testing.T) {
			build, run, planned, opened := fixtureBuild(), fixtureRun(), []BuildRequest{}, []string{}
			bound, err := tc.prepared.build(tc.ctx, tc.request, planner(build, &planned), opener(run, &opened))
			catalogCode(t, err, tc.code)
			if bound != nil || len(planned) != 0 || build.executed != 0 || len(opened) != 0 {
				t.Fatal("admission refusal compiled, built or bound")
			}
		})
	}
}

// The production planner reaches lifecycle compilation, which refuses missing inputs before any build.
func TestBuildUsesLifecycleCompilation(t *testing.T) {
	prepared := preparedFixture(t)
	t.Chdir(t.TempDir())
	bound, err := prepared.Build(t.Context(), fixtureBuildRequest())
	catalogCode(t, err, e.CodeInvalidCatalog)
	if bound != nil {
		t.Fatal("missing inputs were built")
	}
}

// The real pre-build check compiles the Definition and refuses an output the
// Plan does not contain without creating the attempt.
func TestBuildRealPlanCheckRefusesBeforeBuilding(t *testing.T) {
	root := registrationFixture(t)
	raw := bytes.Replace(shippedContract(t), []byte("    output: nvkectl\n"), []byte("    output: missing-cli\n"), 1)
	writeCatalogFile(t, filepath.Join(root, "nvke/nvkectl/contract.yaml"), raw)
	prepared, err := Prepare(t.Context(), root, []string{"nvke/nvkectl/contract"}, "local", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(nvkefixture.Root(t))
	attempts := t.TempDir()
	request := BuildRequest{Definition: "docs/examples/nvke-tutorial/definition-amd64.yaml",
		Environment: "docs/examples/nvke-tutorial/environment-local-amd64.yaml", Attempt: "plan-check",
		AttemptsRoot: attempts, GeneratorVersion: "test"}
	bound, err := prepared.Build(t.Context(), request)
	catalogCode(t, err, e.CodeProvenanceMissing)
	if bound != nil {
		t.Fatal("refused build was bound")
	}
	if _, statErr := os.Stat(filepath.Join(attempts, "plan-check")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("refused build created its attempt: %v", statErr)
	}
}

// A completed build is kept when binding refuses it, and the error names it.
func TestBuildKeepsUnboundAttempt(t *testing.T) {
	build, run, planned, opened := fixtureBuild(), fixtureRun(), []BuildRequest{}, []string{}
	run.description.Outputs[0].Name = "other"
	bound, err := preparedFixture(t).build(t.Context(), fixtureBuildRequest(), planner(build, &planned), opener(run, &opened))
	catalogCode(t, err, e.CodeVerifyFailed)
	if bound != nil || build.executed != 1 || !strings.Contains(err.Error(), ".nvkr/runs/build-001") {
		t.Fatalf("unbound attempt was not named: %v", err)
	}
}

// Build binds only the Run it completed.
func TestBuildRefusesADifferentRun(t *testing.T) {
	build, run, planned, opened := fixtureBuild(), fixtureRun(), []BuildRequest{}, []string{}
	build.built.identity.PlanDigest = fixtureBuildDigest
	bound, err := preparedFixture(t).build(t.Context(), fixtureBuildRequest(), planner(build, &planned), opener(run, &opened))
	catalogCode(t, err, e.CodeVerifyFailed)
	if bound != nil || run.closes != 1 {
		t.Fatalf("different Run was bound or kept open: closes=%d", run.closes)
	}
}

// Inputs of one suite must be planned for one platform, as binding requires,
// so a mixed-platform suite is refused before anything is built.
func TestBuildRefusesMixedPlatformsBeforeBuilding(t *testing.T) {
	build, run, planned, opened := fixtureBuild(), multiRoleRun(), []BuildRequest{}, []string{}
	build.preview = asRecordedPreview(run.provenance)
	for i := range build.preview.Outputs {
		if build.preview.Outputs[i].Name == "nvkectl-source" {
			build.preview.Outputs[i].Platform = "linux/amd64"
		}
	}
	bound, err := multiRolePrepared(t).build(t.Context(), fixtureBuildRequest(), planner(build, &planned), opener(run, &opened))
	catalogCode(t, err, e.CodeEngineCapability)
	if bound != nil || build.executed != 0 || len(opened) != 0 {
		t.Fatalf("mixed-platform suite was built: executed=%d opened=%v", build.executed, opened)
	}
}

// A v2 member the completed Run will not attribute is refused before the
// build. Lifecycle attributes a local Run's executable member only under its
// component's name, so another name can never bind.
func TestBuildRefusesAV2MemberTheRunWillNotAttribute(t *testing.T) {
	for _, tc := range []struct {
		member string
		code   e.Code
	}{
		{"nvke-tools", ""},
		{"LICENSE", e.CodeProvenanceMissing},
	} {
		t.Run(tc.member, func(t *testing.T) {
			root := registrationFixture(t)
			raw := bytes.Replace(shippedContract(t), []byte("validator-registration/v1"), []byte("validator-registration/v2"), 1)
			raw = bytes.Replace(raw, []byte("    component: nvkectl\n    format: executable\n"),
				[]byte("    component: nvke-tools\n    format: executable\n    versionStamp: BUILD_VERSION\n    member: "+tc.member+"\n"), 1)
			writeCatalogFile(t, filepath.Join(root, "nvke/nvkectl/contract.yaml"), raw)
			prepared, err := Prepare(t.Context(), root, []string{"nvke/nvkectl/contract"}, "local", nil)
			if err != nil {
				t.Fatal(err)
			}
			build, planned, opened := fixtureBuild(), []BuildRequest{}, []string{}
			p := &build.preview.Outputs[0].Producers[0]
			// The Run attributes the executable under its component's name.
			p.Component, p.VersionStamps = "nvke-tools", map[string]string{"BUILD_VERSION": "v2.0.0"}
			p.Members = []provenance.Member{{Name: "nvke-tools"}}
			build.executeErr = e.New(e.CodeBuildFailed, "stop after admission")
			_, err = prepared.build(t.Context(), fixtureBuildRequest(), planner(build, &planned), opener(fixtureRun(), &opened))
			if tc.code == "" {
				// Admitted: the build ran.
				catalogCode(t, err, e.CodeBuildFailed)
				return
			}
			catalogCode(t, err, tc.code)
			if build.executed != 0 {
				t.Fatalf("refused member was built: executed=%d", build.executed)
			}
		})
	}
}
