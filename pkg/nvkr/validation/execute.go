// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package validation

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"math"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/dsx-ai-factory/nvkr/internal/sourcegit"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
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
// Interpreter names it once it decides; without one, exit 0 passes. Interpreter
// is empty when no interpreter decided. Skipped lists the first skipped tests
// the interpreter recorded, and SkippedCount how many it found.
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
	Skipped               []SkippedTest
	SkippedCount          int
	// Report names the report the suite wrote, when its interpreter reads one
	// and the command exited, with status 0 or with a failing status. After a
	// failing status the report is recorded and retained but not interpreted.
	Report  *SuiteReport
	Cleanup CleanupState
}

// SuiteReport identifies the exact bytes of a report: Digest is sha256:<hex>
// and ByteLength their count.
type SuiteReport struct {
	Name       string
	Digest     string
	ByteLength int64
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
	// ReportsOut, when set, is an existing directory that receives a copy of the
	// report an interpreter read, under the name the registration declares. The
	// copy is created exclusively. A suite whose report cannot be copied is an
	// execution error, since its result would name bytes nobody can fetch.
	ReportsOut string
}

// admitLocalImage admits a toolchain image for the local test environment now
// (ADR-24 §3): a registry image already in Docker with its pinned bytes for the
// suite's platform, or pulled for that platform with the caller's Docker
// configuration; a measured local image only if it is present. Docker may run
// the suite's platform under emulation.
func admitLocalImage(ctx context.Context, image, platform string) error {
	_, err := prepareImage(ctx, image, platform, imageRoute(image))
	return err
}

// prepareImage is the container runtime's admission; tests replace it.
var prepareImage = pipeline.PrepareEmulatedContainerImage

// imageRoute is how a missing toolchain image may be materialized: a registry
// reference is pinned by digest and may be pulled; a bare digest is a measured
// local image that cannot be.
func imageRoute(image string) pipeline.ImageAccess {
	if canonical.IsDigest(image) {
		return pipeline.ImageMeasuredLocal
	}
	return pipeline.ImageAnonymous
}

