// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package validation

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/lifecycle"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/testinput"
)

var (
	fixtureSubject      = "sha256:" + strings.Repeat("a", 64)
	fixtureBuildDigest  = "sha256:" + strings.Repeat("b", 64)
	fixtureImage        = "golang@sha256:" + strings.Repeat("c", 64)
	fixtureContent      = "sha256:" + strings.Repeat("e", 64)
	fixtureOutputDigest = "sha256:" + strings.Repeat("f", 64)
)

// fakeRun stands in for a captured completed Run's test inputs; lifecycle owns
// the real capture checks and the record's projection.
type fakeRun struct {
	record    testinput.Record
	recordErr error
	closes    int
	closeErr  error
	onClose   func()
	// payload is the executable member streamed to the executor, unless
	// payloads holds one for the member.
	payload    []byte
	payloads   map[string][]byte
	memberErr  error
	members    []string
	operations int
	// afterOperation is the held Run's recheck result after an operation.
	afterOperation error
	// archive is the image archive written for an image output; archives
	// records each request, and archiveManifest overrides the manifest digest.
	archive         []byte
	archives        []string
	archiveManifest string
	archiveDigest   string
	archiveErr      error
}

func (r *fakeRun) Record() (testinput.Record, error) { return r.record, r.recordErr }
func (r *fakeRun) Close() error {
	r.closes++
	if r.onClose != nil {
		r.onClose()
	}
	return r.closeErr
}

// output returns the record's named output for a test to change.
func (r *fakeRun) output(name string) *testinput.Output {
	for i := range r.record.Outputs {
		if r.record.Outputs[i].Name == name {
			return &r.record.Outputs[i]
		}
	}
	panic("no output " + name)
}

// producer returns the named output's producer of component for a test to change.
func (r *fakeRun) producer(output, component string) *testinput.Producer {
	out := r.output(output)
	for i := range out.Producers {
		if out.Producers[i].Component == component {
			return &out.Producers[i]
		}
	}
	panic("no producer " + output + "/" + component)
}

func fixtureProducer() testinput.Producer {
	return testinput.Producer{Component: "nvkectl", SubjectDigest: fixtureSubject, ExecutableMember: true,
		Source:         &testinput.Revision{Repository: "https://github.com/dsx-ai-factory/nvke", Commit: strings.Repeat("1", 40), Tree: strings.Repeat("2", 40)},
		ToolchainImage: fixtureImage, ToolchainLocal: true, VersionStamps: map[string]string{"NVKECTL_VERSION": "v1.2.3"}}
}

func fixtureOutput() testinput.Output {
	return testinput.Output{Name: "nvkectl", Format: lifecycle.OutputExecutable, Platform: "linux/arm64", BuildDigest: fixtureBuildDigest,
		Digest: fixtureOutputDigest, Producers: []testinput.Producer{fixtureProducer()}}
}

