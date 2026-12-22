// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package validation

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/lifecycle"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/provenance"
)

var fixturePayload = []byte("#!/bin/sh\necho nvkectl\n")

// fixtureTestOutput passes both shipped suites' result interpreter, after a
// line that is not a test event.
var fixtureTestOutput = "raw test output\n" + passingGoTests(contractPackage, cliPackage)

func payloadDigest(raw []byte) string {
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func (r *fakeRun) WithDiagnosticOperation(ctx context.Context, observe func(context.Context, lifecycle.LocalDiagnosticDescription) error) error {
	if r.closes > 0 {
		return e.New(e.CodeGateUnmet, "local diagnostic artifacts are closed")
	}
	r.operations++
	if err := observe(ctx, r.description); err != nil {
		return err
	}
	// Lifecycle rechecks the held Run after the callback.
	return r.afterOperation
}

func (r *fakeRun) WriteImageArchive(_ context.Context, output, platform, imageName, out string) (lifecycle.ImageArchiveDescription, error) {
	r.archived = append(r.archived, output+" "+platform+" "+imageName)
	if r.archiveErr != nil {
		return lifecycle.ImageArchiveDescription{}, r.archiveErr
	}
	if err := os.WriteFile(out, r.archive, 0o600); err != nil {
		return lifecycle.ImageArchiveDescription{}, err
	}
	digest := payloadDigest(r.archive)
	if r.reportedArchive != "" {
		digest = r.reportedArchive
	}
	return lifecycle.ImageArchiveDescription{Output: output, Platform: platform, Name: imageName,
		ManifestDigest: r.manifests[output+" "+platform], ArchiveDigest: digest, Size: int64(len(r.archive))}, nil
}

func (r *fakeRun) WriteExecutableMember(_ context.Context, output, member, platform string, maxBytes int64, destination io.Writer) (lifecycle.ExecutableMemberDescription, error) {
	r.members = append(r.members, output+" "+member+" "+platform)
	if r.memberErr != nil {
		return lifecycle.ExecutableMemberDescription{}, r.memberErr
	}
	if maxBytes < int64(len(r.payload)) {
		return lifecycle.ExecutableMemberDescription{}, e.New(e.CodeEngineCapability, "selected executable member exceeds its byte limit")
	}
	size, err := destination.Write(r.payload)
	return lifecycle.ExecutableMemberDescription{Output: output, Member: member, Platform: platform,
		PayloadDigest: payloadDigest(r.payload), Size: int64(size)}, err
}

// fakeExecutor stands in for source import and container execution, which
// sourcegit and pipeline own and test.
type fakeExecutor struct {
	t         *testing.T
	imports   []TestOrigin
	importErr error
	noWorkdir bool
	commands  []pipeline.IsolatedCommand
	results   []error
	during    func(pipeline.IsolatedCommand)
	// output is what a command writes to stdout; nil writes fixtureTestOutput
	// from the test command only.
	output  func(pipeline.IsolatedCommand) string
	tick    time.Time
	userErr error
	// images records each admitted image; imageErr refuses admission.
	images   []string
	imageErr error
	// onAdmit, if set, runs during admission with its context.
	onAdmit func(context.Context) error
	// outputLimit overrides the kept test output limit when set.
	outputLimit int64
	// outputGrace overrides how long output may stall after the deadline when set.
	outputGrace time.Duration
	// cancel cancels the execution's context, when the test provides one.
	cancel context.CancelFunc
	// writers, if set, is called with the writers each command receives.
	writers func(stdout, stderr io.Writer)
}

func (f *fakeExecutor) admitUser() error { return f.userErr }

func (f *fakeExecutor) admitImage(ctx context.Context, image, platform string) error {
	f.images = append(f.images, image+" "+platform)
	if f.onAdmit != nil {
		return f.onAdmit(ctx)
	}
	return f.imageErr
}

func (f *fakeExecutor) importSource(_ context.Context, _ []string, directory, repository, commit, tree string, _ io.Writer) error {
	f.imports = append(f.imports, TestOrigin{Repository: repository, Commit: commit, Tree: tree})
	if f.importErr != nil {
		return f.importErr
	}
	if f.noWorkdir {
		return os.Mkdir(directory, 0o700)
	}
	return os.MkdirAll(filepath.Join(directory, "cli"), 0o700)
}

func (f *fakeExecutor) run(_ context.Context, command pipeline.IsolatedCommand, stdout, stderr io.Writer) error {
	f.commands = append(f.commands, command)
	if f.writers != nil {
		f.writers(stdout, stderr)
	}
	switch {
	case f.output != nil:
		if output := f.output(command); output != "" {
			_, _ = io.WriteString(stdout, output)
		}
	case command.Offline:
		_, _ = io.WriteString(stdout, fixtureTestOutput)
	}
	if f.during != nil {
		f.during(command)
	}
	if index := len(f.commands) - 1; index < len(f.results) {
		return f.results[index]
	}
	return nil
}

func (f *fakeExecutor) now() time.Time {
	f.tick = f.tick.Add(time.Second)
	return f.tick
}

func (f *fakeExecutor) executor() suiteExecutor {
	limit, grace := f.outputLimit, f.outputGrace
	if limit == 0 {
		limit = maxSuiteOutputBytes
	}
	if grace == 0 {
		grace = outputStallGrace
	}
	return suiteExecutor{admitUser: f.admitUser, admitImage: f.admitImage, importSource: f.importSource, run: f.run, now: f.now, outputLimit: limit, outputGrace: grace}
}

func exitStatus(t *testing.T, code int) error {
	t.Helper()
	err := exec.Command("sh", "-c", "exit "+strconv.Itoa(code)).Run()
	var status *exec.ExitError
	if !errors.As(err, &status) || status.ExitCode() != code {
		t.Fatalf("exit fixture %d: %v", code, err)
	}
	return e.Wrap(e.CodeBuildFailed, err, "running isolated command")
}

// boundFixture binds the shipped registrations to a Run whose nvkectl build
// subject is the fixture payload.
func boundFixture(t *testing.T, prepared *PreparedValidation) (*BoundValidation, *fakeRun) {
	t.Helper()
	run, opened := fixtureRun(), []string{}
	run.payload = fixturePayload
	run.description.Outputs[0].BuildSubjects[0].Digest = payloadDigest(fixturePayload)
	run.provenance.Outputs[0].Producers[0].Members[0].Digest = payloadDigest(fixturePayload)
	bound, err := prepared.bind(t.Context(), ".nvkr/runs/build-001", opener(run, &opened))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bound.Close() })
	return bound, run
}

func requireEmptyRoot(t *testing.T, root string) {
	t.Helper()
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 0 {
		t.Fatalf("workspace not removed: %v %v", entries, err)
	}
}

func environmentValue(environment []string, name string) (string, bool) {
	for _, binding := range environment {
		if key, value, _ := strings.Cut(binding, "="); key == name {
			return value, true
		}
	}
	return "", false
}

func TestExecuteRunsRegisteredCommand(t *testing.T) {
	bound, run := boundFixture(t, preparedFixture(t))
	suite := bound.Suites()[0]
	root := t.TempDir()
	fake := &fakeExecutor{t: t, tick: time.Date(2026, 11, 24, 0, 0, 0, 0, time.UTC)}
	staged := ""
	fake.during = func(command pipeline.IsolatedCommand) {
		if !command.Offline {
			return
		}
		staged = command.Inputs[0].Source
		raw, err := os.ReadFile(staged)
		info, statErr := os.Stat(staged)
		if err != nil || statErr != nil || !bytes.Equal(raw, fixturePayload) || info.Mode().Perm()&0o222 != 0 {
			t.Errorf("staged input differs or is writable: %v %v", err, statErr)
		}
	}
	var stdout bytes.Buffer
	result, err := bound.execute(t.Context(), suite.ID, ExecuteOptions{WorkspaceRoot: root, Stdout: &stdout}, fake.executor())
	if err != nil {
		t.Fatal(err)
	}
	if result.ID != suite.ID || result.State != ExecutionCompleted || result.Termination != TerminationExited ||
		result.ExitCode == nil || *result.ExitCode != 0 || result.Status != StatusPassed || result.Cleanup != CleanupComplete ||
		!result.StartedAt.Equal(time.Date(2026, 11, 24, 0, 0, 1, 0, time.UTC)) || !result.FinishedAt.After(result.StartedAt) {
		t.Fatalf("unexpected execution: %+v", result)
	}
	if result.Interpreter != GoTestJSONInterpreter {
		t.Fatalf("passing results not decided by the registered interpreter: %+v", result)
	}
	if stdout.String() != fixtureTestOutput {
		t.Fatalf("raw output changed: %q", stdout.String())
	}
	if len(fake.imports) != 1 || fake.imports[0] != suite.TestOrigin {
		t.Fatalf("test origin not imported exactly: %+v", fake.imports)
	}
	if len(fake.images) != 1 || fake.images[0] != suite.Image+" "+suite.Platform {
		t.Fatalf("toolchain image not admitted once for the suite platform: %v", fake.images)
	}
	if len(run.members) != 1 || run.members[0] != "nvkectl nvkectl linux/arm64" || run.operations != 1 {
		t.Fatalf("input not streamed once inside one held operation: %v %d", run.members, run.operations)
	}
	if len(fake.commands) != 2 {
		t.Fatalf("commands: %+v", fake.commands)
	}
	acquire, test := fake.commands[0], fake.commands[1]
	for _, command := range fake.commands {
		if command.Image != fixtureImage || command.Platform != "linux/arm64" || command.WorkingDirectory != "cli" ||
			filepath.Dir(command.Source) != filepath.Dir(command.Cache) || filepath.Dir(filepath.Dir(command.Source)) != root {
			t.Fatalf("suite resolution not applied: %+v", command)
		}
		if !slices.IsSorted(command.Environment) {
			t.Fatal("environment is not deterministic", command.Environment)
		}
		// Go state lives in the shared writable cache: the registration, not the
		// executor, declares it.
		for name, want := range map[string]string{"NVKECTL_ARTIFACT": "/inputs/executable/nvkectl", "NVKECTL_ARTIFACT_VERSION": "v1.2.3",
			"GOCACHE": "/cache/go-build", "GOPATH": "/cache/go", "HOME": "/tmp", "GOWORK": "off", "CGO_ENABLED": "0"} {
			if got, ok := environmentValue(command.Environment, name); !ok || got != want {
				t.Fatalf("%s = %q, want %q", name, got, want)
			}
		}
		if len(command.Environment) != len(suite.Environment) {
			t.Fatal("environment bindings added or dropped", command.Environment)
		}
	}
	if acquire.Offline || len(acquire.Inputs) != 0 || !reflect.DeepEqual(acquire.Command, suite.Acquisition.Command) || acquire.Timeout != 30*time.Minute {
		t.Fatalf("acquisition must be networked, without inputs, under its own bound: %+v", acquire)
	}
	if !test.Offline || !reflect.DeepEqual(test.Command, suite.Command) || test.Timeout != 30*time.Minute ||
		!reflect.DeepEqual(test.Inputs, []pipeline.IsolatedMount{{Source: staged, Target: "/inputs/executable/nvkectl"}}) {
		t.Fatalf("test phase lost isolation, command or timeout: %+v", test)
	}
	requireEmptyRoot(t, root)
}