// suiteExecutor is the source and container execution this package delegates to.
type suiteExecutor struct {
	admitUser func() error
	// admitImage admits the suite's toolchain image for this environment now,
	// regardless of how the producing Run was admitted (ADR-24 §3).
	admitImage   func(ctx context.Context, image, platform string) error
	importSource func(ctx context.Context, environment []string, directory, repository, commit, tree string, stderr io.Writer) error
	run          func(ctx context.Context, command pipeline.IsolatedCommand, stdout, stderr io.Writer) error
	now          func() time.Time
	// outputLimit bounds the copy of the test command's output kept for its interpreter.
	outputLimit int64
	// outputGrace bounds how long output forwarding may stall after the suite's deadline or cancellation.
	outputGrace time.Duration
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
	return suiteExecutor{admitUser: pipeline.AdmitIsolatedCommandUser, admitImage: admitLocalImage, importSource: sourcegit.ImportLocal,
		run: pipeline.RunIsolatedCommand, now: time.Now, outputLimit: maxSuiteOutputBytes, outputGrace: outputStallGrace}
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
	// The image is admitted before any input is staged or source imported.
	if err := x.admitImage(ctx, suite.Image, suite.Platform); err != nil {
		if coded := (*e.Error)(nil); errors.As(err, &coded) {
			err = keepCode(err, "admitting toolchain image %s", suite.Image)
		} else {
			err = e.Wrap(e.CodePreflightFailed, err, "admitting toolchain image %s", suite.Image)
		}
		return setupFailure(ctx, result, err)
	}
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
	references := suiteReferences(suite.Registration, suite.ParameterValues, suite.versions())
	command := pipeline.IsolatedCommand{Image: suite.Image, Platform: suite.Platform, Source: source, Cache: cache,
		WorkingDirectory: suite.WorkingDirectory, Environment: suiteEnvironment(suite.Registration, references)}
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
		test.Inputs = append(test.Inputs, pipeline.IsolatedMount{Source: staged[role].path, Target: path.Join(inputsPath, role, suite.Inputs[role].Output)})
	}
	// An interpreter that reads a report gets a fresh directory that only the
	// test command writes, never the cache acquisition also writes, so a report
	// left by an earlier phase cannot pass for the suite's.
	var interpreter resultInterpreter
	if suite.Results != nil {
		interpreter = resultInterpreters[suite.Results.Interpreter]
	}
	if interpreter.report != nil {
		test.Reports = filepath.Join(workspace, "reports")
		if err := os.Mkdir(test.Reports, 0o700); err != nil {
			return setupFailure(ctx, result, e.Wrap(e.CodeBuildFailed, err, "creating the suite report directory"))
		}
	}
	// With an interpreter that reads standard output, the raw output is also
	// kept in the workspace, up to a limit, to interpret after exit 0.
	stdout, stderr := options.Stdout, options.Stderr
	output := &keptOutput{path: filepath.Join(workspace, "test-output"), left: x.outputLimit}
	var copies []*copiedOutput
	if suite.Results != nil && interpreter.report == nil {
		file, err := os.OpenFile(output.path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return setupFailure(ctx, result, e.Wrap(e.CodeBuildFailed, err, "creating suite output file"))
		}
		defer func() { _ = file.Close() }()
		output.file = file
		// This process now forwards the suite's output itself rather than handing
		// the caller's writers to the runtime. A file is written through this
		// process's own descriptor for it, as the runtime process wrote it: a
		// reader that goes away is then a write error rather than a fatal
		// SIGPIPE, which Go raises only for descriptors 1 and 2, and the
		// caller's file is never held by a write of the suite's.
		forward := &detachableWriter{w: stdout}
		shared := sameWriter(stdout, stderr)
		if file, isFile := stdout.(*os.File); isFile {
			own, err := ownOutput(file)
			if err != nil {
				return setupFailure(ctx, result, e.Wrap(e.CodeBuildFailed, err, "opening the suite output file"))
			}
			// Closing it interrupts and waits for a write still blocked on a
			// non-blocking descriptor, which a Linux pipe always is here; on a
			// blocking descriptor the close completes when that write ends.
			defer func() { _ = own.Close() }()
			forward.w = own
			// A reader that stops reading cannot hold the suite past its deadline
			// or the caller's cancellation by more than the stall grace. Other
			// writers are written synchronously, as os/exec writes them.
			release, stop := make(chan struct{}), make(chan struct{})
			forward.release = release
			var watch sync.WaitGroup
			watch.Go(func() { releaseOutput(ctx, outputDeadline(timeout, x.outputGrace), x.outputGrace, stop, release) })
			defer func() {
				close(stop)
				watch.Wait()
			}()
			// The command writes to pipes this process copies from under the
			// same release, rather than handing os/exec writers to copy: its
			// WaitDelay would otherwise cut off a reader that pauses as the
			// command exits. Standard error, when it shares the file, has its
			// own pipe so that it is never interpreted.
			out, err := copyOutput(io.MultiWriter(forward, output), release)
			if err != nil {
				return setupFailure(ctx, result, e.Wrap(e.CodeBuildFailed, err, "creating the suite output pipe"))
			}
			// On a setup failure below, the copy still ends before return.
			defer func() { _ = out.finish() }()
			copies = append(copies, out)
			stdout = out.w
			if shared {
				errs, err := copyOutput(forward, release)
				if err != nil {
					return setupFailure(ctx, result, e.Wrap(e.CodeBuildFailed, err, "creating the suite output pipe"))
				}
				defer func() { _ = errs.finish() }()
				copies = append(copies, errs)
				stderr = errs.w
			}
		} else {
			// One writer passed as both streams, which os/exec would copy through
			// one pipe, is forwarded through one writer that serializes its writes.
			if shared {
				stderr = forward
			}
			stdout = io.MultiWriter(forward, output)
		}
	}
	result.State = ExecutionRunning
	runErr := run(test, stdout, stderr)
	// The output counts as delivered only once every copy has ended.
	var deliveryErr error
	for _, c := range copies {
		if err := c.finish(); err != nil && deliveryErr == nil {
			deliveryErr = err
		}
	}
	verdictErr := processVerdict(runErr, result)
	failedByExit := verdictErr != nil && result.Status == StatusFailed
	// Undelivered output never replaces a process failure. After exit 0 it is an
	// execution error that keeps the observed exit status, and output abandoned
	// at the deadline or the caller's cancellation is a timeout.
	if verdictErr == nil && deliveryErr != nil {
		code := e.CodeBuildFailed
		if errors.Is(deliveryErr, errOutputDetached) {
			code = e.CodeTimeout
		}
		result.Status, result.Reason = StatusExecutionError, "suite output could not be delivered: "+deliveryErr.Error()
		verdictErr = e.Wrap(code, deliveryErr, "delivering suite %q output", suite.ID)
	}
	if verdictErr == nil && suite.Results != nil {
		verdictErr = interpret(ctx, suite.ID, *suite.Results, interpretedInput{output: output, reports: test.Reports, retain: options.ReportsOut, limit: x.outputLimit}, result)
	}
	// A command that exited with a failing status failed by that status, and its
	// report is not interpreted. It is still recorded and retained, because the
	// failing tests it names are what a reader of a failed run needs. A report that
	// cannot be read or copied is not recorded, so the suite stays failed and its
	// reason says why.
	if failedByExit && suite.Results != nil {
		if interpreter := resultInterpreters[suite.Results.Interpreter]; interpreter.report != nil {
			input := interpretedInput{reports: test.Reports, retain: options.ReportsOut, limit: x.outputLimit}
			file, report, _, reason, err := readReport(suite.ID, interpreter.report(*suite.Results), input)
			switch {
			case err != nil:
				result.Reason += ", and its " + strings.TrimPrefix(reason, "suite ")
			case file != nil:
				_ = file.Close()
				result.Report = &report
			}
		}
	}
	for _, role := range slices.Sorted(maps.Keys(staged)) {
		digest, err := fileDigest(ctx, staged[role].path)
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
		case digest != staged[role].digest:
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

// stageInputs writes each input to <dir>/<role>/<output>, read-only: an
// executable whose bytes must be the bound build subject, or an image archive
// that must hold the bound manifest. It returns each file's digest, which the
// recheck after execution compares.
func (b *BoundValidation) stageInputs(ctx context.Context, suite BoundSuite, dir string) (map[string]stagedInput, error) {
	staged := map[string]stagedInput{}
	for _, role := range slices.Sorted(maps.Keys(suite.Inputs)) {
		input := suite.Inputs[role]
		if err := os.MkdirAll(filepath.Join(dir, role), 0o700); err != nil {
			return nil, e.Wrap(e.CodeBuildFailed, err, "creating input directory")
		}
		file := filepath.Join(dir, role, input.Output)
		stage := b.stageExecutable
		if input.Format == lifecycle.OutputOCI {
			stage = b.stageImage
		}
		digest, err := stage(ctx, role, input, file)
		if err != nil {
			return nil, err
		}
		staged[role] = stagedInput{path: file, digest: digest}
	}
	return staged, nil
}

// stagedInput is a staged input file and the SHA-256 of its exact bytes, which
// the recheck after execution compares.
type stagedInput struct {
	path, digest string
}

// stageExecutable writes the bound member, which must be the bound build subject.
func (b *BoundValidation) stageExecutable(ctx context.Context, role string, input BoundInput, file string) (string, error) {
	destination, err := os.OpenFile(file, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o555)
	if err != nil {
		return "", e.Wrap(e.CodeBuildFailed, err, "staging input %q", role)
	}
	hash := sha256.New()
	member, writeErr := b.run.WriteExecutableMember(ctx, input.Output, input.Member, input.Platform, maxExecutableBytes, io.MultiWriter(destination, hash))
	closeErr := destination.Close()
	if writeErr != nil {
		return "", codedAs(writeErr, e.CodeVerifyFailed, "staging input %q", role)
	}
	if closeErr != nil {
		return "", e.Wrap(e.CodeBuildFailed, closeErr, "staging input %q", role)
	}
	if member.PayloadDigest != input.Digest || "sha256:"+hex.EncodeToString(hash.Sum(nil)) != input.Digest {
		return "", e.New(e.CodeVerifyFailed, "staged input %q is not the bound build subject", role)
	}
	return input.Digest, nil
}

// stageImage writes the bound image as a single-platform OCI archive named by
// its version tag; the archive must hold the bound manifest digest.
func (b *BoundValidation) stageImage(ctx context.Context, role string, input BoundInput, file string) (string, error) {
	archive, err := b.run.WriteImageArchive(ctx, input.Output, input.Platform, imageArchiveName(input.Output, input.Version), file)
	if err != nil {
		return "", codedAs(err, e.CodeVerifyFailed, "staging input %q", role)
	}
	if archive.ManifestDigest != input.Digest || archive.Platform != input.Platform {
		return "", e.New(e.CodeVerifyFailed, "staged input %q is not the bound image", role)
	}
	// The suite reads the archive as the host user; nothing may change it.
	if err := os.Chmod(file, 0o444); err != nil {
		return "", e.Wrap(e.CodeBuildFailed, err, "staging input %q", role)
	}
	digest, err := fileDigest(ctx, file)
	if err != nil {
		return "", codedAs(err, e.CodeVerifyFailed, "staging input %q", role)
	}
	if digest != archive.ArchiveDigest {
		return "", e.New(e.CodeVerifyFailed, "staged input %q archive changed while staging", role)
	}
	return digest, nil
}

// outputStallGrace bounds how long forwarding the suite's output may stall
// after its deadline or the caller's cancellation.
const outputStallGrace = 10 * time.Second

var errOutputDetached = errors.New("suite output reader stalled past the suite's deadline")

// copiedOutput is a pipe the suite command writes to and this process copies
// to dst. A copy that stops early closes the pipe, so the command's further
// writes fail rather than block, as os/exec arranges for its own copies.
type copiedOutput struct {
	w        *os.File
	done     chan struct{}
	err      error
	once     sync.Once
	released atomic.Bool
	watch    sync.WaitGroup
}

// copyOutput starts copying a new pipe to dst until the command's end of it
// closes, dst fails, or release abandons the output, which also ends a read
// that is still waiting.
func copyOutput(dst io.Writer, release <-chan struct{}) (*copiedOutput, error) {
	r, w, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	c := &copiedOutput{w: w, done: make(chan struct{})}
	c.watch.Go(func() {
		defer close(c.done)
		_, err := io.Copy(dst, r)
		_ = r.Close()
		// A read cut off at release, or a write the forwarding writer
		// abandoned, is detached output rather than a broken destination.
		if err != nil && c.released.Load() && !errors.Is(err, errOutputDetached) {
			err = fmt.Errorf("%w: %w", errOutputDetached, err)
		}
		c.err = err
	})
	c.watch.Go(func() {
		select {
		case <-release:
			c.released.Store(true)
			_ = r.Close()
		case <-c.done:
		}
	})
	return c, nil
}

// finish closes this process's end of the pipe and waits for the copy, which
// ends once the command's copies of that end are closed, or at release.
func (c *copiedOutput) finish() error {
	c.once.Do(func() { _ = c.w.Close() })
	c.watch.Wait()
	return c.err
}

// outputDeadline is the suite's timeout plus the stall grace, saturated rather
// than overflowing for the longest timeout a registration admits.
func outputDeadline(timeout, grace time.Duration) time.Duration {
	if timeout > math.MaxInt64-grace {
		return math.MaxInt64
	}
	return timeout + grace
}

// releaseOutput closes release once deadline passes, or grace after ctx is
// done if that is sooner, unless stop is closed first.
func releaseOutput(ctx context.Context, deadline, grace time.Duration, stop <-chan struct{}, release chan<- struct{}) {
	end := time.Now().Add(deadline)
	timer := time.NewTimer(deadline)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-ctx.Done():
		// Cancellation never moves the release past the deadline.
		timer.Reset(min(grace, time.Until(end)))
		select {
		case <-timer.C:
		case <-stop:
			return
		}
	case <-stop:
		return
	}
	close(release)
}

