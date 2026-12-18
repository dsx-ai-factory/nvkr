// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package validation

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/lifecycle"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/provenance"
)

var (
	fixtureSubject      = "sha256:" + strings.Repeat("a", 64)
	fixtureBuildDigest  = "sha256:" + strings.Repeat("b", 64)
	fixtureImage        = "golang@sha256:" + strings.Repeat("c", 64)
	fixtureContent      = "sha256:" + strings.Repeat("e", 64)
	fixtureOutputDigest = "sha256:" + strings.Repeat("f", 64)
)

// fakeRun stands in for a captured completed Run; lifecycle owns the real capture checks.
type fakeRun struct {
	description    lifecycle.LocalDiagnosticDescription
	descriptionErr error
	provenance     provenance.Description
	provenanceErr  error
	closes         int
	closeErr       error
	onClose        func()
	// payload is the executable member streamed to the executor.
	payload   []byte
	memberErr error
	members   []string
	// archive is the image archive written for an image input, archived records
	// each archive written, and manifests maps output and platform to the
	// manifest digest the archive holds.
	archive    []byte
	archived   []string
	manifests  map[string]string
	archiveErr error
	// reportedArchive, if set, is the archive digest the writer reports
	// instead of the digest of what it wrote.
	reportedArchive string
	operations      int
	// afterOperation is the held Run's recheck result after an operation.
	afterOperation error
}

func (r *fakeRun) Description() (lifecycle.LocalDiagnosticDescription, error) {
	return r.description, r.descriptionErr
}
func (r *fakeRun) Provenance() (provenance.Description, error) {
	return r.provenance, r.provenanceErr
}
func (r *fakeRun) Close() error {
	r.closes++
	if r.onClose != nil {
		r.onClose()
	}
	return r.closeErr
}

func fixtureOutput() delivery.PublicationOutput {
	return delivery.PublicationOutput{
		Output: delivery.Output{Name: "nvkectl", Kind: lifecycle.OutputExecutable, Digest: fixtureOutputDigest, OS: "linux", Arch: "arm64",
			BuildDigest: fixtureBuildDigest, Components: []string{"nvkectl"}},
		BuildSubjects: []delivery.BuildSubject{{Component: "nvkectl", Digest: fixtureSubject}},
	}
}

// fixtureProvenanceOutput describes fixtureOutput as lifecycle's provenance
// handle does: one source-built nvkectl producer with its stamp, toolchain
// image and attributed executable member.
func fixtureProvenanceOutput() provenance.Output {
	return provenance.Output{Name: "nvkectl", Format: lifecycle.OutputExecutable, BuildDigest: fixtureBuildDigest,
		Digest: fixtureOutputDigest, Platform: "linux/arm64", Producers: []provenance.Producer{{
			Component: "nvkectl",
			Source: &provenance.Revision{Repository: "https://github.com/dsx-ai-factory/nvke",
				Commit: strings.Repeat("1", 40), Tree: strings.Repeat("2", 40)},
			VersionStamps:  map[string]string{"NVKECTL_VERSION": "v1.2.3"},
			ToolchainImage: fixtureImage,
			Members:        []provenance.Member{{Name: "nvkectl", Digest: fixtureSubject}},
		}}}
}

func fixtureRun() *fakeRun {
	description := lifecycle.LocalDiagnosticDescription{Attempt: "build-001", PlanDigest: "sha256:" + strings.Repeat("d", 64), ContentSubject: fixtureContent,
		Outputs: []delivery.PublicationOutput{fixtureOutput()}}
	return &fakeRun{description: description,
		provenance: provenance.Description{SchemaVersion: provenance.DescriptionSchemaVersion, Attempt: description.Attempt,
			PlanDigest: description.PlanDigest, ContentSubject: description.ContentSubject,
			Outputs: []provenance.Output{fixtureProvenanceOutput()}}}
}

// A bound suite keeps its parameter values, detached from callers.
func TestBindKeepsDetachedParameterValues(t *testing.T) {
	p, err := Prepare(t.Context(), parameterFixture(t), []string{"nvke/nvkectl/cli"}, "local", nil)
	if err != nil {
		t.Fatal(err)
	}
	var opened []string
	bound, err := p.bind(t.Context(), "build-001", opener(fixtureRun(), &opened))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bound.Close() })
	bound.Suites()[0].ParameterValues["stage"] = "changed"
	if got := bound.Suites()[0].ParameterValues; !reflect.DeepEqual(got, map[string]string{"stage": "quick"}) {
		t.Fatalf("bound parameter values %v", got)
	}
}