// A refused toolchain image stops the suite before any input is staged,
// source imported or container started.
func TestExecuteRefusedImageStagesNothing(t *testing.T) {
	bound, run := boundFixture(t, preparedFixture(t))
	root := t.TempDir()
	fake := &fakeExecutor{t: t, imageErr: e.New(e.CodeFetchFailed, "pull access denied")}
	result, err := bound.execute(t.Context(), "nvke/nvkectl/contract", ExecuteOptions{WorkspaceRoot: root}, fake.executor())
	catalogCode(t, err, e.CodeFetchFailed)
	if result.Status != StatusExecutionError || !strings.Contains(result.Reason, "admitting toolchain image") ||
		result.Cleanup != CleanupNotRequired {
		t.Fatalf("refusal not recorded as setup failure before any workspace: %+v", result)
	}
	if len(run.members) != 0 || len(fake.imports) != 0 || len(fake.commands) != 0 {
		t.Fatalf("refused image staged %v, imported %v, ran %d", run.members, fake.imports, len(fake.commands))
	}
	if entries, _ := os.ReadDir(root); len(entries) != 0 {
		t.Fatalf("refused image created a workspace: %v", entries)
	}
	// An uncoded refusal is a preflight failure.
	fake = &fakeExecutor{t: t, imageErr: errors.New("daemon unavailable")}
	_, err = bound.execute(t.Context(), "nvke/nvkectl/contract", ExecuteOptions{WorkspaceRoot: root}, fake.executor())
	catalogCode(t, err, e.CodePreflightFailed)
}

// A suite canceled while its image is admitted is recorded as canceled, with
// nothing staged, imported or run.
func TestExecuteCanceledDuringAdmission(t *testing.T) {
	bound, run := boundFixture(t, preparedFixture(t))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	fake := &fakeExecutor{t: t, onAdmit: func(ctx context.Context) error {
		cancel()
		<-ctx.Done()
		return e.Wrap(e.CodeTimeout, ctx.Err(), "image admission canceled")
	}}
	result, err := bound.execute(ctx, "nvke/nvkectl/contract", ExecuteOptions{WorkspaceRoot: t.TempDir()}, fake.executor())
	catalogCode(t, err, e.CodeTimeout)
	if result.Termination != TerminationCanceled || result.Cleanup != CleanupNotRequired {
		t.Fatalf("cancellation during admission not recorded: %+v", result)
	}
	if len(run.members) != 0 || len(fake.imports) != 0 || len(fake.commands) != 0 {
		t.Fatalf("canceled admission staged %v, imported %v, ran %d", run.members, fake.imports, len(fake.commands))
	}
}

// Admission receives the suite's own platform.
func TestExecuteAdmitsTheSuitePlatform(t *testing.T) {
	run, opened := fixtureRun(), []string{}
	run.payload = fixturePayload
	run.description.Outputs[0].Arch = "amd64"
	run.description.Outputs[0].BuildSubjects[0].Digest = payloadDigest(fixturePayload)
	run.provenance.Outputs[0].Platform = "linux/amd64"
	run.provenance.Outputs[0].Producers[0].Members[0].Digest = payloadDigest(fixturePayload)
	bound, err := preparedFixture(t).bind(t.Context(), ".nvkr/runs/build-001", opener(run, &opened))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bound.Close() })
	fake := &fakeExecutor{t: t}
	if _, err := bound.execute(t.Context(), "nvke/nvkectl/contract", ExecuteOptions{WorkspaceRoot: t.TempDir()}, fake.executor()); err != nil {
		t.Fatal(err)
	}
	if len(fake.images) != 1 || fake.images[0] != fixtureImage+" linux/amd64" {
		t.Fatalf("admission did not receive the suite platform: %v", fake.images)
	}
}

// admitLocalImage hands the runtime the image, the suite's platform and the
// image's route.
func TestAdmitLocalImagePassesPlatformAndRoute(t *testing.T) {
	var calls []string
	prepareImage = func(_ context.Context, image, platform string, access pipeline.ImageAccess) (*pipeline.PreparedImage, error) {
		calls = append(calls, image+" "+platform+" "+string(access))
		return nil, nil
	}
	t.Cleanup(func() { prepareImage = pipeline.PrepareEmulatedContainerImage })
	registry, local := "golang@sha256:"+strings.Repeat("a", 64), "sha256:"+strings.Repeat("b", 64)
	for _, image := range []string{registry, local} {
		if err := admitLocalImage(t.Context(), image, "linux/amd64"); err != nil {
			t.Fatal(err)
		}
	}
	want := []string{registry + " linux/amd64 anonymous", local + " linux/amd64 measured-local-image"}
	if !slices.Equal(calls, want) {
		t.Fatalf("admission calls %q, want %q", calls, want)
	}
}

func TestImageRoute(t *testing.T) {
	for image, want := range map[string]pipeline.ImageAccess{
		"golang@sha256:" + strings.Repeat("a", 64): pipeline.ImageAnonymous,
		"sha256:" + strings.Repeat("b", 64):        pipeline.ImageMeasuredLocal,
	} {
		if got := imageRoute(image); got != want {
			t.Errorf("imageRoute(%q) = %q, want %q", image, got, want)
		}
	}
}

func TestExecuteResolvesRelativeWorkspaceRoot(t *testing.T) {
	bound, _ := boundFixture(t, preparedFixture(t))
	t.Chdir(t.TempDir())
	fake := &fakeExecutor{t: t}
	if _, err := bound.execute(t.Context(), "nvke/nvkectl/contract", ExecuteOptions{WorkspaceRoot: "work"}, fake.executor()); err != nil {
		t.Fatal(err)
	}
	for _, command := range fake.commands {
		mounts := []string{command.Source, command.Cache}
		for _, input := range command.Inputs {
			mounts = append(mounts, input.Source)
		}
		for _, mount := range mounts {
			if !filepath.IsAbs(mount) {
				t.Fatalf("container mount %q is relative", mount)
			}
		}
	}
	requireEmptyRoot(t, "work")
}

func TestExecuteSubstitutesInputReferences(t *testing.T) {
	root := registrationFixture(t)
	raw := strings.Replace(registrationText(t, "nvke/nvkectl/contract"), "timeout: 30m", "timeout: 90s", 1)
	raw = strings.Replace(raw, "  command: [go, mod, download]", "  command: [fetch, \"v=${inputs.executable.version}\"]", 1)
	start := strings.Index(raw, "command:\n  - make")
	end := strings.Index(raw, "environment:")
	raw = raw[:start] + "command: [check, \"--bin=${inputs.executable.path}\", \"${inputs.executable.version}-${inputs.executable.version}\", literal]\n" + raw[end:]
	raw = strings.Replace(raw, "environment:\n", "environment:\n  BOTH: ${inputs.executable.path}:${inputs.executable.version}\n", 1)
	writeCatalogFile(t, filepath.Join(root, "nvke/nvkectl/contract.yaml"), []byte(raw))
	prepared, err := Prepare(t.Context(), root, []string{"nvke/nvkectl/contract"}, "local", nil)
	if err != nil {
		t.Fatal(err)
	}
	bound, _ := boundFixture(t, prepared)
	fake := &fakeExecutor{t: t}
	if _, err := bound.execute(t.Context(), "nvke/nvkectl/contract", ExecuteOptions{WorkspaceRoot: t.TempDir()}, fake.executor()); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(fake.commands[0].Command, []string{"fetch", "v=v1.2.3"}) ||
		!reflect.DeepEqual(fake.commands[1].Command, []string{"check", "--bin=/inputs/executable/nvkectl", "v1.2.3-v1.2.3", "literal"}) {
		t.Fatalf("references not substituted as plain text: %v %v", fake.commands[0].Command, fake.commands[1].Command)
	}
	if both, _ := environmentValue(fake.commands[1].Environment, "BOTH"); both != "/inputs/executable/nvkectl:v1.2.3" {
		t.Fatal(both)
	}
	if fake.commands[1].Timeout != 90*time.Second {
		t.Fatal("registration timeout not applied", fake.commands[1].Timeout)
	}
}

// Parameter values reach the commands and environment as plain text in one
// pass: a value that looks like a reference is never expanded again.
func TestExecuteSubstitutesParameters(t *testing.T) {
	root := registrationFixture(t)
	raw := registrationText(t, "nvke/nvkectl/contract")
	raw = strings.Replace(raw, "  command: [go, mod, download]", "  command: [fetch, \"--kube=${parameters.kube}\"]", 1)
	start := strings.Index(raw, "command:\n  - make")
	end := strings.Index(raw, "environment:")
	raw = raw[:start] + "command: [check, \"-ginkgo.dry-run=${parameters.dryRun}\", \"-e2e.versions=cli=${inputs.executable.version},kube=${parameters.kube}\", \"${parameters.gpu}\"]\n" + raw[end:]
	raw = strings.Replace(raw, "environment:\n", "environment:\n  STAGE: ${parameters.dryRun}/${parameters.gpu}\n", 1)
	raw += "parameters:\n  dryRun: {default: 'false'}\n  kube: {}\n  gpu: {default: ''}\n"
	writeCatalogFile(t, filepath.Join(root, "nvke/nvkectl/contract.yaml"), []byte(raw))
	prepared, err := Prepare(t.Context(), root, []string{"nvke/nvkectl/contract"}, "local",
		[]ParameterValue{{Name: "kube", Value: "${inputs.executable.path},${parameters.gpu}"}, {Name: "dryRun", Value: "true"}})
	if err != nil {
		t.Fatal(err)
	}
	bound, _ := boundFixture(t, prepared)
	fake := &fakeExecutor{t: t}
	if _, err := bound.execute(t.Context(), "nvke/nvkectl/contract", ExecuteOptions{WorkspaceRoot: t.TempDir()}, fake.executor()); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(fake.commands[0].Command, []string{"fetch", "--kube=${inputs.executable.path},${parameters.gpu}"}) ||
		!reflect.DeepEqual(fake.commands[1].Command, []string{"check", "-ginkgo.dry-run=true",
			"-e2e.versions=cli=v1.2.3,kube=${inputs.executable.path},${parameters.gpu}", ""}) {
		t.Fatalf("parameters not substituted once as plain text: %q %q", fake.commands[0].Command, fake.commands[1].Command)
	}
	if stage, _ := environmentValue(fake.commands[1].Environment, "STAGE"); stage != "true/" {
		t.Fatal(stage)
	}
}