// detachableWriter forwards writes to w one at a time. Once release is closed,
// a write still blocked on w is abandoned, and it and every later write fail
// with errOutputDetached without reaching w. The abandoned write's goroutine
// stays blocked on w, which nothing here can interrupt, but the suite can end
// and be cleaned up. A nil release never abandons a write.
type detachableWriter struct {
	w       io.Writer
	release <-chan struct{}
	mu      sync.Mutex
}

func (d *detachableWriter) Write(p []byte) (int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.release == nil {
		return d.w.Write(p)
	}
	select {
	case <-d.release:
		return 0, errOutputDetached
	default:
	}
	// The write runs on its own copy, which an abandoned write keeps.
	buf := slices.Clone(p)
	type written struct {
		n   int
		err error
	}
	done := make(chan written, 1)
	go func() {
		n, err := d.w.Write(buf)
		done <- written{n, err}
	}()
	select {
	case w := <-done:
		return w.n, w.err
	case <-d.release:
		return 0, errOutputDetached
	}
}

// ownOutput returns this process's own descriptor for the caller's output
// file, numbered above standard error and closed on exec. ownDescriptor
// decides how it is obtained on each platform.
func ownOutput(file *os.File) (*os.File, error) {
	conn, err := file.SyscallConn()
	if err != nil {
		return nil, err
	}
	var fd int
	var ownErr error
	err = conn.Control(func(original uintptr) {
		fd, ownErr = ownDescriptor(int(original))
	})
	if err := cmp.Or(err, ownErr); err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), file.Name()), nil
}

