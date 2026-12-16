// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package validation

import (
	"bytes"
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/lifecycle"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/testinput"
)

// fakeProvider stands in for lifecycle's local test input provider: it
// admits the planned record before building, then returns the completed Run.
type fakeProvider struct {
	planned    testinput.Record
	run        *fakeRun
	compileErr error
	captureErr error
	executeErr error
	requests   []testinput.BuildRequest
	executed   int
}

func (b *fakeProvider) Open(context.Context, string) (testinput.Inputs, error) {
	return nil, e.New(e.CodeUsage, "build-first opens only the Run it builds")
}

func (b *fakeProvider) Build(_ context.Context, request testinput.BuildRequest, admit func(testinput.Record) error) (testinput.Inputs, error) {
	b.requests = append(b.requests, request)
	if b.compileErr != nil {
		return nil, b.compileErr
	}
	if b.captureErr != nil {
		return nil, b.captureErr
	}
	if err := admit(b.planned); err != nil {
		return nil, err
	}
	b.executed++
	if b.executeErr != nil {
		return nil, b.executeErr
	}
	return b.run, nil
}

// output returns the planned record's named output for a test to change.
func (b *fakeProvider) output(name string) *testinput.Output {
	planned := &fakeRun{record: b.planned}
	out := planned.output(name)
	return out
}

// producer returns the planned record's producer for a test to change.
func (b *fakeProvider) producer(output, component string) *testinput.Producer {
	planned := &fakeRun{record: b.planned}
	return planned.producer(output, component)
}

// plannedRecord is run's record before it was built: no observations.
func plannedRecord(run *fakeRun) testinput.Record {
	record := run.record
	record.Source.ContentSubject = ""
	record.Outputs = nil
	for _, out := range run.record.Outputs {
		out.Digest = ""
		out.Children = append([]testinput.Child(nil), out.Children...)
		for i := range out.Children {
			out.Children[i].Digest = ""
		}
		out.Producers = append([]testinput.Producer(nil), out.Producers...)
		for i := range out.Producers {
			out.Producers[i].SubjectDigest = ""
			out.Producers[i].VersionStamps = maps.Clone(out.Producers[i].VersionStamps)
		}
		record.Outputs = append(record.Outputs, out)
	}
	return record
}

func fixtureBuild() *fakeProvider {
	run := fixtureRun()
	return &fakeProvider{planned: plannedRecord(run), run: run}
}

func fixtureBuildRequest() BuildRequest {
	return BuildRequest{Definition: "inputs/definitions/example.yaml", Environment: "inputs/environments/local.yaml",
		Attempt: "build-001", GeneratorVersion: "test"}
}

func TestBuildThenBindNewRun(t *testing.T) {
	build := fixtureBuild()
	request := fixtureBuildRequest()
	bound, err := preparedFixture(t).build(t.Context(), request, build)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bound.Close() })
	if len(build.requests) != 1 || build.executed != 1 || build.requests[0] != (testinput.BuildRequest{Definition: request.Definition,
		Environment: request.Environment, Attempt: request.Attempt, GeneratorVersion: request.GeneratorVersion}) {
		t.Fatalf("requested %+v, executed %d", build.requests, build.executed)
	}
	// The new attempt is bound through the same path as an existing Run.
	suites := bound.Suites()
	if len(suites) != 2 || suites[0].Inputs["executable"].Digest != fixtureSubject || suites[1].Image != fixtureImage {
		t.Fatalf("unexpected binding: %+v", suites)
	}
}

func TestBuildRefusedBeforeBuilding(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*fakeProvider)
		code   e.Code
	}{
		{"output-not-in-plan", func(b *fakeProvider) { b.planned.Outputs[0].Name = "other" }, e.CodeUsage},
		{"platform-not-declared", func(b *fakeProvider) { b.output("nvkectl").Platform = "linux/riscv64" }, e.CodeEngineCapability},
		// The planned output must be built from the declared component, not a variant of it.
		{"producer-component-differs", func(b *fakeProvider) { b.producer("nvkectl", "nvkectl").Component = "other" }, e.CodeEngineCapability},
		{"producer-component-variant", func(b *fakeProvider) { b.producer("nvkectl", "nvkectl").Component = "nvkectl-local-site" }, e.CodeEngineCapability},
		// Role requirements and the named version stamp are checked from the planned record before building.
		{"test-origin-not-from-source", func(b *fakeProvider) { b.producer("nvkectl", "nvkectl").Source = nil }, e.CodeEngineCapability},
		{"image-without-toolchain", func(b *fakeProvider) { b.producer("nvkectl", "nvkectl").ToolchainImage = "" }, e.CodeEngineCapability},
		{"image-toolchain-not-admitted", func(b *fakeProvider) { b.producer("nvkectl", "nvkectl").ToolchainLocal = false }, e.CodeEngineCapability},
		{"producer-format-differs", func(b *fakeProvider) { b.output("nvkectl").Format = "oci" }, e.CodeEngineCapability},
		{"version-stamp-missing", func(b *fakeProvider) { b.producer("nvkectl", "nvkectl").VersionStamps = nil }, e.CodeVerifyFailed},
		{"version-stamp-blank", func(b *fakeProvider) {
			b.producer("nvkectl", "nvkectl").VersionStamps = map[string]string{"NVKECTL_VERSION": "  "}
		}, e.CodeInvalidCatalog},
		// An executable output can package non-executable members, such as runtime assets.
		{"member-not-executable", func(b *fakeProvider) { b.producer("nvkectl", "nvkectl").ExecutableMember = false }, e.CodeEngineCapability},
		// The planned version is the bound one, so a launch it cannot fit is refused before building.
		{"version-too-long", func(b *fakeProvider) {
			b.producer("nvkectl", "nvkectl").VersionStamps = map[string]string{"NVKECTL_VERSION": strings.Repeat("v", maxLaunchStringBytes)}
		}, e.CodeEngineCapability},
		// Capture cannot bind a composite Definition's Run, so it is refused before building.
		{"capture-refused", func(b *fakeProvider) { b.captureErr = e.New(e.CodeEngineCapability, "composite") }, e.CodeEngineCapability},
	} {
		t.Run(tc.name, func(t *testing.T) {
			build := fixtureBuild()
			tc.mutate(build)
			bound, err := preparedFixture(t).build(t.Context(), fixtureBuildRequest(), build)
			catalogCode(t, err, tc.code)
			if bound != nil || build.executed != 0 || build.run.closes != 0 {
				t.Fatalf("refusal built or bound: executed=%d closes=%d", build.executed, build.run.closes)
			}
		})
	}
	// A compilation failure is returned unchanged; nothing is built.
	build := fixtureBuild()
	build.compileErr = e.New(e.CodeInvalidCatalog, "invalid Definition")
	_, err := preparedFixture(t).build(t.Context(), fixtureBuildRequest(), build)
	catalogCode(t, err, e.CodeInvalidCatalog)
	if build.executed != 0 {
		t.Fatal("compilation failure built a Run")
	}
}