// changeStaged rewrites the staged input while the test command runs.
func changeStaged(command pipeline.IsolatedCommand) {
	if command.Offline {
		staged := command.Inputs[0].Source
		_ = os.Chmod(staged, 0o700)
		_ = os.WriteFile(staged, []byte("changed"), 0o700)
	}
}

func TestExecuteOutcomes(t *testing.T) {
	timedOut := e.Wrap(e.CodeTimeout, pipeline.ErrCommandTimedOut, "container execution canceled")
	for _, tc := range []struct {
		name        string
		setup       func(*testing.T, *fakeExecutor, *fakeRun, context.CancelFunc)
		status      SuiteStatus
		termination Termination
		exitCode    int // -1 for none
		code        e.Code
		commands    int
	}{
		{"failed", func(t *testing.T, f *fakeExecutor, _ *fakeRun, _ context.CancelFunc) {
			f.results = []error{nil, exitStatus(t, 2)}
		}, StatusFailed, TerminationExited, 2, e.CodeBuildFailed, 2},
		{"runtime-refused-launch", func(t *testing.T, f *fakeExecutor, _ *fakeRun, _ context.CancelFunc) {
			f.results = []error{nil, exitStatus(t, 125)}
		}, StatusExecutionError, TerminationLaunchError, 125, e.CodeBuildFailed, 2},
		{"command-not-found", func(t *testing.T, f *fakeExecutor, _ *fakeRun, _ context.CancelFunc) {
			f.results = []error{nil, exitStatus(t, 127)}
		}, StatusExecutionError, TerminationLaunchError, 127, e.CodeBuildFailed, 2},
		{"runtime-unavailable", func(_ *testing.T, f *fakeExecutor, _ *fakeRun, _ context.CancelFunc) {
			f.results = []error{nil, e.Wrap(e.CodeBuildFailed, exec.ErrNotFound, "running isolated command")}
		}, StatusExecutionError, TerminationLaunchError, -1, e.CodeBuildFailed, 2},
		{"timeout", func(_ *testing.T, f *fakeExecutor, _ *fakeRun, _ context.CancelFunc) {
			f.results = []error{nil, timedOut}
		}, StatusExecutionError, TerminationTimeout, -1, e.CodeTimeout, 2},
		{"canceled", func(_ *testing.T, f *fakeExecutor, _ *fakeRun, cancel context.CancelFunc) {
			f.results = []error{nil, e.Wrap(e.CodeTimeout, context.Canceled, "container execution canceled")}
			f.during = func(command pipeline.IsolatedCommand) {
				if command.Offline {
					cancel()
				}
			}
		}, StatusExecutionError, TerminationCanceled, -1, e.CodeTimeout, 2},
		{"timeout-then-canceled", func(_ *testing.T, f *fakeExecutor, _ *fakeRun, cancel context.CancelFunc) {
			// The suite's own timeout fired first; cancellation during cleanup keeps it a timeout.
			f.results = []error{nil, timedOut}
			f.during = func(command pipeline.IsolatedCommand) {
				if command.Offline {
					cancel()
				}
			}
		}, StatusExecutionError, TerminationTimeout, -1, e.CodeTimeout, 2},
		{"caller-deadline", func(_ *testing.T, f *fakeExecutor, _ *fakeRun, _ context.CancelFunc) {
			f.results = []error{nil, e.Wrap(e.CodeTimeout, context.DeadlineExceeded, "container execution canceled")}
		}, StatusExecutionError, TerminationCanceled, -1, e.CodeTimeout, 2},
		{"acquisition-failed", func(t *testing.T, f *fakeExecutor, _ *fakeRun, _ context.CancelFunc) {
			f.results = []error{exitStatus(t, 1)}
		}, StatusExecutionError, "", -1, e.CodeBuildFailed, 1},
		{"acquisition-timeout", func(_ *testing.T, f *fakeExecutor, _ *fakeRun, _ context.CancelFunc) {
			f.results = []error{timedOut}
		}, StatusExecutionError, "", -1, e.CodeTimeout, 1},
		{"acquisition-timeout-then-canceled", func(_ *testing.T, f *fakeExecutor, _ *fakeRun, cancel context.CancelFunc) {
			// Acquisition's own timeout fired first; cancellation during its cleanup does not relabel it.
			f.results = []error{timedOut}
			f.during = func(pipeline.IsolatedCommand) { cancel() }
		}, StatusExecutionError, "", -1, e.CodeTimeout, 1},
		{"acquisition-failed-then-canceled", func(t *testing.T, f *fakeExecutor, _ *fakeRun, cancel context.CancelFunc) {
			// Acquisition exited 1 on its own; cancellation during its cleanup does not relabel it.
			f.results = []error{exitStatus(t, 1)}
			f.during = func(pipeline.IsolatedCommand) { cancel() }
		}, StatusExecutionError, "", -1, e.CodeBuildFailed, 1},
		{"acquisition-canceled", func(_ *testing.T, f *fakeExecutor, _ *fakeRun, cancel context.CancelFunc) {
			f.results = []error{e.Wrap(e.CodeTimeout, context.Canceled, "container execution canceled")}
			f.during = func(pipeline.IsolatedCommand) { cancel() }
		}, StatusExecutionError, TerminationCanceled, -1, e.CodeTimeout, 1},
		{"source-refused", func(_ *testing.T, f *fakeExecutor, _ *fakeRun, _ context.CancelFunc) {
			f.importErr = e.New(e.CodeFetchFailed, "tree-hash mismatch")
		}, StatusExecutionError, "", -1, e.CodeFetchFailed, 0},
		{"missing-working-directory", func(_ *testing.T, f *fakeExecutor, _ *fakeRun, _ context.CancelFunc) {
			f.noWorkdir = true
		}, StatusExecutionError, "", -1, e.CodeEngineCapability, 0},
		{"member-refused", func(_ *testing.T, _ *fakeExecutor, r *fakeRun, _ context.CancelFunc) {
			r.memberErr = e.New(e.CodeVerifyFailed, "executable member differs from its authenticated build subject")
		}, StatusExecutionError, "", -1, e.CodeVerifyFailed, 0},
		{"staged-bytes-differ", func(_ *testing.T, _ *fakeExecutor, r *fakeRun, _ context.CancelFunc) {
			r.payload = []byte("not the bound subject")
		}, StatusExecutionError, "", -1, e.CodeVerifyFailed, 0},
		{"bytes-changed-during-pass", func(_ *testing.T, f *fakeExecutor, _ *fakeRun, _ context.CancelFunc) {
			f.during = changeStaged
		}, StatusExecutionError, TerminationExited, 0, e.CodeVerifyFailed, 2},
		{"bytes-changed-during-failure", func(t *testing.T, f *fakeExecutor, _ *fakeRun, _ context.CancelFunc) {
			f.results = []error{nil, exitStatus(t, 2)}
			f.during = changeStaged
		}, StatusExecutionError, TerminationExited, 2, e.CodeVerifyFailed, 2},
		{"input-missing-at-recheck", func(_ *testing.T, f *fakeExecutor, _ *fakeRun, _ context.CancelFunc) {
			f.during = func(command pipeline.IsolatedCommand) {
				if command.Offline {
					_ = os.Remove(command.Inputs[0].Source)
				}
			}
		}, StatusExecutionError, TerminationExited, 0, e.CodeVerifyFailed, 2},
		// A missing input stays a verification failure when cancellation follows it.
		{"input-missing-at-recheck-then-canceled", func(t *testing.T, f *fakeExecutor, _ *fakeRun, cancel context.CancelFunc) {
			f.results = []error{nil, exitStatus(t, 2)}
			f.during = func(command pipeline.IsolatedCommand) {
				if command.Offline {
					_ = os.Remove(command.Inputs[0].Source)
					cancel()
				}
			}
		}, StatusExecutionError, TerminationExited, 2, e.CodeVerifyFailed, 2},
		// Cancellation after the command exits stops the input recheck: a pass
		// cannot stand, but it is not reported as changed bytes.
		{"canceled-at-recheck-after-pass", func(_ *testing.T, f *fakeExecutor, _ *fakeRun, cancel context.CancelFunc) {
			f.during = func(command pipeline.IsolatedCommand) {
				if command.Offline {
					cancel()
				}
			}
		}, StatusExecutionError, TerminationExited, 0, e.CodeTimeout, 2},
		{"canceled-at-recheck-after-failure", func(t *testing.T, f *fakeExecutor, _ *fakeRun, cancel context.CancelFunc) {
			f.results = []error{nil, exitStatus(t, 2)}
			f.during = func(command pipeline.IsolatedCommand) {
				if command.Offline {
					cancel()
				}
			}
		}, StatusFailed, TerminationExited, 2, e.CodeBuildFailed, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bound, run := boundFixture(t, preparedFixture(t))
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			fake, root := &fakeExecutor{t: t}, t.TempDir()
			tc.setup(t, fake, run, cancel)
			result, err := bound.execute(ctx, "nvke/nvkectl/contract", ExecuteOptions{WorkspaceRoot: root}, fake.executor())
			catalogCode(t, err, tc.code)
			if result.Status != tc.status || result.Termination != tc.termination || result.State != ExecutionCompleted ||
				result.Cleanup != CleanupComplete || result.Reason == "" || len(fake.commands) != tc.commands {
				t.Fatalf("execution %+v after %d commands", result, len(fake.commands))
			}
			if (tc.exitCode < 0) != (result.ExitCode == nil) || (result.ExitCode != nil && *result.ExitCode != tc.exitCode) {
				t.Fatalf("exit code %v, want %d", result.ExitCode, tc.exitCode)
			}
			requireEmptyRoot(t, root)
		})
	}
}

