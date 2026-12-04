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
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/lifecycle"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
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
	// outputLimit overrides the kept test output limit when set.
	outputLimit int64
	// cancel cancels the execution's context, when the test provides one.
	cancel context.CancelFunc
	// writers, if set, is called with the writers each command receives.
	writers func(stdout, stderr io.Writer)
}

func (f *fakeExecutor) admitUser() error { return f.userErr }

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
	limit := f.outputLimit
	if limit == 0 {
		limit = maxSuiteOutputBytes
	}
	return suiteExecutor{admitUser: f.admitUser, importSource: f.importSource, run: f.run, now: f.now, outputLimit: limit}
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
		for name, want := range map[string]string{"NVKECTL": "/inputs/executable/nvkectl", "NVKECTL_EXPECTED_VERSION": "v1.2.3",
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
	prepared, err := Prepare(t.Context(), root, []string{"nvke/nvkectl/contract"}, "local")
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
	declaration := []byte("results:\n  interpreter: go-test-json/v1\n  requiredPackages: [command-line-arguments]\n")
	if !bytes.Contains(raw, declaration) {
		t.Fatal("shipped contract no longer declares its interpreter")
	}
	root := t.TempDir()
	writeCatalogFile(t, filepath.Join(root, "nvke/nvkectl/contract.yaml"), bytes.Replace(raw, declaration, nil, 1))
	prepared, err := Prepare(t.Context(), root, []string{"nvke/nvkectl/contract"}, "local")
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

func TestHostExecutorBoundsKeptOutput(t *testing.T) {
	if limit := hostExecutor().outputLimit; limit != maxSuiteOutputBytes {
		t.Fatalf("host executor keeps up to %d bytes, want %d", limit, maxSuiteOutputBytes)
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