// sameWriter reports whether a and b are one writer, as os/exec decides it,
// without panicking on writers whose type cannot be compared.
func sameWriter(a, b io.Writer) (same bool) {
	defer func() {
		if recover() != nil {
			same = false
		}
	}()
	return a == b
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

// interpretedInput is what an interpreter may read: the kept standard output,
// or a report in the test command's report directory, each up to limit bytes.
type interpretedInput struct {
	output  *keptOutput
	reports string
	// retain is the directory that receives a copy of the report, or "".
	retain string
	limit  int64
}

// errReportOverLimit marks a report larger than the kept output limit.
var errReportOverLimit = errors.New("suite report exceeded the kept output limit")

// openReport opens the named report in dir without following a link out of
// it. A missing report is reported as missing, not as an error; anything but
// a regular file within the limit is an error.
func openReport(dir, name string, limit int64) (file *os.File, missing bool, err error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = root.Close() }()
	info, err := root.Lstat(name)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, true, nil
	case err != nil:
		return nil, false, err
	case !info.Mode().IsRegular():
		return nil, false, fmt.Errorf("report %s is not a regular file", name)
	case info.Size() > limit:
		return nil, false, errReportOverLimit
	}
	file, err = root.Open(name)
	return file, false, err
}

// reportFailure is a report that could not be read or copied: verb is the word
// the reason uses ("read" or "retained") and cause the underlying error.
type reportFailure struct {
	verb  string
	cause error
}

