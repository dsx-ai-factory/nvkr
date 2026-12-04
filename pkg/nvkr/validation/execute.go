// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package validation

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"os/signal"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/dsx-ai-factory/nvkr/internal/sourcegit"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/ociclosure"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/lifecycle"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
)

const (
	// inputsPath holds each staged input at <role>/<output> inside the container.
	inputsPath = pipeline.IsolatedInputsPath
	// acquisitionTimeout bounds dependency acquisition separately from the suite timeout.
	acquisitionTimeout = 30 * time.Minute
	maxExecutableBytes = 1 << 30
)

// ExecutionState is how far one suite's execution progressed.
type ExecutionState string

// Execution states.
const (
	ExecutionNotStarted ExecutionState = "not-started"
	ExecutionPreparing  ExecutionState = "preparing"
	ExecutionRunning    ExecutionState = "running"
	ExecutionCompleted  ExecutionState = "completed"
)

// Termination is how the suite command ended.
type Termination string

// Terminations. A suite whose command never started has none, unless
// cancellation stopped its setup. Cancellation means the caller's context
// ended, including through a deadline of its own; timeout means the suite's
// registered timeout elapsed.
const (
	TerminationExited      Termination = "exited"
	TerminationLaunchError Termination = "launch-error"
	TerminationTimeout     Termination = "timeout"
	TerminationCanceled    Termination = "canceled"
)

// SuiteStatus is a suite's verdict.
type SuiteStatus string

// Verdicts.
const (
	StatusPassed         SuiteStatus = "passed"
	StatusFailed         SuiteStatus = "failed"
	StatusExecutionError SuiteStatus = "execution-error"
)

// CleanupState records whether a suite's owned resources were removed.
type CleanupState string

// Cleanup states.
const (
	CleanupNotRequired CleanupState = "not-required"
	CleanupComplete    CleanupState = "complete"
	CleanupFailed      CleanupState = "failed"
)

// SuiteExecution records how one suite's execution ended. Another exit status
// than 0 fails, and a launch error, timeout, cancellation, failed setup or input
// bytes changed during the run are execution errors. At exit 0, a registration's
// declared result interpreter decides between passed and failed, and
// Interpreter names it; without one, exit 0 passes and Interpreter is empty.
// ExitCode is the container runtime's exit status, including 125-127 for a
// launch error, and is nil when none was observed. Cleanup is recorded
// separately from the verdict.
type SuiteExecution struct {
	ID                    string
	State                 ExecutionState
	Termination           Termination
	ExitCode              *int
	StartedAt, FinishedAt time.Time
	Status                SuiteStatus
	Reason                string
	Interpreter           string
	Cleanup               CleanupState
}

// ExecuteOptions configures where a suite works and where its output goes.
type ExecuteOptions struct {
	// WorkspaceRoot receives each suite's private workspace, which is removed
	// after the suite. The root is created if missing.
	WorkspaceRoot string
	// Stdout and Stderr receive the suite's raw output unchanged; nil discards it.
	// Writes must not block indefinitely: output is copied synchronously, so a
	// writer that stops accepting it holds the suite, past its timeout, until
	// the write returns. An *os.File or a buffer meets this.
	Stdout, Stderr io.Writer
}

// suiteExecutor is the source and container execution this package delegates to.
type suiteExecutor struct {
	admitUser    func() error
	importSource func(ctx context.Context, environment []string, directory, repository, commit, tree string, stderr io.Writer) error
	run          func(ctx context.Context, command pipeline.IsolatedCommand, stdout, stderr io.Writer) error
	now          func() time.Time
	// outputLimit bounds the copy of the test command's output kept for its interpreter.
	outputLimit int64
}

// Execute runs one bound suite through the container-command executor: it
// stages the suite's checked inputs, imports its exact test origin, runs the
// optional acquisition command with network and without inputs, then runs the
// command offline with inputs mounted read-only, and finally removes the
// workspace. It refuses to run as root before any work. The returned error is nil only when the suite passed and cleanup
// completed; a suite failure stays primary over a cleanup failure.
func (b *BoundValidation) Execute(ctx context.Context, id string, options ExecuteOptions) (SuiteExecution, error) {
	return b.execute(ctx, id, options, hostExecutor())
}