func preparedFixture(t *testing.T) *PreparedValidation {
	t.Helper()
	p, err := Prepare(t.Context(), registrationFixture(t), []string{"nvke/nvkectl/contract", "nvke/nvkectl/cli"}, "local", nil)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func opener(run *fakeRun, opened *[]string) func(context.Context, string) (completedRun, error) {
	return func(_ context.Context, attempt string) (completedRun, error) {
		*opened = append(*opened, attempt)
		return run, nil
	}
}

func TestBindExistingRun(t *testing.T) {
	run, opened := fixtureRun(), []string{}
	bound, err := preparedFixture(t).bind(t.Context(), ".nvkr/runs/build-001", opener(run, &opened))
	if err != nil {
		t.Fatal(err)
	}
	if len(opened) != 1 || opened[0] != ".nvkr/runs/build-001" {
		t.Fatal(opened)
	}
	if identity := bound.Run(); identity.Attempt != "build-001" || identity.PlanDigest != run.description.PlanDigest {
		t.Fatalf("run identity: %+v", identity)
	}
	suites := bound.Suites()
	if len(suites) != 2 || suites[0].ID != "nvke/nvkectl/contract" || suites[1].ID != "nvke/nvkectl/cli" {
		t.Fatalf("bound suites changed order: %+v", suites)
	}
	for _, suite := range suites {
		input := suite.Inputs["executable"]
		if input != (BoundInput{Output: "nvkectl", Component: "nvkectl", Format: "executable", Platform: "linux/arm64", Member: "nvkectl",
			Digest: fixtureSubject, OutputDigest: fixtureOutputDigest,
			BuildDigest: fixtureBuildDigest, Version: "v1.2.3"}) {
			t.Fatalf("unexpected binding: %+v", input)
		}
		if suite.TestOrigin != (TestOrigin{Repository: "https://github.com/dsx-ai-factory/nvke", Commit: strings.Repeat("1", 40), Tree: strings.Repeat("2", 40)}) ||
			suite.Image != fixtureImage || suite.Platform != "linux/arm64" || suite.DocumentSHA256 == "" {
			t.Fatalf("unexpected resolution: %+v", suite)
		}
	}
	suites[0].Inputs["executable"] = BoundInput{Output: "poison"}
	if bound.Suites()[0].Inputs["executable"].Output != "nvkectl" {
		t.Fatal("caller mutated bound validation")
	}
	if err := bound.Close(); err != nil || run.closes != 1 {
		t.Fatalf("close: %v, %d", err, run.closes)
	}
	if err := bound.Close(); err != nil || run.closes != 1 {
		t.Fatal("close is not idempotent")
	}
}

func TestBindRefusesIncompatibleRuns(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*fakeRun)
		code   e.Code
	}{
		{"missing-output", func(r *fakeRun) { r.description.Outputs[0].Name = "other" }, e.CodeVerifyFailed},
		{"ambiguous-output", func(r *fakeRun) { r.description.Outputs = append(r.description.Outputs, fixtureOutput()) }, e.CodeVerifyFailed},
		{"wrong-format", func(r *fakeRun) { r.description.Outputs[0].Kind = lifecycle.OutputOCI }, e.CodeEngineCapability},
		// The checked Run must hold the platform its provenance selected.
		{"description-platform-differs", func(r *fakeRun) { r.description.Outputs[0].OS = "darwin" }, e.CodeVerifyFailed},
		{"excluded-platform", func(r *fakeRun) { r.provenance.Outputs[0].Platform = "darwin/arm64" }, e.CodeEngineCapability},
		{"missing-component", func(r *fakeRun) { r.description.Outputs[0].BuildSubjects[0].Component = "kubectl" }, e.CodeVerifyFailed},
		{"ambiguous-component", func(r *fakeRun) {
			r.description.Outputs[0].BuildSubjects = append(r.description.Outputs[0].BuildSubjects, delivery.BuildSubject{Component: "nvkectl", Digest: fixtureBuildDigest})
		}, e.CodeVerifyFailed},
		{"stamp-missing", func(r *fakeRun) { r.provenance.Outputs[0].Producers[0].VersionStamps = nil }, e.CodeInvalidCatalog},
		// The Run has the output, but its provenance does not describe it.
		{"provenance-output-missing", func(r *fakeRun) { r.provenance.Outputs[0].Name = "other" }, e.CodeProvenanceMissing},
		{"provenance-other-run", func(r *fakeRun) { r.provenance.Attempt = "build-002" }, e.CodeVerifyFailed},
		{"provenance-build-differs", func(r *fakeRun) { r.provenance.Outputs[0].BuildDigest = fixtureSubject }, e.CodeVerifyFailed},
		{"provenance-digest-differs", func(r *fakeRun) { r.provenance.Outputs[0].Digest = fixtureSubject }, e.CodeVerifyFailed},
		// The shipped suites pass the version in their environment; a launch cannot carry this one.
		{"version-too-long", func(r *fakeRun) {
			r.provenance.Outputs[0].Producers[0].VersionStamps["NVKECTL_VERSION"] = strings.Repeat("v", maxLaunchStringBytes)
		}, e.CodeEngineCapability},
		{"provenance-other-plan", func(r *fakeRun) { r.provenance.PlanDigest = fixtureBuildDigest }, e.CodeVerifyFailed},
		{"provenance-other-content", func(r *fakeRun) { r.provenance.ContentSubject = fixtureBuildDigest }, e.CodeVerifyFailed},
		// The historical record keeps no acquisition fact: an acquired CLI reads back without a source.
		{"provenance-acquired", func(r *fakeRun) { r.provenance.Outputs[0].Producers[0].Source = nil }, e.CodeEngineCapability},
		{"provenance-platform-differs", func(r *fakeRun) { r.provenance.Outputs[0].Platform = "linux/amd64" }, e.CodeVerifyFailed},
		// Members come from observation; the staged one must be attributed and match the build subject.
		{"member-missing", func(r *fakeRun) { r.provenance.Outputs[0].Producers[0].Members = nil }, e.CodeProvenanceMissing},
		{"member-differs", func(r *fakeRun) { r.provenance.Outputs[0].Producers[0].Members[0].Digest = fixtureBuildDigest }, e.CodeVerifyFailed},
		{"executable-index", func(r *fakeRun) {
			out := &r.provenance.Outputs[0]
			out.Children = []provenance.Child{{Platform: out.Platform, BuildDigest: out.BuildDigest, Producers: out.Producers}}
			out.Platform, out.Producers = "", nil
		}, e.CodeEngineCapability},
		{"description-executable-index", func(r *fakeRun) {
			r.description.Outputs[0].ExecutableIndex = &delivery.ExecutableIndexBinding{}
		}, e.CodeVerifyFailed},
		{"provenance-refused", func(r *fakeRun) { r.provenanceErr = e.New(e.CodePipelineDrift, "stored test inputs differ") }, e.CodePipelineDrift},
		{"description-refused", func(r *fakeRun) { r.descriptionErr = e.New(e.CodeGateUnmet, "local diagnostic artifacts are closed") }, e.CodeGateUnmet},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run, opened := fixtureRun(), []string{}
			tc.mutate(run)
			bound, err := preparedFixture(t).bind(t.Context(), ".nvkr/runs/build-001", opener(run, &opened))
			catalogCode(t, err, tc.code)
			if bound != nil || run.closes != 1 {
				t.Fatalf("refusal kept the Run open: bound=%v closes=%d", bound != nil, run.closes)
			}
		})
	}
}