func TestBuildFailureStartsNoBinding(t *testing.T) {
	build := fixtureBuild()
	build.executeErr = e.New(e.CodeBuildFailed, "producer failed")
	bound, err := preparedFixture(t).build(t.Context(), fixtureBuildRequest(), build)
	catalogCode(t, err, e.CodeBuildFailed)
	if bound != nil || build.executed != 1 || build.run.closes != 0 {
		t.Fatalf("failed build was bound: executed=%d", build.executed)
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
			build := fixtureBuild()
			bound, err := tc.prepared.build(tc.ctx, tc.request, build)
			catalogCode(t, err, tc.code)
			if bound != nil || len(build.requests) != 0 || build.executed != 0 {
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
	t.Chdir("../../..")
	attempts := t.TempDir()
	request := BuildRequest{Definition: "docs/examples/nvke-tutorial/definition-amd64.yaml",
		Environment: "docs/examples/nvke-tutorial/environment-local-amd64.yaml", Attempt: "plan-check",
		AttemptsRoot: attempts, GeneratorVersion: "test"}
	bound, err := prepared.Build(t.Context(), request)
	catalogCode(t, err, e.CodeUsage)
	if bound != nil {
		t.Fatal("refused build was bound")
	}
	if _, statErr := os.Stat(filepath.Join(attempts, "plan-check")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("refused build created its attempt: %v", statErr)
	}
}

// A completed build is kept when binding refuses it, and the error names it.
func TestBuildKeepsUnboundAttempt(t *testing.T) {
	build := fixtureBuild()
	build.run.record.Outputs[0].Name = "other"
	bound, err := preparedFixture(t).build(t.Context(), fixtureBuildRequest(), build)
	catalogCode(t, err, e.CodeVerifyFailed)
	if bound != nil || build.executed != 1 || build.run.closes != 1 || !strings.Contains(err.Error(), ".nvkr/runs/build-001") {
		t.Fatalf("unbound attempt was not named or kept open: closes=%d %v", build.run.closes, err)
	}
}

// Build binds only the Run it completed.
func TestBuildRefusesADifferentRun(t *testing.T) {
	build := fixtureBuild()
	build.run.record.Source.Attempt = "build-002"
	bound, err := preparedFixture(t).build(t.Context(), fixtureBuildRequest(), build)
	catalogCode(t, err, e.CodeVerifyFailed)
	if bound != nil || build.run.closes != 1 {
		t.Fatalf("different Run was bound or kept open: closes=%d", build.run.closes)
	}
}

// Inputs of one suite must be planned for one platform, as binding requires,
// so a mixed-platform suite is refused before anything is built.
func TestBuildRefusesMixedPlatformsBeforeBuilding(t *testing.T) {
	run := multiRoleRun()
	build := &fakeProvider{planned: plannedRecord(run), run: run}
	build.output("nvkectl-source").Platform = "linux/amd64"
	bound, err := multiRolePrepared(t).build(t.Context(), fixtureBuildRequest(), build)
	catalogCode(t, err, e.CodeEngineCapability)
	if bound != nil || build.executed != 0 {
		t.Fatalf("mixed-platform suite was built: executed=%d", build.executed)
	}
}

// The shipped registrations, with their named version stamps, are admitted
// against a record projected from a real Plan, and refused, naming the image
// and the access rule's reason, when its Environment admits no toolchain.
func TestShippedRegistrationsAdmitARealPlannedRecord(t *testing.T) {
	repository, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	prepared, err := Prepare(t.Context(), shippedRegistrations, []string{"nvke/nvkectl"}, "local", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, environment string
		admitted          bool
	}{
		{"admitted", "docs/examples/nvke-tutorial/environment-local-amd64.yaml", true},
		// A maintained local Environment that declares no toolchainAccess.
		{"no-toolchain-access", "docs/examples/nvke-deploy/environment-local.yaml", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run, err := lifecycle.PrepareCapturedFiles(t.Context(), repository, "docs/examples/nvke-tutorial/definition-amd64.yaml",
				tc.environment, "test", "shipped-suites")
			if err != nil {
				t.Fatal(err)
			}
			record, err := run.TestInputs()
			if err != nil {
				t.Fatal(err)
			}
			err = prepared.admitPlanned(record)
			if tc.admitted {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			catalogMessage(t, err, e.CodeEngineCapability, "has no declared toolchainAccess root")
			catalogMessage(t, err, e.CodeEngineCapability, `toolchain "golang:`)
		})
	}
}