func fixtureRun() *fakeRun {
	return &fakeRun{record: testinput.Record{SchemaVersion: testinput.SchemaVersion,
		Source:  testinput.Source{Kind: testinput.SourceRun, Attempt: "build-001", PlanDigest: "sha256:" + strings.Repeat("d", 64), ContentSubject: fixtureContent},
		Outputs: []testinput.Output{fixtureOutput()}}}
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

func opener(run *fakeRun, opened *[]string) func(context.Context, string) (testinput.Inputs, error) {
	return func(_ context.Context, attempt string) (testinput.Inputs, error) {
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
	if identity := bound.Run(); identity.Attempt != "build-001" || identity.PlanDigest != run.record.Source.PlanDigest {
		t.Fatalf("run identity: %+v", identity)
	}
	suites := bound.Suites()
	if len(suites) != 2 || suites[0].ID != "nvke/nvkectl/contract" || suites[1].ID != "nvke/nvkectl/cli" {
		t.Fatalf("bound suites changed order: %+v", suites)
	}
	for _, suite := range suites {
		input := suite.Inputs["executable"]
		if input != (BoundInput{Output: "nvkectl", Component: "nvkectl", Format: "executable", Platform: "linux/arm64",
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

// A role's version is the value of exactly the stamp its registration names.
func TestBindReadsTheNamedVersionStamp(t *testing.T) {
	root := registrationFixture(t)
	writeCatalogFile(t, filepath.Join(root, "nvke/nvkectl/contract.yaml"),
		bytes.Replace(shippedContract(t), []byte("versionStamp: NVKECTL_VERSION"), []byte("versionStamp: BUILD_VERSION"), 1))
	p, err := Prepare(t.Context(), root, []string{"nvke/nvkectl/contract"}, "local", nil)
	if err != nil {
		t.Fatal(err)
	}
	run, opened := fixtureRun(), []string{}
	run.producer("nvkectl", "nvkectl").VersionStamps = map[string]string{"NVKECTL_VERSION": "v1.2.3", "BUILD_VERSION": "v9.9.9"}
	bound, err := p.bind(t.Context(), ".nvkr/runs/build-001", opener(run, &opened))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bound.Close() })
	if version := bound.Suites()[0].Inputs["executable"].Version; version != "v9.9.9" {
		t.Fatalf("version %q, want the BUILD_VERSION stamp", version)
	}
}

// A stamp's length is limited only where the launch uses it: a registration
// that names a stamp without reading the version binds a long one unchanged.
func TestBindKeepsALongStampTheLaunchDoesNotUse(t *testing.T) {
	root := registrationFixture(t)
	writeCatalogFile(t, filepath.Join(root, "nvke/nvkectl/contract.yaml"),
		bytes.Replace(shippedContract(t), []byte("NVKECTL_ARTIFACT_VERSION: ${inputs.executable.version}"), []byte("NVKECTL_ARTIFACT_VERSION: unused"), 1))
	p, err := Prepare(t.Context(), root, []string{"nvke/nvkectl/contract"}, "local", nil)
	if err != nil {
		t.Fatal(err)
	}
	long := strings.Repeat("v", maxLaunchStringBytes+1)
	run, opened := fixtureRun(), []string{}
	run.producer("nvkectl", "nvkectl").VersionStamps = map[string]string{"NVKECTL_VERSION": long}
	bound, err := p.bind(t.Context(), ".nvkr/runs/build-001", opener(run, &opened))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bound.Close() })
	if version := bound.Suites()[0].Inputs["executable"].Version; version != long {
		t.Fatalf("version of %d bytes, want the full stamp", len(version))
	}
}

// An index is refused for what it is, not as an undeclared platform.
func TestBindNamesAMultiPlatformOutput(t *testing.T) {
	p := preparedFixture(t)
	run, opened := fixtureRun(), []string{}
	run.output("nvkectl").Platform, run.output("nvkectl").MultiPlatform = "", true
	_, err := p.bind(t.Context(), ".nvkr/runs/build-001", opener(run, &opened))
	catalogMessage(t, err, e.CodeEngineCapability, `output "nvkectl" is a multi-platform index`)
}

func TestBindRefusesIncompatibleRuns(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*fakeRun)
		code   e.Code
	}{
		{"missing-output", func(r *fakeRun) { r.record.Outputs[0].Name = "other" }, e.CodeVerifyFailed},
		{"ambiguous-output", func(r *fakeRun) { r.record.Outputs = append(r.record.Outputs, fixtureOutput()) }, e.CodeVerifyFailed},
		{"wrong-format", func(r *fakeRun) { r.output("nvkectl").Format = lifecycle.OutputOCI }, e.CodeEngineCapability},
		{"excluded-platform", func(r *fakeRun) { r.output("nvkectl").Platform = "darwin/arm64" }, e.CodeEngineCapability},
		{"multi-platform", func(r *fakeRun) { r.output("nvkectl").Platform, r.output("nvkectl").MultiPlatform = "", true }, e.CodeEngineCapability},
		// The Run has the output, but not the declared component's producer.
		{"missing-component", func(r *fakeRun) { r.producer("nvkectl", "nvkectl").Component = "kubectl" }, e.CodeVerifyFailed},
		{"ambiguous-component", func(r *fakeRun) {
			r.output("nvkectl").Producers = append(r.output("nvkectl").Producers, fixtureProducer())
		}, e.CodeVerifyFailed},
		{"record-refused", func(r *fakeRun) {
			r.recordErr = e.New(e.CodePipelineDrift, "stored test inputs differ from the replayed local Run")
		}, e.CodePipelineDrift},
		{"record-closed", func(r *fakeRun) { r.recordErr = e.New(e.CodeGateUnmet, "local test inputs are closed") }, e.CodeGateUnmet},
		// A planned record names no checked bytes.
		{"planned-record", func(r *fakeRun) { r.record.Source.ContentSubject = "" }, e.CodeVerifyFailed},
		// The shipped suites pass the version in their environment; a launch cannot carry this one.
		{"version-too-long", func(r *fakeRun) {
			r.producer("nvkectl", "nvkectl").VersionStamps = map[string]string{"NVKECTL_VERSION": strings.Repeat("v", maxLaunchStringBytes)}
		}, e.CodeEngineCapability},
		// Length is the launch's limit, whatever the stamp's length.
		{"version-over-string-limit", func(r *fakeRun) {
			r.producer("nvkectl", "nvkectl").VersionStamps = map[string]string{"NVKECTL_VERSION": strings.Repeat("v", maxLaunchStringBytes+1)}
		}, e.CodeEngineCapability},
		// The roles a registration derives facts from must have them.
		{"test-origin-not-from-source", func(r *fakeRun) { r.producer("nvkectl", "nvkectl").Source = nil }, e.CodeEngineCapability},
		{"image-without-toolchain", func(r *fakeRun) { r.producer("nvkectl", "nvkectl").ToolchainImage = "" }, e.CodeEngineCapability},
		{"image-toolchain-not-admitted", func(r *fakeRun) { r.producer("nvkectl", "nvkectl").ToolchainLocal = false }, e.CodeEngineCapability},
		{"member-not-executable", func(r *fakeRun) { r.producer("nvkectl", "nvkectl").ExecutableMember = false }, e.CodeEngineCapability},
		// The registration names the stamp its version is read from.
		{"version-stamp-missing", func(r *fakeRun) {
			r.producer("nvkectl", "nvkectl").VersionStamps = map[string]string{"NKECTL_VERSION": "v1.2.3"}
		}, e.CodeVerifyFailed},
		// A stamp the Run renders blank or unprintable is a catalog defect, not a mismatch.
		{"version-stamp-empty", func(r *fakeRun) {
			r.producer("nvkectl", "nvkectl").VersionStamps = map[string]string{"NVKECTL_VERSION": ""}
		}, e.CodeInvalidCatalog},
		{"version-stamp-blank", func(r *fakeRun) {
			r.producer("nvkectl", "nvkectl").VersionStamps = map[string]string{"NVKECTL_VERSION": " \t"}
		}, e.CodeInvalidCatalog},
		{"version-stamp-unprintable", func(r *fakeRun) {
			r.producer("nvkectl", "nvkectl").VersionStamps = map[string]string{"NVKECTL_VERSION": "v1\nv2"}
		}, e.CodeInvalidCatalog},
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
	failed := func(context.Context, string) (testinput.Inputs, error) {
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
		producer := &output.Producers[0]
		producer.Source = &testinput.Revision{Repository: "https://example.invalid/" + name, Commit: strings.Repeat(string(rune('3'+i)), 40),
			Tree: strings.Repeat(string(rune('5'+i)), 40)}
		producer.ToolchainImage = name + "@sha256:" + strings.Repeat("7", 64)
		run.record.Outputs = append(run.record.Outputs, output)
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

// Two roles can take different members of one bundle: each binds its own
// component's subject, producer and version, and stages its own member.
func TestBindAndStageMembersOfOneBundle(t *testing.T) {
	root := registrationFixture(t)
	raw := bytes.Replace(shippedContract(t), []byte("inputs:\n"), []byte("inputs:\n"+
		"  helm: {output: operator-tools, component: helm, format: executable, versionStamp: HELM_VERSION}\n"+
		"  kubectl: {output: operator-tools, component: kubectl, format: executable, versionStamp: KUBECTL_VERSION}\n"), 1)
	raw = bytes.Replace(raw, []byte("environment:\n"), []byte("environment:\n"+
		"  HELM: ${inputs.helm.path}\n  HELM_V: ${inputs.helm.version}\n  KUBECTL: ${inputs.kubectl.path}\n  KUBECTL_V: ${inputs.kubectl.version}\n"), 1)
	writeCatalogFile(t, filepath.Join(root, "nvke/nvkectl/contract.yaml"), raw)
	prepared, err := Prepare(t.Context(), root, []string{"nvke/nvkectl/contract"}, "local", nil)
	if err != nil {
		t.Fatal(err)
	}

	run, opened := fixtureRun(), []string{}
	run.payload = fixturePayload
	run.producer("nvkectl", "nvkectl").SubjectDigest = payloadDigest(fixturePayload)
	run.payloads = map[string][]byte{"helm": []byte("helm payload"), "kubectl": []byte("kubectl payload")}
	tools := fixtureOutput()
	tools.Name, tools.Producers = "operator-tools", nil
	for _, component := range []string{"helm", "kubectl"} {
		producer := fixtureProducer()
		producer.Component, producer.SubjectDigest = component, payloadDigest(run.payloads[component])
		producer.VersionStamps = map[string]string{strings.ToUpper(component) + "_VERSION": "v-" + component}
		tools.Producers = append(tools.Producers, producer)
	}
	run.record.Outputs = append(run.record.Outputs, tools)

	bound, err := prepared.bind(t.Context(), ".nvkr/runs/build-001", opener(run, &opened))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bound.Close() })
	suite := bound.Suites()[0]
	for _, component := range []string{"helm", "kubectl"} {
		input := suite.Inputs[component]
		if input.Output != "operator-tools" || input.Component != component || input.Digest != payloadDigest(run.payloads[component]) ||
			input.Version != "v-"+component {
			t.Fatalf("role %s bound %+v", component, input)
		}
	}

	fake := &fakeExecutor{t: t}
	staged := map[string]string{}
	fake.during = func(command pipeline.IsolatedCommand) {
		if !command.Offline {
			return
		}
		for _, input := range command.Inputs {
			raw, err := os.ReadFile(input.Source)
			if err != nil {
				t.Error(err)
			}
			staged[input.Target] = string(raw)
		}
		for name, want := range map[string]string{"HELM_V": "v-helm", "KUBECTL_V": "v-kubectl",
			"HELM": "/inputs/helm/operator-tools", "KUBECTL": "/inputs/kubectl/operator-tools"} {
			if got, _ := environmentValue(command.Environment, name); got != want {
				t.Errorf("%s = %q, want %q", name, got, want)
			}
		}
	}
	if _, err := bound.execute(t.Context(), suite.ID, ExecuteOptions{WorkspaceRoot: t.TempDir(), Stdout: io.Discard}, fake.executor()); err != nil {
		t.Fatal(err)
	}
	if staged["/inputs/helm/operator-tools"] != "helm payload" || staged["/inputs/kubectl/operator-tools"] != "kubectl payload" {
		t.Fatalf("members not staged per role: %v", staged)
	}
	slices.Sort(run.members)
	if want := []string{"nvkectl nvkectl linux/arm64", "operator-tools helm linux/arm64", "operator-tools kubectl linux/arm64"}; !slices.Equal(run.members, want) {
		t.Fatalf("members streamed %v, want %v", run.members, want)
	}
}

// Only the image role's toolchain is launched, so a payload role built in a
// toolchain the Run's environment does not admit still binds.
func TestBindIgnoresPayloadRoleToolchainAccess(t *testing.T) {
	run, opened := multiRoleRun(), []string{}
	run.producer("nvkectl-tools", "nvkectl").ToolchainLocal = false
	run.producer("nvkectl-source", "nvkectl").ToolchainLocal = false
	bound, err := multiRolePrepared(t).bind(t.Context(), ".nvkr/runs/build-001", opener(run, &opened))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bound.Close() })
	if bound.Suites()[0].Image != fixtureImage {
		t.Fatalf("image not from the image role: %s", bound.Suites()[0].Image)
	}
}

// An image role whose toolchain is not admitted is refused naming the image
// and the access rule's reason, since a root and a reader need different fixes.
func TestBindNamesTheUnadmittedToolchain(t *testing.T) {
	run, opened := fixtureRun(), []string{}
	run.producer("nvkectl", "nvkectl").ToolchainLocal = false
	run.producer("nvkectl", "nvkectl").ToolchainRefusal = "execution image has no declared toolchainAccess root"
	_, err := preparedFixture(t).bind(t.Context(), ".nvkr/runs/build-001", opener(run, &opened))
	catalogMessage(t, err, e.CodeEngineCapability, fixtureImage+`" is not admitted for local use: execution image has no declared toolchainAccess root`)
}

func TestBindRefusesInputsOnDifferentPlatforms(t *testing.T) {
	run, opened := multiRoleRun(), []string{}
	run.output("nvkectl-source").Platform = "linux/amd64"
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