// hostExecutor runs suites through the host's container runtime.
func hostExecutor() suiteExecutor {
	return suiteExecutor{admitUser: pipeline.AdmitIsolatedCommandUser, importSource: sourcegit.ImportLocal,
		run: pipeline.RunIsolatedCommand, now: time.Now, outputLimit: maxSuiteOutputBytes}
}

func (b *BoundValidation) execute(ctx context.Context, id string, options ExecuteOptions, x suiteExecutor) (SuiteExecution, error) {
	result := SuiteExecution{ID: id, State: ExecutionNotStarted}
	if b == nil || b.run == nil {
		return result, usage("execution requires a bound validation")
	}
	if ctx == nil {
		return result, usage("execution requires context")
	}
	if err := ctx.Err(); err != nil {
		return result, e.Wrap(e.CodeTimeout, err, "validation canceled before execution")
	}
	index := slices.IndexFunc(b.suites, func(s BoundSuite) bool { return s.ID == id })
	if index < 0 {
		return result, e.New(e.CodeUsage, "suite %q is not bound", id)
	}
	if !pathText(options.WorkspaceRoot) {
		return result, usage("execution requires a workspace root")
	}
	// Container mounts need absolute host paths.
	root, err := filepath.Abs(options.WorkspaceRoot)
	if err != nil {
		return result, e.Wrap(e.CodeUsage, err, "resolving workspace root")
	}
	options.WorkspaceRoot = root
	// Suites never run as root; refuse before staging, fetching or containers.
	if err := x.admitUser(); err != nil {
		return result, err
	}
	if options.Stdout == nil {
		options.Stdout = io.Discard
	}
	if options.Stderr == nil {
		options.Stderr = io.Discard
	}
	suite := b.suites[index]
	var suiteErr error
	err = b.run.WithDiagnosticOperation(ctx, func(operation context.Context, _ lifecycle.LocalDiagnosticDescription) error {
		result.State, result.StartedAt = ExecutionPreparing, x.now()
		suiteErr = b.runSuite(operation, suite, options, x, &result)
		result.State, result.FinishedAt = ExecutionCompleted, x.now()
		return nil
	})
	if result.State == ExecutionNotStarted {
		return result, err
	}
	if err != nil && result.Status == StatusPassed {
		// The Run was not held intact through the whole suite: a pass cannot stand,
		// even when cleanup also failed. Other verdicts keep their own status.
		result.Status, result.Reason = StatusExecutionError, "bound Run was not held through the suite: "+err.Error()
	}
	if suiteErr != nil {
		return result, suiteErr
	}
	return result, err
}