// recordReport reads the whole report once for its digest and length, copying it
// to input.retain when one is set, and leaves file positioned at its start for
// the interpreter. The copy is removed when it is incomplete.
func recordReport(file *os.File, name string, input interpretedInput) (SuiteReport, *reportFailure) {
	sum := sha256.New()
	var out io.Writer = sum
	var copyFile *os.File
	var copied *errorRecordingWriter
	if input.retain != "" {
		var err error
		copyFile, err = os.OpenFile(filepath.Join(input.retain, name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return SuiteReport{}, &reportFailure{"retained", err}
		}
		copied = &errorRecordingWriter{w: copyFile}
		out = io.MultiWriter(sum, copied)
	}
	length, err := io.Copy(out, io.LimitReader(file, input.limit))
	verb := "read"
	// A failed write of the copy is a failure to retain the report, not to read it.
	if copied != nil && copied.err != nil {
		verb = "retained"
	}
	if copyFile != nil {
		if closeErr := copyFile.Close(); err == nil && closeErr != nil {
			err, verb = closeErr, "retained"
		}
	}
	if err == nil {
		_, err = file.Seek(0, io.SeekStart)
	}
	if err != nil {
		if copyFile != nil {
			_ = os.Remove(copyFile.Name())
		}
		return SuiteReport{}, &reportFailure{verb, err}
	}
	return SuiteReport{Name: name, Digest: "sha256:" + hex.EncodeToString(sum.Sum(nil)), ByteLength: length}, nil
}

// errorRecordingWriter remembers the first error its writer returned, so a caller
// can tell a failed write from a failed read in one copy.
type errorRecordingWriter struct {
	w   io.Writer
	err error
}

func (r *errorRecordingWriter) Write(p []byte) (int, error) {
	n, err := r.w.Write(p)
	if err != nil && r.err == nil {
		r.err = err
	}
	return n, err
}

// readReport opens the report a suite declared, reads it once for its digest and
// length, copying it to input.retain when one is set, and returns it positioned at
// its start. A report the command did not write is missing, which is not an error.
// Any other failure returns the reason a result records and a coded error.
func readReport(id, name string, input interpretedInput) (file *os.File, report SuiteReport, missing bool, reason string, err error) {
	opened, missing, err := openReport(input.reports, name, input.limit)
	switch {
	case missing:
		return nil, SuiteReport{}, true, "", nil
	case errors.Is(err, errReportOverLimit):
		return nil, SuiteReport{}, false, err.Error(), e.Wrap(e.CodeBuildFailed, err, "reading suite %q report", id)
	case err != nil:
		return nil, SuiteReport{}, false, "suite report could not be read", e.Wrap(e.CodeBuildFailed, err, "reading suite %q report", id)
	}
	report, failure := recordReport(opened, name, input)
	if failure != nil {
		_ = opened.Close()
		return nil, SuiteReport{}, false, "suite report could not be " + failure.verb,
			e.Wrap(e.CodeBuildFailed, failure.cause, "suite %q report could not be %s", id, failure.verb)
	}
	return opened, report, false, "", nil
}

// interpret lets the declared interpreter decide the verdict of a suite whose
// command exited 0, from its kept output or the report it names. A report the
// command did not write fails the suite. Cancellation before or by the end of
// interpretation is an execution error, not a verdict.
func interpret(ctx context.Context, id string, results Results, input interpretedInput, result *SuiteExecution) error {
	canceled := func(err error) error {
		result.Status, result.Reason = StatusExecutionError, "canceled while interpreting results"
		return e.Wrap(e.CodeTimeout, err, "interpreting suite %q results canceled", id)
	}
	if err := ctx.Err(); err != nil {
		return canceled(err)
	}
	interpreter := resultInterpreters[results.Interpreter]
	var file *os.File
	var reader io.Reader
	if interpreter.report == nil {
		if input.output.overflow {
			result.Status, result.Reason = StatusExecutionError, "suite output exceeded the kept output limit"
			return e.New(e.CodeBuildFailed, "suite %q output exceeded the kept output limit", id)
		}
		var err error
		if file, err = os.Open(input.output.path); err != nil {
			result.Status, result.Reason = StatusExecutionError, "suite output could not be read"
			return e.Wrap(e.CodeBuildFailed, err, "reading suite %q output", id)
		}
	} else {
		name := interpreter.report(results)
		opened, report, missing, reason, err := readReport(id, name, input)
		switch {
		case missing:
			result.Interpreter = results.Interpreter
			result.Status, result.Reason = StatusFailed, results.Interpreter+": no report "+name
			return e.New(e.CodeBuildFailed, "suite %q wrote no report %s", id, name)
		case err != nil:
			result.Status, result.Reason = StatusExecutionError, reason
			return err
		}
		// The report was within the limit when checked; it is read no further.
		file, result.Report = opened, &report
		reader = io.LimitReader(opened, input.limit)
	}
	defer func() { _ = file.Close() }()
	if reader == nil {
		reader = file
	}
	decided, readErr := interpreter.decide(ctx, reader, results)
	if err := ctx.Err(); err != nil {
		return canceled(err)
	}
	if readErr != nil {
		read := "output"
		if interpreter.report != nil {
			read = "report"
		}
		result.Status, result.Reason = StatusExecutionError, "suite "+read+" could not be read"
		return e.Wrap(e.CodeBuildFailed, readErr, "reading suite %q %s", id, read)
	}
	result.Interpreter = results.Interpreter
	result.Skipped, result.SkippedCount = decided.skipped, decided.skippedCount
	if decided.reason != "" {
		result.Status, result.Reason = StatusFailed, results.Interpreter+": "+decided.reason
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