func TestExecuteRunReleasedDuringSuiteIsNotAPass(t *testing.T) {
	bound, run := boundFixture(t, preparedFixture(t))
	run.afterOperation = e.Wrap(e.CodeTimeout, context.Canceled, "local diagnostic operation canceled")
	result, err := bound.execute(t.Context(), "nvke/nvkectl/contract", ExecuteOptions{WorkspaceRoot: t.TempDir()}, (&fakeExecutor{t: t}).executor())
	catalogCode(t, err, e.CodeTimeout)
	if result.Status != StatusExecutionError || result.Reason == "" || result.Cleanup != CleanupComplete {
		t.Fatalf("a suite whose Run was released reported %+v", result)
	}
	// Only a pass is invalidated: a failed suite keeps its verdict and error.
	bound, run = boundFixture(t, preparedFixture(t))
	run.afterOperation = e.Wrap(e.CodeTimeout, context.Canceled, "local diagnostic operation canceled")
	fake := &fakeExecutor{t: t, results: []error{nil, exitStatus(t, 2)}}
	result, err = bound.execute(t.Context(), "nvke/nvkectl/contract", ExecuteOptions{WorkspaceRoot: t.TempDir()}, fake.executor())
	catalogCode(t, err, e.CodeBuildFailed)
	if result.Status != StatusFailed || result.ExitCode == nil || *result.ExitCode != 2 {
		t.Fatalf("a failed suite lost its verdict to the released Run: %+v", result)
	}
}

func TestExecuteReportsUnremovedContainer(t *testing.T) {
	unremoved := fmt.Errorf("%w: daemon unreachable", pipeline.ErrContainerNotRemoved)
	timedOut := e.Wrap(e.CodeTimeout, pipeline.ErrCommandTimedOut, "container execution canceled")
	launchFailed := e.Wrap(e.CodeBuildFailed, exec.ErrNotFound, "running isolated command")
	for _, tc := range []struct {
		name        string
		results     func(*testing.T) []error
		status      SuiteStatus
		termination Termination
		code        e.Code
		commands    int
	}{
		{"suite-failed", func(t *testing.T) []error { return []error{nil, errors.Join(exitStatus(t, 2), unremoved)} }, StatusFailed, TerminationExited, e.CodeBuildFailed, 2},
		{"suite-timeout", func(*testing.T) []error { return []error{nil, errors.Join(timedOut, unremoved)} }, StatusExecutionError, TerminationTimeout, e.CodeTimeout, 2},
		{"suite-launch-error", func(*testing.T) []error { return []error{nil, errors.Join(launchFailed, unremoved)} }, StatusExecutionError, TerminationLaunchError, e.CodeBuildFailed, 2},
		{"acquisition-timeout", func(*testing.T) []error { return []error{errors.Join(timedOut, unremoved)} }, StatusExecutionError, "", e.CodeTimeout, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bound, _ := boundFixture(t, preparedFixture(t))
			fake, root := &fakeExecutor{t: t, results: tc.results(t)}, t.TempDir()
			result, err := bound.execute(t.Context(), "nvke/nvkectl/contract", ExecuteOptions{WorkspaceRoot: root}, fake.executor())
			// The run's own outcome stays primary; the container is a cleanup failure.
			catalogCode(t, err, tc.code)
			if result.Status != tc.status || result.Termination != tc.termination || result.Cleanup != CleanupFailed || len(fake.commands) != tc.commands {
				t.Fatalf("unremoved container not recorded as a cleanup failure: %+v", result)
			}
			requireEmptyRoot(t, root)
		})
	}
}

func TestExecuteRunReleasedWithCleanupFailureIsNotAPass(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores the directory permissions this test uses to make removal fail")
	}
	bound, run := boundFixture(t, preparedFixture(t))
	run.afterOperation = e.Wrap(e.CodeTimeout, context.Canceled, "local diagnostic operation canceled")
	fake := &fakeExecutor{t: t}
	locked := ""
	fake.during = func(command pipeline.IsolatedCommand) {
		if command.Offline {
			// The workspace root, not the workspace, is read-only: the suite
			// cannot cause this, so its workspace cannot be removed from it.
			locked = filepath.Dir(filepath.Dir(command.Cache))
			_ = os.Chmod(locked, 0o500)
		}
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o700) })
	result, err := bound.execute(t.Context(), "nvke/nvkectl/contract", ExecuteOptions{WorkspaceRoot: t.TempDir()}, fake.executor())
	catalogCode(t, err, e.CodeBuildFailed)
	if result.Status != StatusExecutionError || result.Cleanup != CleanupFailed || !strings.Contains(result.Reason, "not held") {
		t.Fatalf("a pass survived a released Run because cleanup also failed: %+v", result)
	}
}

// A suite runs as this user and may leave read-only directories in its cache,
// as `go mod download` does without -modcacherw; cleanup still removes them.
func TestExecuteRemovesReadOnlyDirectories(t *testing.T) {
	bound, _ := boundFixture(t, preparedFixture(t))
	fake, root := &fakeExecutor{t: t}, t.TempDir()
	fake.during = func(command pipeline.IsolatedCommand) {
		if !command.Offline {
			return
		}
		module := filepath.Join(command.Cache, "go", "pkg", "mod", "example.com", "m@v1.0.0")
		sealed := filepath.Join(command.Cache, "sealed")
		if os.MkdirAll(module, 0o700) != nil || os.WriteFile(filepath.Join(module, "go.mod"), nil, 0o444) != nil ||
			os.Mkdir(sealed, 0o700) != nil || os.WriteFile(filepath.Join(sealed, "entry"), nil, 0o600) != nil {
			t.Fatal("cache fixture")
		}
		for _, directory := range []string{module, filepath.Dir(module), command.Cache} {
			_ = os.Chmod(directory, 0o555)
		}
		_ = os.Chmod(sealed, 0)
	}
	result, err := bound.execute(t.Context(), "nvke/nvkectl/contract", ExecuteOptions{WorkspaceRoot: root}, fake.executor())
	if err != nil || result.Status != StatusPassed || result.Cleanup != CleanupComplete {
		t.Fatalf("read-only cache directories blocked cleanup: %+v %v", result, err)
	}
	requireEmptyRoot(t, root)
}

func TestExecuteReportsCleanupFailureSeparately(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores the directory permissions this test uses to make removal fail")
	}
	for _, failed := range []bool{false, true} {
		t.Run(map[bool]string{false: "passed", true: "failed"}[failed], func(t *testing.T) {
			bound, _ := boundFixture(t, preparedFixture(t))
			fake, root := &fakeExecutor{t: t}, t.TempDir()
			if failed {
				fake.results = []error{nil, exitStatus(t, 2)}
			}
			locked := ""
			fake.during = func(command pipeline.IsolatedCommand) {
				if command.Offline {
					// The workspace root, not the workspace, is read-only: the suite
					// cannot cause this, so its workspace cannot be removed from it.
					locked = filepath.Dir(filepath.Dir(command.Cache))
					_ = os.Chmod(locked, 0o500)
				}
			}
			t.Cleanup(func() { _ = os.Chmod(locked, 0o700) })
			result, err := bound.execute(t.Context(), "nvke/nvkectl/contract", ExecuteOptions{WorkspaceRoot: root}, fake.executor())
			if result.Cleanup != CleanupFailed {
				t.Fatalf("cleanup failure not recorded: %+v", result)
			}
			if failed {
				// The suite failure stays primary.
				if result.Status != StatusFailed {
					t.Fatalf("cleanup hid the suite failure: %+v", result)
				}
				catalogCode(t, err, e.CodeBuildFailed)
				var status *exec.ExitError
				if !errors.As(err, &status) {
					t.Fatal("suite exit status lost", err)
				}
				return
			}
			if result.Status != StatusPassed {
				t.Fatalf("cleanup changed the verdict: %+v", result)
			}
			catalogCode(t, err, e.CodeBuildFailed)
		})
	}
}

func TestExecuteRefusesBeforeWork(t *testing.T) {
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	for _, tc := range []struct {
		name   string
		ctx    context.Context
		id     string
		root   func(string) string
		closed bool
		code   e.Code
	}{
		{"nil-context", nil, "nvke/nvkectl/contract", nil, false, e.CodeUsage},
		{"canceled", canceled, "nvke/nvkectl/contract", nil, false, e.CodeTimeout},
		{"unknown-suite", t.Context(), "nvke/nvkectl/other", nil, false, e.CodeUsage},
		{"no-workspace-root", t.Context(), "nvke/nvkectl/contract", func(string) string { return "" }, false, e.CodeUsage},
		{"unsafe-workspace-root", t.Context(), "nvke/nvkectl/contract", func(root string) string { return root + "\n" }, false, e.CodeUsage},
		{"closed-run", t.Context(), "nvke/nvkectl/contract", nil, true, e.CodeGateUnmet},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bound, run := boundFixture(t, preparedFixture(t))
			if tc.closed {
				_ = bound.Close()
			}
			fake, root := &fakeExecutor{t: t}, t.TempDir()
			workspace := root
			if tc.root != nil {
				workspace = tc.root(root)
			}
			result, err := bound.execute(tc.ctx, tc.id, ExecuteOptions{WorkspaceRoot: workspace}, fake.executor())
			catalogCode(t, err, tc.code)
			if result.State != ExecutionNotStarted || result.Status != "" || len(fake.imports) != 0 || len(fake.commands) != 0 || len(run.members) != 0 {
				t.Fatalf("refusal started work: %+v", result)
			}
			requireEmptyRoot(t, root)
		})
	}
	t.Run("root", func(t *testing.T) {
		bound, run := boundFixture(t, preparedFixture(t))
		fake, root := &fakeExecutor{t: t, userErr: e.New(e.CodeEngineCapability, "isolated commands must not run as root")}, t.TempDir()
		result, err := bound.execute(t.Context(), "nvke/nvkectl/contract", ExecuteOptions{WorkspaceRoot: root}, fake.executor())
		catalogCode(t, err, e.CodeEngineCapability)
		if result.State != ExecutionNotStarted || len(fake.imports) != 0 || len(fake.commands) != 0 || len(run.members) != 0 || run.operations != 0 {
			t.Fatalf("root started work: %+v", result)
		}
		requireEmptyRoot(t, root)
	})
	var missing *BoundValidation
	if _, err := missing.Execute(t.Context(), "nvke/nvkectl/contract", ExecuteOptions{WorkspaceRoot: t.TempDir()}); err == nil {
		t.Fatal("nil bound validation executed")
	} else {
		catalogCode(t, err, e.CodeUsage)
	}
}