func TestBindAdmissionBeforeOpeningRun(t *testing.T) {
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	for _, tc := range []struct {
		name     string
		prepared *PreparedValidation
		ctx      context.Context
		run      string
		code     e.Code
	}{
		{"nil-prepared", nil, t.Context(), ".nvkr/runs/build-001", e.CodeUsage},
		{"nil-context", preparedFixture(t), nil, ".nvkr/runs/build-001", e.CodeUsage},
		{"canceled", preparedFixture(t), canceled, ".nvkr/runs/build-001", e.CodeTimeout},
		{"empty-run", preparedFixture(t), t.Context(), "", e.CodeUsage},
		{"unsafe-run", preparedFixture(t), t.Context(), " .nvkr/runs/build-001", e.CodeUsage},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run, opened := fixtureRun(), []string{}
			bound, err := tc.prepared.bind(tc.ctx, tc.run, opener(run, &opened))
			catalogCode(t, err, tc.code)
			if bound != nil || len(opened) != 0 {
				t.Fatal("admission refusal opened the Run")
			}
		})
	}
	// An open failure is returned unchanged with nothing to close.
	failed := func(context.Context, string) (completedRun, error) {
		return nil, e.New(e.CodeGateUnmet, "local qualification requires a complete local Run")
	}
	_, err := preparedFixture(t).bind(t.Context(), ".nvkr/runs/build-001", failed)
	catalogCode(t, err, e.CodeGateUnmet)
}