// runSuite records the verdict in result and returns the suite's coded error.
// Cleanup runs on every path once the workspace exists.
func (b *BoundValidation) runSuite(ctx context.Context, suite BoundSuite, options ExecuteOptions, x suiteExecutor, result *SuiteExecution) (returnErr error) {
	result.Cleanup = CleanupNotRequired
	if err := os.MkdirAll(options.WorkspaceRoot, 0o700); err != nil {
		return setupFailure(ctx, result, e.Wrap(e.CodeBuildFailed, err, "creating validation workspace root"))
	}
	workspace, err := os.MkdirTemp(options.WorkspaceRoot, "suite-")
	if err != nil {
		return setupFailure(ctx, result, e.Wrap(e.CodeBuildFailed, err, "creating private validation workspace"))
	}
	// A container that could not be confirmed removed is a cleanup failure; the
	// run's own error stays primary.
	containerLeft := false
	run := func(command pipeline.IsolatedCommand, stdout, stderr io.Writer) error {
		err := x.run(ctx, command, stdout, stderr)
		containerLeft = containerLeft || errors.Is(err, pipeline.ErrContainerNotRemoved)
		return err
	}
	defer func() {
		removeErr := removeWorkspace(workspace, containerLeft)
		switch {
		case removeErr != nil:
			result.Cleanup = CleanupFailed
			if returnErr == nil {
				returnErr = e.Wrap(e.CodeBuildFailed, removeErr, "removing validation workspace")
			}
		case containerLeft:
			result.Cleanup = CleanupFailed
			if returnErr == nil {
				returnErr = e.New(e.CodeBuildFailed, "suite container was not confirmed removed")
			}
		default:
			result.Cleanup = CleanupComplete
		}
	}()
	cache := filepath.Join(workspace, "cache")
	if err := os.Mkdir(cache, 0o700); err != nil {
		return setupFailure(ctx, result, e.Wrap(e.CodeBuildFailed, err, "creating validation cache"))
	}
	staged, err := b.stageInputs(ctx, suite, filepath.Join(workspace, "inputs"))
	if err != nil {
		return setupFailure(ctx, result, err)
	}
	source := filepath.Join(workspace, "source")
	if err := x.importSource(ctx, os.Environ(), source, suite.TestOrigin.Repository, suite.TestOrigin.Commit, suite.TestOrigin.Tree, options.Stderr); err != nil {
		return setupFailure(ctx, result, codedAs(err, e.CodeFetchFailed, "importing test origin"))
	}
	if info, err := os.Stat(filepath.Join(source, filepath.FromSlash(suite.WorkingDirectory))); err != nil || !info.IsDir() {
		return setupFailure(ctx, result, e.New(e.CodeEngineCapability, "test origin has no working directory %q", suite.WorkingDirectory))
	}
	references := map[string]string{}
	for role, input := range suite.Inputs {
		references["inputs."+role+".path"] = path.Join(inputsPath, role, input.Output)
		references["inputs."+role+".version"] = input.Version
	}
	environment := make([]string, 0, len(suite.Environment))
	for _, name := range slices.Sorted(maps.Keys(suite.Environment)) {
		environment = append(environment, name+"="+substitute(suite.Environment[name], references))
	}
	command := pipeline.IsolatedCommand{Image: suite.Image, Platform: suite.Platform, Source: source, Cache: cache,
		WorkingDirectory: suite.WorkingDirectory, Environment: environment}
	if suite.Acquisition != nil {
		acquire := command
		acquire.Command, acquire.Timeout = substituteAll(suite.Acquisition.Command, references), acquisitionTimeout
		if err := run(acquire, options.Stdout, options.Stderr); err != nil {
			return setupFailure(ctx, result, codedAs(err, e.CodeBuildFailed, "acquisition command failed"))
		}
	}
	timeout, err := time.ParseDuration(suite.Timeout)
	if err != nil {
		return setupFailure(ctx, result, e.Wrap(e.CodeInternal, err, "admitted suite timeout"))
	}
	test := command
	test.Offline, test.Timeout = true, timeout
	test.Command = substituteAll(suite.Command, references)
	for _, role := range slices.Sorted(maps.Keys(staged)) {
		test.Inputs = append(test.Inputs, pipeline.IsolatedMount{Source: staged[role], Target: path.Join(inputsPath, role, suite.Inputs[role].Output)})
	}
	// With a declared interpreter, the raw output is also kept in the workspace,
	// up to a limit, to interpret after exit 0.
	stdout, stderr := options.Stdout, options.Stderr
	output := &keptOutput{path: filepath.Join(workspace, "test-output"), left: x.outputLimit}
	if suite.Results != nil {
		file, err := os.OpenFile(output.path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return setupFailure(ctx, result, e.Wrap(e.CodeBuildFailed, err, "creating suite output file"))
		}
		defer func() { _ = file.Close() }()
		output.file = file
		// This process now copies the suite's output itself. A reader of standard
		// output or error that goes away would otherwise end it with SIGPIPE before
		// cleanup; while the suite runs, a broken pipe is a write error instead.
		brokenPipe := make(chan os.Signal, 1)
		signal.Notify(brokenPipe, syscall.SIGPIPE)
		defer signal.Stop(brokenPipe)
		// One writer passed as both streams is no longer recognized by os/exec
		// once stdout is wrapped, so its copies are serialized here.
		if stdout != nil && stdout == stderr {
			shared := &lockedWriter{w: stdout}
			stdout, stderr = shared, shared
		}
		stdout = io.MultiWriter(stdout, output)
	}
	result.State = ExecutionRunning
	verdictErr := processVerdict(run(test, stdout, stderr), result)
	if verdictErr == nil && suite.Results != nil {
		verdictErr = interpret(ctx, suite.ID, *suite.Results, output, result)
	}
	for _, role := range slices.Sorted(maps.Keys(staged)) {
		digest, err := fileDigest(ctx, staged[role])
		switch {
		case errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded):
			// Cancellation stops the recheck; it is not evidence of changed bytes.
			if result.Status != StatusPassed {
				return verdictErr
			}
			result.Status, result.Reason = StatusExecutionError, "canceled while rechecking inputs"
			return e.Wrap(e.CodeTimeout, ctx.Err(), "rechecking suite %q inputs canceled", suite.ID)
		case err != nil:
			result.Status, result.Reason = StatusExecutionError, fmt.Sprintf("input %q could not be rechecked after execution", role)
			return e.Wrap(e.CodeVerifyFailed, err, "rechecking suite %q input %q", suite.ID, role)
		case digest != suite.Inputs[role].Digest:
			result.Status, result.Reason = StatusExecutionError, fmt.Sprintf("input %q bytes changed during execution", role)
			return e.New(e.CodeVerifyFailed, "suite %q input %q bytes changed during execution", suite.ID, role)
		}
	}
	return verdictErr
}