// uninterpretedFixture binds the shipped contract registration without its
// results declaration.
func uninterpretedFixture(t *testing.T) *BoundValidation {
	t.Helper()
	raw := shippedContract(t)
	declaration := []byte("results:\n  interpreter: go-test-json/v1\n  goTestJSON:\n    requiredPackages: [command-line-arguments]\n")
	if !bytes.Contains(raw, declaration) {
		t.Fatal("shipped contract no longer declares its interpreter")
	}
	root := t.TempDir()
	writeCatalogFile(t, filepath.Join(root, "nvke/nvkectl/contract.yaml"), bytes.Replace(raw, declaration, nil, 1))
	prepared, err := Prepare(t.Context(), root, []string{"nvke/nvkectl/contract"}, "local", nil)
	if err != nil {
		t.Fatal(err)
	}
	bound, _ := boundFixture(t, prepared)
	return bound
}

func TestExecuteInterpretsResults(t *testing.T) {
	skipped := "raw test output\n" + passingGoTests(cliPackage) + goTestEvents(goTestEvent("skip", contractPackage, ""))
	testOutput := func(output string) func(pipeline.IsolatedCommand) string {
		return func(command pipeline.IsolatedCommand) string {
			if command.Offline {
				return output
			}
			return ""
		}
	}
	for _, tc := range []struct {
		name          string
		uninterpreted bool
		setup         func(*testing.T, *fakeExecutor)
		status        SuiteStatus
		exitCode      int
		code          e.Code // empty for success
		interpreter   string
		reason        string
	}{
		{"passed", false, func(*testing.T, *fakeExecutor) {}, StatusPassed, 0, "", GoTestJSONInterpreter, ""},
		{"skipped-at-exit-zero", false, func(_ *testing.T, f *fakeExecutor) { f.output = testOutput(skipped) },
			StatusFailed, 0, e.CodeBuildFailed, GoTestJSONInterpreter, "go-test-json/v1: "},
		{"no-tests-at-exit-zero", false, func(_ *testing.T, f *fakeExecutor) { f.output = testOutput("raw test output\n") },
			StatusFailed, 0, e.CodeBuildFailed, GoTestJSONInterpreter, "go-test-json/v1: "},
		{"required-package-missing-at-exit-zero", false, func(_ *testing.T, f *fakeExecutor) { f.output = testOutput(passingGoTests(cliPackage)) },
			StatusFailed, 0, e.CodeBuildFailed, GoTestJSONInterpreter, "go-test-json/v1: "},
		// A failed process keeps the process verdict; the interpreter did not decide.
		{"exit-status-with-passing-output", false, func(t *testing.T, f *fakeExecutor) { f.results = []error{nil, exitStatus(t, 2)} },
			StatusFailed, 2, e.CodeBuildFailed, "", "exited with status 2"},
		// Acquisition output is not test output.
		{"acquisition-output-not-interpreted", false, func(_ *testing.T, f *fakeExecutor) {
			f.output = func(command pipeline.IsolatedCommand) string {
				if command.Offline {
					return fixtureTestOutput
				}
				return goTestEvents(goTestEvent("fail", contractPackage, ""))
			}
		}, StatusPassed, 0, "", GoTestJSONInterpreter, ""},
		// A later execution error replaces the interpreted verdict.
		{"bytes-changed-after-interpreted-pass", false, func(_ *testing.T, f *fakeExecutor) { f.during = changeStaged },
			StatusExecutionError, 0, e.CodeVerifyFailed, GoTestJSONInterpreter, "bytes changed"},
		{"bytes-changed-after-interpreted-failure", false, func(_ *testing.T, f *fakeExecutor) {
			f.output, f.during = testOutput(skipped), changeStaged
		}, StatusExecutionError, 0, e.CodeVerifyFailed, GoTestJSONInterpreter, "bytes changed"},
		// The kept copy of the test output is bounded; the stream itself is not.
		{"output-at-limit", false, func(_ *testing.T, f *fakeExecutor) { f.outputLimit = int64(len(fixtureTestOutput)) },
			StatusPassed, 0, "", GoTestJSONInterpreter, ""},
		{"output-over-limit", false, func(_ *testing.T, f *fakeExecutor) { f.outputLimit = int64(len(fixtureTestOutput)) - 1 },
			StatusExecutionError, 0, e.CodeBuildFailed, "", "suite output exceeded"},
		// Cancellation after the command exits 0 is not an interpreted failure.
		{"canceled-after-exit-zero", false, func(_ *testing.T, f *fakeExecutor) {
			f.output, f.during = testOutput(skipped), func(pipeline.IsolatedCommand) { f.cancel() }
		}, StatusExecutionError, 0, e.CodeTimeout, "", "canceled"},
		{"canceled-with-output-over-limit", false, func(_ *testing.T, f *fakeExecutor) {
			f.outputLimit, f.during = 1, func(pipeline.IsolatedCommand) { f.cancel() }
		}, StatusExecutionError, 0, e.CodeTimeout, "", "canceled"},
		// Without a declared interpreter, the verdict follows the process outcome.
		{"uninterpreted-exit-zero", true, func(_ *testing.T, f *fakeExecutor) { f.output = testOutput("raw test output\n") },
			StatusPassed, 0, "", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var bound *BoundValidation
			if tc.uninterpreted {
				bound = uninterpretedFixture(t)
			} else {
				bound, _ = boundFixture(t, preparedFixture(t))
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			fake, root := &fakeExecutor{t: t, cancel: cancel}, t.TempDir()
			tc.setup(t, fake)
			var stdout bytes.Buffer
			result, err := bound.execute(ctx, "nvke/nvkectl/contract", ExecuteOptions{WorkspaceRoot: root, Stdout: &stdout}, fake.executor())
			if tc.code == "" && err != nil {
				t.Fatal(err)
			}
			if tc.code != "" {
				catalogCode(t, err, tc.code)
			}
			if result.Status != tc.status || result.Interpreter != tc.interpreter || result.ExitCode == nil || *result.ExitCode != tc.exitCode ||
				result.Termination != TerminationExited || result.Cleanup != CleanupComplete || !strings.Contains(result.Reason, tc.reason) {
				t.Fatalf("execution %+v", result)
			}
			// Interpretation never alters the raw output stream.
			want := ""
			for _, command := range fake.commands {
				if fake.output != nil {
					want += fake.output(command)
				} else if command.Offline {
					want += fixtureTestOutput
				}
			}
			if stdout.String() != want {
				t.Fatalf("raw output changed: %q", stdout.String())
			}
			requireEmptyRoot(t, root)
		})
	}
}

// junitFixtureBound binds the shipped contract registration declaring
// junit-xml/v1 with the report site.junit.xml in place of its own interpreter.
func junitFixtureBound(t *testing.T) *BoundValidation {
	t.Helper()
	raw := shippedContract(t)
	if !bytes.Contains(raw, []byte(goTestJSONResults)) {
		t.Fatal("shipped contract no longer declares its interpreter")
	}
	root := t.TempDir()
	writeCatalogFile(t, filepath.Join(root, "nvke/nvkectl/contract.yaml"), bytes.Replace(raw, []byte(goTestJSONResults), []byte(junitXMLResults("site.junit.xml")), 1))
	prepared, err := Prepare(t.Context(), root, []string{"nvke/nvkectl/contract"}, "local", nil)
	if err != nil {
		t.Fatal(err)
	}
	bound, _ := boundFixture(t, prepared)
	return bound
}

// writesReport makes the test command write report as its JUnit report, after
// checking that it received a fresh, empty report directory.
func writesReport(t *testing.T, report string) func(pipeline.IsolatedCommand) {
	return func(command pipeline.IsolatedCommand) {
		if !command.Offline {
			return
		}
		entries, err := os.ReadDir(command.Reports)
		if err != nil || len(entries) != 0 {
			t.Errorf("test command's report directory is not fresh and empty: %v %v", entries, err)
		}
		if err := os.WriteFile(filepath.Join(command.Reports, "site.junit.xml"), []byte(report), 0o600); err != nil {
			t.Error(err)
		}
	}
}