// The production opener reaches the lifecycle owner, which refuses a missing Run.
func TestBindExistingRunUsesLifecycleCapture(t *testing.T) {
	prepared := preparedFixture(t)
	t.Chdir(t.TempDir())
	bound, err := prepared.Bind(t.Context(), ".nvkr/runs/missing")
	if err == nil || bound != nil {
		t.Fatal("missing Run was bound")
	}
	var coded *e.Error
	if !errors.As(err, &coded) {
		t.Fatalf("uncoded refusal: %v", err)
	}
}

// multiRolePrepared selects a suite whose tests come from the source role and
// whose image comes from the executable role; a third role sorts after both.
func multiRolePrepared(t *testing.T) *PreparedValidation {
	t.Helper()
	root := registrationFixture(t)
	raw := bytes.Replace(shippedContract(t), []byte("inputs:\n"), []byte("inputs:\n"+
		"  source:\n    output: nvkectl-source\n    component: nvkectl\n    format: executable\n"+
		"  tools:\n    output: nvkectl-tools\n    component: nvkectl\n    format: executable\n"), 1)
	raw = bytes.Replace(raw, []byte("testOrigin:\n  fromInput: executable"), []byte("testOrigin:\n  fromInput: source"), 1)
	writeCatalogFile(t, filepath.Join(root, "nvke/nvkectl/contract.yaml"), raw)
	p, err := Prepare(t.Context(), root, []string{"nvke/nvkectl/contract"}, "local", nil)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func multiRoleRun() *fakeRun {
	run := fixtureRun()
	for i, name := range []string{"nvkectl-source", "nvkectl-tools"} {
		output := fixtureOutput()
		output.Name = name
		run.description.Outputs = append(run.description.Outputs, output)
		described := fixtureProvenanceOutput()
		described.Name = name
		producer := &described.Producers[0]
		producer.Source = &provenance.Revision{Repository: "https://example.invalid/" + name,
			Commit: strings.Repeat(string(rune('3'+i)), 40), Tree: strings.Repeat(string(rune('5'+i)), 40)}
		producer.ToolchainImage = name + "@sha256:" + strings.Repeat("7", 64)
		run.provenance.Outputs = append(run.provenance.Outputs, described)
	}
	return run
}

func TestBindRoutesTestOriginAndImageToTheirRoles(t *testing.T) {
	run, opened := multiRoleRun(), []string{}
	bound, err := multiRolePrepared(t).bind(t.Context(), ".nvkr/runs/build-001", opener(run, &opened))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bound.Close() })
	suite := bound.Suites()[0]
	if suite.TestOrigin != (TestOrigin{Repository: "https://example.invalid/nvkectl-source", Commit: strings.Repeat("3", 40), Tree: strings.Repeat("5", 40)}) {
		t.Fatalf("test origin did not come from the source role: %+v", suite.TestOrigin)
	}
	if suite.Image != fixtureImage {
		t.Fatalf("image did not come from the executable role: %s", suite.Image)
	}
}

func TestBindRefusesInputsOnDifferentPlatforms(t *testing.T) {
	run, opened := multiRoleRun(), []string{}
	run.description.Outputs[1].Arch = "amd64"
	for i := range run.provenance.Outputs {
		if run.provenance.Outputs[i].Name == "nvkectl-source" {
			run.provenance.Outputs[i].Platform = "linux/amd64"
		}
	}
	bound, err := multiRolePrepared(t).bind(t.Context(), ".nvkr/runs/build-001", opener(run, &opened))
	catalogCode(t, err, e.CodeEngineCapability)
	if bound != nil || run.closes != 1 {
		t.Fatal("mixed-platform suite was bound")
	}
}

func TestBoundValidationZeroValueClose(t *testing.T) {
	var bound BoundValidation
	if err := bound.Close(); err != nil {
		t.Fatal(err)
	}
}