// removeWorkspace removes everything a suite left. Its commands ran as this
// user, so they may have left read-only directories (Go's module cache does
// without -modcacherw); owner write and search permission is restored first.
// Symlinks are never followed. A container that may still be running could
// swap entries, so permissions are left alone when one was not confirmed removed.
func removeWorkspace(workspace string, containerLeft bool) error {
	if !containerLeft {
		_ = filepath.WalkDir(workspace, func(path string, entry fs.DirEntry, err error) error {
			if err != nil || !entry.IsDir() {
				return nil
			}
			if info, err := entry.Info(); err == nil && info.Mode().Perm()&0o700 != 0o700 {
				_ = os.Chmod(path, info.Mode().Perm()|0o700)
			}
			return nil
		})
	}
	return os.RemoveAll(workspace)
}

// stageInputs writes each input's checked executable to <dir>/<role>/<output>,
// read-only, and requires its bytes to be the bound build subject.
func (b *BoundValidation) stageInputs(ctx context.Context, suite BoundSuite, dir string) (map[string]string, error) {
	staged := map[string]string{}
	for _, role := range slices.Sorted(maps.Keys(suite.Inputs)) {
		input := suite.Inputs[role]
		if err := os.MkdirAll(filepath.Join(dir, role), 0o700); err != nil {
			return nil, e.Wrap(e.CodeBuildFailed, err, "creating input directory")
		}
		file := filepath.Join(dir, role, input.Output)
		destination, err := os.OpenFile(file, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o555)
		if err != nil {
			return nil, e.Wrap(e.CodeBuildFailed, err, "staging input %q", role)
		}
		hash := sha256.New()
		member, writeErr := b.run.WriteExecutableMember(ctx, input.Output, input.Component, input.Platform, maxExecutableBytes, io.MultiWriter(destination, hash))
		closeErr := destination.Close()
		if writeErr != nil {
			return nil, codedAs(writeErr, e.CodeVerifyFailed, "staging input %q", role)
		}
		if closeErr != nil {
			return nil, e.Wrap(e.CodeBuildFailed, closeErr, "staging input %q", role)
		}
		if member.PayloadDigest != input.Digest || "sha256:"+hex.EncodeToString(hash.Sum(nil)) != input.Digest {
			return nil, e.New(e.CodeVerifyFailed, "staged input %q is not the bound build subject", role)
		}
		staged[role] = file
	}
	return staged, nil
}

// lockedWriter serializes writes to one writer shared by stdout and stderr.
type lockedWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

// keptOutput keeps at most left bytes of the test command's output. Beyond
// that it stops keeping output and records the overflow, without failing the
// write, so the output stream itself is unaffected.
type keptOutput struct {
	path     string
	file     io.Writer
	left     int64
	overflow bool
}

func (k *keptOutput) Write(p []byte) (int, error) {
	if k.overflow || int64(len(p)) > k.left {
		k.overflow = true
		return len(p), nil
	}
	k.left -= int64(len(p))
	return k.file.Write(p)
}