// The test command alone receives a fresh report directory, outside the cache
// acquisition writes, and junit-xml/v1 decides from the report it wrote there.
func TestExecuteInterpretsJUnitReports(t *testing.T) {
	skipped := junitReport(passingCase, testcase("TestSkips", `<skipped message="needs a GPU"/>`))
	for _, tc := range []struct {
		name     string
		setup    func(*testing.T, *fakeExecutor)
		status   SuiteStatus
		exitCode int
		code     e.Code // empty for success
		reason   string
		skipped  []SkippedTest
	}{
		{"passed", func(t *testing.T, f *fakeExecutor) { f.during = writesReport(t, junitReport(passingCase)) },
			StatusPassed, 0, "", "", nil},
		{"real-nvke-dry-run", func(t *testing.T, f *fakeExecutor) {
			f.during = writesReport(t, junitFixture(t, "nvke-site-dry-run.xml"))
		},
			StatusPassed, 0, "", "", nil},
		{"passed-with-skips", func(t *testing.T, f *fakeExecutor) { f.during = writesReport(t, skipped) },
			StatusPassed, 0, "", "", []SkippedTest{{Name: "TestSkips", Reason: "needs a GPU"}}},
		{"failed-report", func(t *testing.T, f *fakeExecutor) {
			f.during = writesReport(t, junitReport(testcase("TestFails", "<failure/>")))
		}, StatusFailed, 0, e.CodeBuildFailed, "junit-xml/v1: failure: TestFails", nil},
		// Test output on stdout is not the report.
		{"stdout-not-interpreted", func(t *testing.T, f *fakeExecutor) {
			f.output = func(pipeline.IsolatedCommand) string { return junitReport(passingCase) }
		}, StatusFailed, 0, e.CodeBuildFailed, "junit-xml/v1: no report site.junit.xml", nil},
		{"no-report", func(*testing.T, *fakeExecutor) {}, StatusFailed, 0, e.CodeBuildFailed, "junit-xml/v1: no report site.junit.xml", nil},
		// A report acquisition left in the shared cache is not the report.
		{"report-in-cache", func(t *testing.T, f *fakeExecutor) {
			f.during = func(command pipeline.IsolatedCommand) {
				if err := os.WriteFile(filepath.Join(command.Cache, "site.junit.xml"), []byte(junitReport(passingCase)), 0o600); err != nil {
					t.Error(err)
				}
			}
		}, StatusFailed, 0, e.CodeBuildFailed, "junit-xml/v1: no report site.junit.xml", nil},
		{"report-is-directory", func(t *testing.T, f *fakeExecutor) {
			f.during = func(command pipeline.IsolatedCommand) {
				if command.Offline {
					_ = os.Mkdir(filepath.Join(command.Reports, "site.junit.xml"), 0o700)
				}
			}
		}, StatusExecutionError, 0, e.CodeBuildFailed, "suite report could not be read", nil},
		{"report-is-symlink", func(t *testing.T, f *fakeExecutor) {
			outside := filepath.Join(t.TempDir(), "outside.xml")
			if err := os.WriteFile(outside, []byte(junitReport(passingCase)), 0o600); err != nil {
				t.Fatal(err)
			}
			f.during = func(command pipeline.IsolatedCommand) {
				if command.Offline {
					_ = os.Symlink(outside, filepath.Join(command.Reports, "site.junit.xml"))
				}
			}
		}, StatusExecutionError, 0, e.CodeBuildFailed, "suite report could not be read", nil},
		// A link is not followed, even to another report in the directory.
		{"report-is-symlink-within", func(t *testing.T, f *fakeExecutor) {
			f.during = func(command pipeline.IsolatedCommand) {
				if command.Offline {
					other := filepath.Join(command.Reports, "other.xml")
					_ = os.WriteFile(other, []byte(junitReport(passingCase)), 0o600)
					_ = os.Symlink("other.xml", filepath.Join(command.Reports, "site.junit.xml"))
				}
			}
		}, StatusExecutionError, 0, e.CodeBuildFailed, "suite report could not be read", nil},
		// A FIFO would block the read forever; it is refused before opening.
		{"report-is-fifo", func(t *testing.T, f *fakeExecutor) {
			f.during = func(command pipeline.IsolatedCommand) {
				if command.Offline {
					if err := syscall.Mkfifo(filepath.Join(command.Reports, "site.junit.xml"), 0o600); err != nil {
						t.Error(err)
					}
				}
			}
		}, StatusExecutionError, 0, e.CodeBuildFailed, "suite report could not be read", nil},
		{"report-at-limit", func(t *testing.T, f *fakeExecutor) {
			report := junitReport(passingCase)
			f.during, f.outputLimit = writesReport(t, report), int64(len(report))
		}, StatusPassed, 0, "", "", nil},
		{"report-over-limit", func(t *testing.T, f *fakeExecutor) {
			report := junitReport(passingCase)
			f.during, f.outputLimit = writesReport(t, report), int64(len(report))-1
		}, StatusExecutionError, 0, e.CodeBuildFailed, "suite report exceeded the kept output limit", nil},
		// A failed process keeps the process verdict; the interpreter did not decide.
		{"exit-status", func(t *testing.T, f *fakeExecutor) {
			f.during, f.results = writesReport(t, junitReport(passingCase)), []error{nil, exitStatus(t, 1)}
		}, StatusFailed, 1, e.CodeBuildFailed, "exited with status 1", nil},
		{"canceled-after-exit-zero", func(t *testing.T, f *fakeExecutor) {
			write := writesReport(t, junitReport(passingCase))
			f.during = func(command pipeline.IsolatedCommand) {
				write(command)
				if command.Offline {
					f.cancel()
				}
			}
		}, StatusExecutionError, 0, e.CodeTimeout, "canceled", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bound := junitFixtureBound(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			fake, root := &fakeExecutor{t: t, cancel: cancel}, t.TempDir()
			tc.setup(t, fake)
			var stdout bytes.Buffer
			result, err := bound.execute(ctx, "nvke/nvkectl/contract", ExecuteOptions{WorkspaceRoot: root, Stdout: &stdout}, fake.executor())
			if tc.code == "" && err != nil {
				t.Fatal(err)
			}
			if tc.code != "" {
				catalogCode(t, err, tc.code)
			}
			interpreter := ""
			if tc.status != StatusExecutionError && tc.exitCode == 0 {
				interpreter = JUnitXMLInterpreter
			}
			if result.Status != tc.status || result.Interpreter != interpreter || result.ExitCode == nil || *result.ExitCode != tc.exitCode ||
				result.Termination != TerminationExited || result.Cleanup != CleanupComplete || !strings.Contains(result.Reason, tc.reason) ||
				!reflect.DeepEqual(result.Skipped, tc.skipped) || result.SkippedCount != len(tc.skipped) {
				t.Fatalf("execution %+v", result)
			}
			if len(fake.commands) != 2 || fake.commands[0].Reports != "" || fake.commands[1].Reports == "" ||
				strings.HasPrefix(fake.commands[1].Reports, fake.commands[1].Cache) {
				t.Fatalf("only the test command gets a report directory outside the cache: %+v", fake.commands)
			}
			// The raw output stream is unchanged.
			want := ""
			for _, command := range fake.commands {
				if fake.output != nil {
					want += fake.output(command)
				} else if command.Offline {
					want += fixtureTestOutput
				}
			}
			if stdout.String() != want {
				t.Fatalf("raw output changed: %q", stdout.String())
			}
			requireEmptyRoot(t, root)
		})
	}
}

// A suite whose interpreter reads stdout gets no report directory.
func TestExecuteGoTestJSONHasNoReportDirectory(t *testing.T) {
	bound, _ := boundFixture(t, preparedFixture(t))
	fake := &fakeExecutor{t: t}
	if _, err := bound.execute(t.Context(), "nvke/nvkectl/contract", ExecuteOptions{WorkspaceRoot: t.TempDir()}, fake.executor()); err != nil {
		t.Fatal(err)
	}
	for _, command := range fake.commands {
		if command.Reports != "" {
			t.Fatalf("command got a report directory: %+v", command)
		}
	}
}

func TestHostExecutorBoundsOutput(t *testing.T) {
	if x := hostExecutor(); x.outputLimit != maxSuiteOutputBytes || x.outputGrace != outputStallGrace {
		t.Fatalf("host executor keeps up to %d bytes with %v stall grace, want %d and %v", x.outputLimit, x.outputGrace, maxSuiteOutputBytes, outputStallGrace)
	}
}

func TestKeptOutputStopsAtLimit(t *testing.T) {
	for _, tc := range []struct {
		name     string
		writes   []string
		kept     string
		overflow bool
	}{
		{"under", []string{"ab", "c"}, "abc", false},
		{"at", []string{"ab", "cd"}, "abcd", false},
		{"over", []string{"ab", "cde"}, "ab", true},
		// A write that would fit after an overflow is not kept either.
		{"after-overflow", []string{"ab", "cde", "f"}, "ab", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var kept bytes.Buffer
			output := &keptOutput{file: &kept, left: 4}
			for _, write := range tc.writes {
				if n, err := output.Write([]byte(write)); n != len(write) || err != nil {
					t.Fatalf("write %q = %d, %v", write, n, err)
				}
			}
			if kept.String() != tc.kept || output.overflow != tc.overflow {
				t.Fatalf("kept %q overflow %v", kept.String(), output.overflow)
			}
		})
	}
}

// overlapWriter records whether two writes ever overlapped.
type overlapWriter struct {
	active, overlapped atomic.Bool
}

func (o *overlapWriter) Write(p []byte) (int, error) {
	if !o.active.CompareAndSwap(false, true) {
		o.overlapped.Store(true)
		return len(p), nil
	}
	time.Sleep(time.Millisecond)
	o.active.Store(false)
	return len(p), nil
}

// A caller may pass one writer for both streams; the commands' copies of
// stdout and stderr then must not write to it concurrently.
func TestExecuteSerializesSharedOutputWriter(t *testing.T) {
	bound, _ := boundFixture(t, preparedFixture(t))
	shared := &overlapWriter{}
	fake := &fakeExecutor{t: t}
	fake.writers = func(stdout, stderr io.Writer) {
		// os/exec copies one writer passed as both streams through one pipe.
		if stdout == stderr {
			return
		}
		var wg sync.WaitGroup
		for _, w := range []io.Writer{stdout, stderr} {
			wg.Go(func() {
				for range 20 {
					_, _ = w.Write([]byte("x"))
				}
			})
		}
		wg.Wait()
	}
	if _, err := bound.execute(t.Context(), "nvke/nvkectl/contract", ExecuteOptions{WorkspaceRoot: t.TempDir(), Stdout: shared, Stderr: shared}, fake.executor()); err != nil {
		t.Fatal(err)
	}
	if shared.overlapped.Load() {
		t.Fatal("stdout and stderr wrote to the shared writer concurrently")
	}
}

// funcWriter is a valid writer whose dynamic type cannot be compared.
type funcWriter func([]byte) (int, error)

func (f funcWriter) Write(p []byte) (int, error) { return f(p) }

// Distinct writers of one noncomparable type are accepted, as os/exec accepts them.
func TestExecuteAcceptsNoncomparableOutputWriters(t *testing.T) {
	bound, _ := boundFixture(t, preparedFixture(t))
	var stdout, stderr bytes.Buffer
	options := ExecuteOptions{WorkspaceRoot: t.TempDir(), Stdout: funcWriter(stdout.Write), Stderr: funcWriter(stderr.Write)}
	if _, err := bound.execute(t.Context(), "nvke/nvkectl/contract", options, (&fakeExecutor{t: t}).executor()); err != nil {
		t.Fatal(err)
	}
	if stdout.String() != fixtureTestOutput {
		t.Fatalf("raw output changed: %q", stdout.String())
	}
}

// stalledWriter blocks every write until the test ends, like a log reader
// that keeps its pipe open but stops reading, and counts the writes.
type stalledWriter struct {
	released chan struct{}
	writes   *atomic.Int32
	// entered receives once per write that has reached the writer.
	entered chan struct{}
}

func newStalledWriter(t *testing.T) stalledWriter {
	s := stalledWriter{released: make(chan struct{}), writes: new(atomic.Int32), entered: make(chan struct{}, 16)}
	t.Cleanup(func() { close(s.released) })
	return s
}

func (s stalledWriter) Write(p []byte) (int, error) {
	s.writes.Add(1)
	s.entered <- struct{}{}
	<-s.released
	return len(p), nil
}

// stalledPipe returns the writing end of a pipe that is never read, like a
// log reader that keeps its pipe open but stops reading.
func stalledPipe(t *testing.T) *os.File {
	t.Helper()
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = reader.Close()
		_ = writer.Close()
	})
	return writer
}

