// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package validation

import (
	"bytes"
	"context"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/lifecycle"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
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
	// producers are the Run's producer record entries, by any key.
	producers map[string]*delivery.OutputProducer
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
}

func (r *fakeRun) Description() (lifecycle.LocalDiagnosticDescription, error) {
	description := r.description
	description.Producers = recordOf(r.producers)
	return description, r.descriptionErr
}

// notLocal describes a producer's toolchain as not admitted for local use.
func notLocal(producer *delivery.OutputProducer) {
	producer.Toolchain.Local, producer.Toolchain.LocalRefusal = false, "execution image has no declared toolchainAccess root"
}

// recordOf returns the producer record of a fake's entries, in key order.
func recordOf(producers map[string]*delivery.OutputProducer) delivery.OutputProducers {
	record := delivery.OutputProducers{APIVersion: delivery.OutputProducersAPIVersion}
	for _, key := range slices.Sorted(maps.Keys(producers)) {
		record.Producers = append(record.Producers, *producers[key])
	}
	return record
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

func fixtureRun() *fakeRun {
	return &fakeRun{
		description: lifecycle.LocalDiagnosticDescription{Attempt: "build-001", PlanDigest: "sha256:" + strings.Repeat("d", 64), ContentSubject: fixtureContent,
			Outputs: []delivery.PublicationOutput{fixtureOutput()}},
		producers: map[string]*delivery.OutputProducer{"nvkectl": {
			Output: "nvkectl", BuildDigest: fixtureBuildDigest, Platform: "linux/arm64",
			Source:    &delivery.ProducerSource{Repository: "https://github.com/dsx-ai-factory/nvke", Commit: strings.Repeat("1", 40), Tree: strings.Repeat("2", 40)},
			Toolchain: &delivery.ProducerToolchain{Image: fixtureImage, Local: true}, Format: "executable", Component: "nvkectl", ExecutableMember: true,
			VersionStamps: map[string]string{"NVKECTL_VERSION": "v1.2.3"},
		}},
	}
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
	run.producers["nvkectl"].VersionStamps = map[string]string{"NVKECTL_VERSION": "v1.2.3", "BUILD_VERSION": "v9.9.9"}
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
	run.producers["nvkectl"].VersionStamps = map[string]string{"NVKECTL_VERSION": long}
	bound, err := p.bind(t.Context(), ".nvkr/runs/build-001", opener(run, &opened))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bound.Close() })
	if version := bound.Suites()[0].Inputs["executable"].Version; version != long {
		t.Fatalf("version of %d bytes, want the full stamp", len(version))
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
		{"excluded-platform", func(r *fakeRun) { r.description.Outputs[0].OS = "darwin" }, e.CodeEngineCapability},
		{"missing-component", func(r *fakeRun) { r.description.Outputs[0].BuildSubjects[0].Component = "kubectl" }, e.CodeVerifyFailed},
		{"ambiguous-component", func(r *fakeRun) {
			r.description.Outputs[0].BuildSubjects = append(r.description.Outputs[0].BuildSubjects, delivery.BuildSubject{Component: "nvkectl", Digest: fixtureBuildDigest})
		}, e.CodeVerifyFailed},
		// The Run has the output, but its record has no entry for that build.
		{"producer-not-found", func(r *fakeRun) { delete(r.producers, "nvkectl") }, e.CodeVerifyFailed},
		// A record that is not well formed is refused whole.
		{"record-malformed-entry", func(r *fakeRun) { r.producers["other"] = &delivery.OutputProducer{} }, e.CodeVerifyFailed},
		{"record-incomplete-source", func(r *fakeRun) { r.producers["nvkectl"].Source.Commit = "" }, e.CodeVerifyFailed},
		{"producer-output-differs", func(r *fakeRun) { r.producers["nvkectl"].Output = "other" }, e.CodeVerifyFailed},
		{"producer-build-differs", func(r *fakeRun) { r.producers["nvkectl"].BuildDigest = fixtureSubject }, e.CodeVerifyFailed},
		{"producer-component-differs", func(r *fakeRun) { r.producers["nvkectl"].Component = "other" }, e.CodeVerifyFailed},
		// The shipped suites pass the version in their environment; a launch cannot carry this one.
		{"version-too-long", func(r *fakeRun) {
			r.producers["nvkectl"].VersionStamps = map[string]string{"NVKECTL_VERSION": strings.Repeat("v", maxLaunchStringBytes)}
		}, e.CodeEngineCapability},
		// Length is the launch's limit, whatever the stamp's length.
		{"version-over-string-limit", func(r *fakeRun) {
			r.producers["nvkectl"].VersionStamps = map[string]string{"NVKECTL_VERSION": strings.Repeat("v", maxLaunchStringBytes+1)}
		}, e.CodeEngineCapability},
		{"producer-platform-differs", func(r *fakeRun) { r.producers["nvkectl"].Platform = "linux/amd64" }, e.CodeVerifyFailed},
		{"description-refused", func(r *fakeRun) { r.descriptionErr = e.New(e.CodeGateUnmet, "local diagnostic artifacts are closed") }, e.CodeGateUnmet},
		// The roles a registration derives facts from must have them.
		{"test-origin-not-from-source", func(r *fakeRun) { r.producers["nvkectl"].Source = nil }, e.CodeEngineCapability},
		{"image-without-toolchain", func(r *fakeRun) { r.producers["nvkectl"].Toolchain = nil }, e.CodeEngineCapability},
		{"image-toolchain-not-admitted", func(r *fakeRun) { notLocal(r.producers["nvkectl"]) }, e.CodeEngineCapability},
		{"producer-format-differs", func(r *fakeRun) { r.producers["nvkectl"].Format = "oci" }, e.CodeEngineCapability},
		// The registration names the stamp its version is read from.
		{"member-not-executable", func(r *fakeRun) { r.producers["nvkectl"].ExecutableMember = false }, e.CodeEngineCapability},
		{"version-stamp-missing", func(r *fakeRun) { r.producers["nvkectl"].VersionStamps = map[string]string{"NKECTL_VERSION": "v1.2.3"} }, e.CodeVerifyFailed},
		// A stamp the Run renders blank or unprintable is a catalog defect, not a mismatch.
		{"version-stamp-empty", func(r *fakeRun) { r.producers["nvkectl"].VersionStamps = map[string]string{"NVKECTL_VERSION": ""} }, e.CodeInvalidCatalog},
		{"version-stamp-blank", func(r *fakeRun) { r.producers["nvkectl"].VersionStamps = map[string]string{"NVKECTL_VERSION": " \t"} }, e.CodeInvalidCatalog},
		{"version-stamp-unprintable", func(r *fakeRun) {
			r.producers["nvkectl"].VersionStamps = map[string]string{"NVKECTL_VERSION": "v1\nv2"}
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
		producer := *run.producers["nvkectl"]
		producer.Output = name
		producer.Source = &delivery.ProducerSource{Repository: "https://example.invalid/" + name, Commit: strings.Repeat(string(rune('3'+i)), 40), Tree: strings.Repeat(string(rune('5'+i)), 40)}
		producer.Toolchain = &delivery.ProducerToolchain{Image: name + "@sha256:" + strings.Repeat("7", 64), Local: true}
		run.producers[name] = &producer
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
	run.description.Outputs[0].BuildSubjects[0].Digest = payloadDigest(fixturePayload)
	run.payloads = map[string][]byte{"helm": []byte("helm payload"), "kubectl": []byte("kubectl payload")}
	tools := fixtureOutput()
	tools.Name, tools.Components = "operator-tools", []string{"helm", "kubectl"}
	tools.BuildSubjects = []delivery.BuildSubject{{Component: "helm", Digest: payloadDigest(run.payloads["helm"])},
		{Component: "kubectl", Digest: payloadDigest(run.payloads["kubectl"])}}
	run.description.Outputs = append(run.description.Outputs, tools)
	for _, component := range []string{"helm", "kubectl"} {
		producer := *run.producers["nvkectl"]
		producer.Output, producer.Component = "operator-tools", component
		producer.VersionStamps = map[string]string{strings.ToUpper(component) + "_VERSION": "v-" + component}
		run.producers["operator-tools/"+component] = &producer
	}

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
	notLocal(run.producers["nvkectl-tools"])
	notLocal(run.producers["nvkectl-source"])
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
	notLocal(run.producers["nvkectl"])
	_, err := preparedFixture(t).bind(t.Context(), ".nvkr/runs/build-001", opener(run, &opened))
	catalogMessage(t, err, e.CodeEngineCapability, fixtureImage+`" is not admitted for local use: execution image has no declared toolchainAccess root`)
}

func TestBindRefusesInputsOnDifferentPlatforms(t *testing.T) {
	run, opened := multiRoleRun(), []string{}
	run.description.Outputs[1].Arch = "amd64"
	run.producers["nvkectl-source"].Platform = "linux/amd64"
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