// interpret lets the declared interpreter decide the verdict of a suite whose
// command exited 0. Cancellation by the time interpretation ends is an
// execution error, not a verdict.
func interpret(ctx context.Context, id string, results Results, output *keptOutput, result *SuiteExecution) error {
	if output.overflow {
		result.Status, result.Reason = StatusExecutionError, "suite output exceeded the kept output limit"
		return e.New(e.CodeBuildFailed, "suite %q output exceeded the kept output limit", id)
	}
	file, err := os.Open(output.path)
	if err != nil {
		result.Status, result.Reason = StatusExecutionError, "suite output could not be read"
		return e.Wrap(e.CodeBuildFailed, err, "reading suite %q output", id)
	}
	defer func() { _ = file.Close() }()
	reason := interpretGoTestJSON(file, results.RequiredPackages)
	if err := ctx.Err(); err != nil {
		result.Status, result.Reason = StatusExecutionError, "canceled while interpreting results"
		return e.Wrap(e.CodeTimeout, err, "interpreting suite %q results canceled", id)
	}
	result.Interpreter = results.Interpreter
	if reason != "" {
		result.Status, result.Reason = StatusFailed, results.Interpreter+": "+reason
		return e.New(e.CodeBuildFailed, "suite %q results rejected by %s", id, results.Interpreter)
	}
	return nil
}

// processVerdict maps the suite command's outcome to a verdict. The container
// runtime exits 125-127 when it could not launch the command, and a suite's own
// use of those statuses cannot be told apart, so they are launch errors.
func processVerdict(err error, result *SuiteExecution) error {
	if err == nil {
		code := 0
		result.Termination, result.ExitCode, result.Status = TerminationExited, &code, StatusPassed
		return nil
	}
	result.Status = StatusExecutionError
	var status *exec.ExitError
	var coded *e.Error
	switch {
	case errors.As(err, &status) && status.ExitCode() > 0 && (status.ExitCode() < 125 || status.ExitCode() > 127):
		code := status.ExitCode()
		result.Termination, result.ExitCode, result.Status = TerminationExited, &code, StatusFailed
		result.Reason = fmt.Sprintf("suite command exited with status %d", code)
		return codedAs(err, e.CodeBuildFailed, "suite command failed")
	case errors.As(err, &coded) && coded.Code == e.CodeTimeout && errors.Is(err, pipeline.ErrCommandTimedOut):
		// The suite's own timeout fired first; a later cancellation does not change it.
		result.Termination, result.Reason = TerminationTimeout, "suite command exceeded its timeout"
	case errors.As(err, &coded) && coded.Code == e.CodeTimeout:
		result.Termination, result.Reason = TerminationCanceled, "suite command canceled"
	default:
		result.Termination, result.Reason = TerminationLaunchError, "suite command could not be launched or its output delivered: "+err.Error()
		if errors.As(err, &status) && status.ExitCode() > 0 {
			code := status.ExitCode()
			result.ExitCode = &code
		}
	}
	return codedAs(err, e.CodeBuildFailed, "suite command failed")
}

// setupFailure records a failure before the suite command ran. Setup is
// recorded as canceled only when the caller's cancellation or deadline stopped
// it: a setup command that failed or hit its own timeout keeps that outcome even
// when the caller cancels during its cleanup.
func setupFailure(ctx context.Context, result *SuiteExecution, err error) error {
	result.Status, result.Reason = StatusExecutionError, "setup failed: "+err.Error()
	stopped := errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
	if ctx.Err() != nil && stopped && !errors.Is(err, pipeline.ErrCommandTimedOut) {
		result.Termination = TerminationCanceled
	}
	return err
}

// codedAs keeps a coded error's code and wraps an uncoded one with code.
func codedAs(err error, code e.Code, format string, args ...any) error {
	var coded *e.Error
	if errors.As(err, &coded) {
		return err
	}
	return e.Wrap(code, err, format, args...)
}

// substitute replaces each admitted ${inputs.<role>.path|version} reference as
// plain text; loading refused every other ${ text.
func substitute(value string, references map[string]string) string {
	var output strings.Builder
	for {
		start := strings.Index(value, "${")
		if start < 0 {
			return output.String() + value
		}
		end := strings.IndexByte(value[start:], '}')
		if end < 0 {
			return output.String() + value
		}
		output.WriteString(value[:start])
		output.WriteString(references[value[start+2:start+end]])
		value = value[start+end+1:]
	}
}

func substituteAll(values []string, references map[string]string) []string {
	result := make([]string, 0, len(values))
	for _, value := range values {
		result = append(result, substitute(value, references))
	}
	return result
}

func fileDigest(ctx context.Context, file string) (string, error) {
	f, err := os.Open(file)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	hash := sha256.New()
	if _, err := ociclosure.CopyContext(ctx, hash, f); err != nil {
		return "", err
	}
	return "sha256:" + hex.EncodeToString(hash.Sum(nil)), nil
}