// stallThenCancel makes the test command write more than a pipe buffers,
// then cancels: through reached, once the output has reached the stalled
// pipe, or else once that write has had time to fill it, so the cancellation
// lands while the write is blocked and never during setup.
func stallThenCancel(fake *fakeExecutor, cancel context.CancelFunc, reached func(cancel func())) {
	fake.output = func(command pipeline.IsolatedCommand) string {
		if !command.Offline {
			return ""
		}
		if reached != nil {
			reached(cancel)
		} else {
			time.AfterFunc(50*time.Millisecond, cancel)
		}
		return strings.Repeat("x", 4<<20) + fixtureTestOutput
	}
}

// A stalled output reader cannot keep a canceled suite from returning and
// removing its workspace.
func TestExecuteReturnsWhenOutputStalls(t *testing.T) {
	bound, _ := boundFixture(t, preparedFixture(t))
	stalled := stalledPipe(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	fake := &fakeExecutor{t: t, cancel: cancel, outputGrace: 10 * time.Millisecond}
	// The test command's output write blocks; the caller then cancels.
	stallThenCancel(fake, cancel, nil)
	root := t.TempDir()
	done := make(chan SuiteExecution, 1)
	go func() {
		result, _ := bound.execute(ctx, "nvke/nvkectl/contract", ExecuteOptions{WorkspaceRoot: root, Stdout: stalled, Stderr: stalled}, fake.executor())
		done <- result
	}()
	select {
	case result := <-done:
		if result.Status != StatusExecutionError || result.Cleanup != CleanupComplete {
			t.Fatalf("execution %+v", result)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("execution did not return while its output reader was stalled")
	}
	requireEmptyRoot(t, root)
}

// An output file this process cannot duplicate is a setup failure before the
// suite command runs.
func TestExecuteRefusesAnUnusableOutputFile(t *testing.T) {
	bound, _ := boundFixture(t, preparedFixture(t))
	_, closed, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := closed.Close(); err != nil {
		t.Fatal(err)
	}
	fake := &fakeExecutor{t: t}
	root := t.TempDir()
	result, err := bound.execute(t.Context(), "nvke/nvkectl/contract", ExecuteOptions{WorkspaceRoot: root, Stdout: closed, Stderr: closed}, fake.executor())
	catalogCode(t, err, e.CodeBuildFailed)
	if result.Status != StatusExecutionError {
		t.Fatalf("execution %+v, %v", result, err)
	}
	for _, command := range fake.commands {
		if command.Offline {
			t.Fatal("the suite command ran")
		}
	}
	requireEmptyRoot(t, root)
}

// slowWriter delays each write, then counts the bytes written. started is
// closed when the first write begins.
type slowWriter struct {
	delay   time.Duration
	written atomic.Int64
	started chan struct{}
	once    sync.Once
}

func (s *slowWriter) Write(p []byte) (int, error) {
	s.once.Do(func() { close(s.started) })
	time.Sleep(s.delay)
	s.written.Add(int64(len(p)))
	return len(p), nil
}

// A writer that is not a file is written synchronously, as os/exec writes it:
// it is never abandoned, so it never sees a later suite's writes while an
// earlier one is still in progress.
func TestExecuteWaitsForOtherOutputWriters(t *testing.T) {
	bound, _ := boundFixture(t, preparedFixture(t))
	slow := &slowWriter{delay: 200 * time.Millisecond, started: make(chan struct{})}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	fake := &fakeExecutor{t: t, cancel: cancel, outputGrace: 10 * time.Millisecond}
	// Cancel once the suite's output write is in progress.
	go func() {
		<-slow.started
		cancel()
	}()
	if _, err := bound.execute(ctx, "nvke/nvkectl/contract", ExecuteOptions{WorkspaceRoot: t.TempDir(), Stdout: slow, Stderr: slow}, fake.executor()); err == nil {
		t.Fatal("canceled execution succeeded")
	}
	if written := slow.written.Load(); written != int64(len(fixtureTestOutput)) {
		t.Fatalf("execution returned with %d of %d output bytes written", written, len(fixtureTestOutput))
	}
}

func TestDetachableWriter(t *testing.T) {
	t.Run("forwards-until-released", func(t *testing.T) {
		var out bytes.Buffer
		release := make(chan struct{})
		w := &detachableWriter{w: &out, release: release}
		if n, err := w.Write([]byte("ab")); n != 2 || err != nil || out.String() != "ab" {
			t.Fatalf("write = %d, %v; forwarded %q", n, err, out.String())
		}
	})
	t.Run("abandons-a-stalled-write", func(t *testing.T) {
		stalled := newStalledWriter(t)
		release := make(chan struct{})
		w := &detachableWriter{w: stalled, release: release}
		// Release only once the write has reached the stalled writer.
		go func() {
			select {
			case <-stalled.entered:
			case <-time.After(10 * time.Second):
			}
			close(release)
		}()
		if _, err := w.Write([]byte("a")); !errors.Is(err, errOutputDetached) {
			t.Fatalf("stalled write returned %v", err)
		}
		// Later writes fail at once without reaching the stalled writer.
		if _, err := w.Write([]byte("b")); !errors.Is(err, errOutputDetached) {
			t.Fatalf("later write returned %v", err)
		}
		time.Sleep(50 * time.Millisecond)
		if writes := stalled.writes.Load(); writes != 1 {
			t.Fatalf("%d writes reached the stalled writer", writes)
		}
	})
	// The sink's count is kept, with or without its error.
	t.Run("keeps-a-partial-count", func(t *testing.T) {
		broken := errors.New("broken pipe")
		for _, release := range []chan struct{}{nil, make(chan struct{})} {
			w := &detachableWriter{w: funcWriter(func([]byte) (int, error) { return 1, broken }), release: release}
			if n, err := w.Write([]byte("abc")); n != 1 || !errors.Is(err, broken) {
				t.Fatalf("write = %d, %v", n, err)
			}
		}
	})
	// A writer that is never released is written directly, with the caller's bytes.
	t.Run("writes-directly-without-release", func(t *testing.T) {
		p := []byte("abc")
		var got []byte
		w := &detachableWriter{w: funcWriter(func(q []byte) (int, error) { got = q; return len(q), nil })}
		if n, err := w.Write(p); n != 3 || err != nil || &got[0] != &p[0] {
			t.Fatalf("write = %d, %v; sink received a copy", n, err)
		}
	})
	t.Run("returns-write-errors", func(t *testing.T) {
		broken := errors.New("broken pipe")
		w := &detachableWriter{w: funcWriter(func([]byte) (int, error) { return 0, broken }), release: make(chan struct{})}
		if n, err := w.Write([]byte("a")); n != 0 || !errors.Is(err, broken) {
			t.Fatalf("write = %d, %v", n, err)
		}
	})
}

func TestReleaseOutput(t *testing.T) {
	for _, tc := range []struct {
		name            string
		deadline, grace time.Duration
		cancel, stop    bool
		released        bool
	}{
		{"at-deadline", 10 * time.Millisecond, time.Hour, false, false, true},
		{"grace-after-cancellation", time.Hour, 10 * time.Millisecond, true, false, true},
		{"stopped-first", time.Hour, time.Hour, false, true, false},
		{"stopped-during-grace", time.Hour, time.Hour, true, true, false},
		// Cancellation never moves the release past the suite's own deadline.
		{"deadline-before-cancellation-grace", 10 * time.Millisecond, time.Hour, true, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tc.cancel {
				cancel()
			}
			stop, release := make(chan struct{}), make(chan struct{})
			if tc.stop {
				time.AfterFunc(20*time.Millisecond, func() { close(stop) })
			}
			done := make(chan struct{})
			go func() {
				releaseOutput(ctx, tc.deadline, tc.grace, stop, release)
				close(done)
			}()
			select {
			case <-done:
			case <-time.After(10 * time.Second):
				t.Fatal("releaseOutput did not return")
			}
			select {
			case <-release:
				if !tc.released {
					t.Fatal("released after stop")
				}
			default:
				if tc.released {
					t.Fatal("not released")
				}
			}
		})
	}
}

// laterCanceled reports cancellation from its second Err call on.
type laterCanceled struct {
	context.Context
	calls int
}

func (c *laterCanceled) Err() error {
	if c.calls++; c.calls > 1 {
		return context.Canceled
	}
	return nil
}

// Cancellation that arrives while the output is read is not a verdict either.
func TestInterpretCanceledDuringInterpretation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test-output")
	if err := os.WriteFile(path, []byte(fixtureTestOutput), 0o600); err != nil {
		t.Fatal(err)
	}
	results := Results{Interpreter: GoTestJSONInterpreter, GoTestJSON: &GoTestJSONResults{RequiredPackages: []string{contractPackage}}}
	var result SuiteExecution
	err := interpret(&laterCanceled{Context: t.Context()}, "suite", results, interpretedInput{output: &keptOutput{path: path}}, &result)
	catalogCode(t, err, e.CodeTimeout)
	if result.Status != StatusExecutionError || result.Interpreter != "" || !strings.Contains(result.Reason, "canceled while interpreting") {
		t.Fatalf("execution %+v", result)
	}
}

// The suite's declared interpreter decides, found by its name.
func TestInterpretDispatchesByName(t *testing.T) {
	withResultInterpreter(t, "test-report/v1", resultInterpreter{
		check: func(Results) error { return nil },
		decide: func(context.Context, io.Reader, Results) (verdict, error) {
			return verdict{reason: "rejected by the test interpreter"}, nil
		},
	})
	path := filepath.Join(t.TempDir(), "test-output")
	if err := os.WriteFile(path, []byte(fixtureTestOutput), 0o600); err != nil {
		t.Fatal(err)
	}
	var result SuiteExecution
	err := interpret(t.Context(), "suite", Results{Interpreter: "test-report/v1"}, interpretedInput{output: &keptOutput{path: path}}, &result)
	catalogCode(t, err, e.CodeBuildFailed)
	if result.Status != StatusFailed || result.Interpreter != "test-report/v1" || result.Reason != "test-report/v1: rejected by the test interpreter" {
		t.Fatalf("execution %+v", result)
	}
}

// Output that was kept but cannot be read is an execution error, and no
// interpreter decided.
func TestInterpretUnreadableOutput(t *testing.T) {
	var result SuiteExecution
	results := Results{Interpreter: GoTestJSONInterpreter, GoTestJSON: &GoTestJSONResults{RequiredPackages: []string{contractPackage}}}
	err := interpret(t.Context(), "suite", results, interpretedInput{output: &keptOutput{path: t.TempDir()}}, &result)
	catalogCode(t, err, e.CodeBuildFailed)
	if result.Status != StatusExecutionError || result.Interpreter != "" || result.Reason != "suite output could not be read" {
		t.Fatalf("execution %+v", result)
	}
}

// The release deadline saturates rather than overflowing for the longest
// timeout a registration admits.
func TestOutputDeadline(t *testing.T) {
	for _, tc := range []struct{ timeout, grace, want time.Duration }{
		{30 * time.Minute, 10 * time.Second, 30*time.Minute + 10*time.Second},
		{math.MaxInt64, 10 * time.Second, math.MaxInt64},
		{math.MaxInt64 - 10*time.Second, 10 * time.Second, math.MaxInt64},
		{math.MaxInt64 - 10*time.Second - 1, 10 * time.Second, math.MaxInt64 - 1},
	} {
		if got := outputDeadline(tc.timeout, tc.grace); got != tc.want {
			t.Fatalf("outputDeadline(%v, %v) = %v, want %v", tc.timeout, tc.grace, got, tc.want)
		}
	}
}

// drainedPipe returns the writing end of a pipe whose reader keeps everything
// it reads; read returns it once the writer is closed.
func drainedPipe(t *testing.T) (*os.File, func() string) {
	t.Helper()
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reader.Close(); _ = writer.Close() })
	all := make(chan []byte, 1)
	go func() {
		got, _ := io.ReadAll(reader)
		all <- got
	}()
	return writer, func() string {
		_ = writer.Close()
		select {
		case got := <-all:
			return string(got)
		case <-time.After(10 * time.Second):
			t.Fatal("the output pipe was not closed")
			return ""
		}
	}
}

// A suite with the longest timeout a registration admits still forwards and
// interprets its output: the release deadline does not overflow.
func TestExecuteWithTheLongestTimeout(t *testing.T) {
	raw := shippedContract(t)
	if !bytes.Contains(raw, []byte("timeout: 30m\n")) {
		t.Fatal("shipped contract no longer has a 30m timeout")
	}
	root := t.TempDir()
	writeCatalogFile(t, filepath.Join(root, "nvke/nvkectl/contract.yaml"), bytes.Replace(raw, []byte("timeout: 30m\n"), []byte("timeout: 2562047h47m16.854775807s\n"), 1))
	prepared, err := Prepare(t.Context(), root, []string{"nvke/nvkectl/contract"}, "local", nil)
	if err != nil {
		t.Fatal(err)
	}
	bound, _ := boundFixture(t, prepared)
	sink, read := drainedPipe(t)
	result, err := bound.execute(t.Context(), "nvke/nvkectl/contract", ExecuteOptions{WorkspaceRoot: t.TempDir(), Stdout: sink, Stderr: sink}, (&fakeExecutor{t: t}).executor())
	if err != nil || result.Status != StatusPassed {
		t.Fatalf("execution %+v, %v", result, err)
	}
	if got := read(); got != fixtureTestOutput {
		t.Fatalf("forwarded %q", got)
	}
}

// Standard error reaches the shared destination but never the interpreted
// report: a failing event written there does not fail the suite.
func TestExecuteKeepsStandardErrorOutOfTheReport(t *testing.T) {
	const failing = `{"Action":"fail","Package":"command-line-arguments","Test":"TestContract"}` + "\n"
	for _, tc := range []struct {
		name string
		sink func(t *testing.T) (io.Writer, func() string)
	}{
		{"writer", func(*testing.T) (io.Writer, func() string) {
			var buf syncBuffer
			return &buf, buf.String
		}},
		{"file", func(t *testing.T) (io.Writer, func() string) { return drainedPipe(t) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bound, _ := boundFixture(t, preparedFixture(t))
			sink, read := tc.sink(t)
			fake := &fakeExecutor{t: t}
			fake.writers = func(_, stderr io.Writer) { _, _ = io.WriteString(stderr, failing) }
			result, err := bound.execute(t.Context(), "nvke/nvkectl/contract", ExecuteOptions{WorkspaceRoot: t.TempDir(), Stdout: sink, Stderr: sink}, fake.executor())
			if err != nil || result.Status != StatusPassed {
				t.Fatalf("execution %+v, %v", result, err)
			}
			if got := read(); !strings.Contains(got, failing) || !strings.Contains(got, fixtureTestOutput) {
				t.Fatalf("shared destination received %q", got)
			}
		})
	}
}

// syncBuffer is a bytes.Buffer safe for concurrent writes.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.String()
}

// A v2 suite binds an executable of any component, reads its version from
// the named stamp alone, and stages the named member. Lifecycle attributes a
// local Run's executable member under its component's name.
func TestExecuteStagesTheNamedV2Member(t *testing.T) {
	root := registrationFixture(t)
	raw := bytes.Replace(shippedContract(t), []byte("validator-registration/v1"), []byte("validator-registration/v2"), 1)
	raw = bytes.Replace(raw, []byte("    component: nvkectl\n    format: executable\n"),
		[]byte("    component: nvke-tools\n    format: executable\n    versionStamp: BUILD_VERSION\n    member: nvke-tools\n"), 1)
	writeCatalogFile(t, filepath.Join(root, "nvke/nvkectl/contract.yaml"), raw)
	prepared, err := Prepare(t.Context(), root, []string{"nvke/nvkectl/contract"}, "local", nil)
	if err != nil {
		t.Fatal(err)
	}
	run, opened := fixtureRun(), []string{}
	run.payload = fixturePayload
	run.description.Outputs[0].Components = []string{"nvke-tools"}
	run.description.Outputs[0].BuildSubjects[0] = delivery.BuildSubject{Component: "nvke-tools", Digest: payloadDigest(fixturePayload)}
	p := &run.provenance.Outputs[0].Producers[0]
	p.Component = "nvke-tools"
	p.VersionStamps = map[string]string{"BUILD_VERSION": "v2.0.0", "NVKECTL_VERSION": "v1.2.3"}
	p.Members = []provenance.Member{{Name: "LICENSE", Digest: fixtureBuildDigest}, {Name: "nvke-tools", Digest: payloadDigest(fixturePayload)}}
	bound, err := prepared.bind(t.Context(), ".nvkr/runs/build-001", opener(run, &opened))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bound.Close() })
	input := bound.Suites()[0].Inputs["executable"]
	if input.Member != "nvke-tools" || input.Version != "v2.0.0" || input.Component != "nvke-tools" {
		t.Fatalf("v2 binding: %+v", input)
	}
	fake := &fakeExecutor{t: t}
	result, err := bound.execute(t.Context(), "nvke/nvkectl/contract", ExecuteOptions{WorkspaceRoot: t.TempDir()}, fake.executor())
	if err != nil || result.Status != StatusPassed {
		t.Fatalf("v2 execution: %+v, %v", result, err)
	}
	if len(run.members) != 1 || run.members[0] != "nvkectl nvke-tools linux/arm64" {
		t.Fatalf("staged %v", run.members)
	}
	if version, _ := environmentValue(fake.commands[1].Environment, "NVKECTL_ARTIFACT_VERSION"); version != "v2.0.0" {
		t.Fatalf("version reference expanded to %q", version)
	}
}

// v2 requires a source revision only of the test origin's role and a
// toolchain image only of the image's role, and stages exactly the bound member.
func TestV2RolesRequireOnlyTheirFacts(t *testing.T) {
	root := registrationFixture(t)
	raw := bytes.Replace(shippedContract(t), []byte("validator-registration/v1"), []byte("validator-registration/v2"), 1)
	raw = bytes.Replace(raw, []byte("    format: executable\n"), []byte("    format: executable\n    versionStamp: NVKECTL_VERSION\n    member: nvkectl-bin\n"+
		"  tool:\n    output: helper\n    component: helper\n    format: executable\n"), 1)
	writeCatalogFile(t, filepath.Join(root, "nvke/nvkectl/contract.yaml"), raw)
	prepared, err := Prepare(t.Context(), root, []string{"nvke/nvkectl/contract"}, "local", nil)
	if err != nil {
		t.Fatal(err)
	}
	newRun := func() *fakeRun {
		run := fixtureRun()
		run.payload = fixturePayload
		run.description.Outputs[0].BuildSubjects[0].Digest = payloadDigest(fixturePayload)
		run.provenance.Outputs[0].Producers[0].Members = []provenance.Member{{Name: "nvkectl-bin", Digest: payloadDigest(fixturePayload)}}
		helper := fixtureOutput()
		helper.Name, helper.Components = "helper", []string{"helper"}
		// The fake streams one payload for every member.
		helper.BuildSubjects = []delivery.BuildSubject{{Component: "helper", Digest: payloadDigest(fixturePayload)}}
		run.description.Outputs = append(run.description.Outputs, helper)
		// The helper is acquired, with no revision or toolchain image.
		described := fixtureProvenanceOutput()
		described.Name = "helper"
		described.Producers = []provenance.Producer{{Component: "helper", AcquisitionDigest: fixtureSubject,
			Members: []provenance.Member{{Name: "helper", Digest: payloadDigest(fixturePayload)}}}}
		run.provenance.Outputs = append(run.provenance.Outputs, described)
		return run
	}
	run, opened := newRun(), []string{}
	bound, err := prepared.bind(t.Context(), ".nvkr/runs/build-001", opener(run, &opened))
	if err != nil {
		t.Fatal(err)
	}
	result, err := bound.execute(t.Context(), "nvke/nvkectl/contract", ExecuteOptions{WorkspaceRoot: t.TempDir()}, (&fakeExecutor{t: t}).executor())
	_ = bound.Close()
	if err != nil || result.Status != StatusPassed {
		t.Fatalf("execution: %+v, %v", result, err)
	}
	if !slices.Contains(run.members, "nvkectl nvkectl-bin linux/arm64") {
		t.Fatalf("staged %v", run.members)
	}
	// The same acquired producer cannot supply the test origin or the image.
	for _, field := range []string{"testOrigin", "image"} {
		changed := bytes.Replace(raw, []byte(field+":\n  fromInput: executable"), []byte(field+":\n  fromInput: tool"), 1)
		writeCatalogFile(t, filepath.Join(root, "nvke/nvkectl/contract.yaml"), changed)
		prepared, err := Prepare(t.Context(), root, []string{"nvke/nvkectl/contract"}, "local", nil)
		if err != nil {
			t.Fatal(err)
		}
		_, err = prepared.bind(t.Context(), ".nvkr/runs/build-001", opener(newRun(), &opened))
		catalogCode(t, err, e.CodeEngineCapability)
	}
}
