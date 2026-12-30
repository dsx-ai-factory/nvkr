// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package validation

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
)

const (
	closedReaderHelper = "NVKR_VALIDATION_CLOSED_READER_ROOT"
	hostSIGPIPEHelper  = "NVKR_VALIDATION_HOST_SIGPIPE_ROOT"
)

// A suite whose output write to standard error is still stalled leaves the
// host's own SIGPIPE behavior alone: a broken standard output still ends a
// host that does not handle SIGPIPE, as it would without the suite.
func TestExecuteLeavesHostSIGPIPEAlone(t *testing.T) {
	if root := os.Getenv(hostSIGPIPEHelper); root != "" {
		runHostSIGPIPEHelper(t, root)
		return
	}
	root := t.TempDir()
	stalled := stalledPipe(t)
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestExecuteLeavesHostSIGPIPEAlone$", "-test.count=1")
	cmd.Env = append(os.Environ(), hostSIGPIPEHelper+"="+root)
	cmd.Stderr = stalled
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	reapOnFailure(t, cmd)
	// The helper reports that its suite returned with its standard error still
	// stalled; then its standard output reader goes away.
	// The helper's suite was canceled while its output write was blocked.
	line, _ := bufio.NewReader(stdout).ReadString('\n')
	if line != "returned execution-error\n" {
		t.Fatalf("helper reported %q", line)
	}
	_ = stdout.Close()
	_ = stdin.Close()
	err = cmd.Wait()
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		t.Fatalf("helper ended with %v after %q", err, line)
	}
	status, ok := exitErr.Sys().(syscall.WaitStatus)
	if !ok || !status.Signaled() || status.Signal() != syscall.SIGPIPE {
		recorded, _ := os.ReadFile(filepath.Join(root, "recorded"))
		t.Fatalf("helper ended with %v, want SIGPIPE; recorded %q", exitErr.ProcessState, recorded)
	}
}

// runHostSIGPIPEHelper runs one interpreted suite whose output stalls on this
// process's standard error, then writes to its own broken standard output.
func runHostSIGPIPEHelper(t *testing.T, root string) {
	bound, _ := boundFixture(t, preparedFixture(t))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	fake := &fakeExecutor{t: t, cancel: cancel, outputGrace: 10 * time.Millisecond}
	stallThenCancel(fake, cancel, nil)
	result, _ := bound.execute(ctx, "nvke/nvkectl/contract", ExecuteOptions{WorkspaceRoot: filepath.Join(root, "workspaces"), Stdout: os.Stderr, Stderr: os.Stderr}, fake.executor())
	_, _ = io.WriteString(os.Stdout, "returned "+string(result.Status)+"\n")
	_, _ = io.Copy(io.Discard, os.Stdin)
	for range 100 {
		_, _ = io.WriteString(os.Stdout, "host output\n")
		time.Sleep(10 * time.Millisecond)
	}
	if err := os.WriteFile(filepath.Join(root, "recorded"), []byte("survived a broken standard output"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// The CLI passes its standard error for both suite streams. With an
// interpreter, this process copies the suite's output there itself, so a log
// reader that goes away must not kill it before cleanup.
func TestExecuteSurvivesClosedOutputReader(t *testing.T) {
	if root := os.Getenv(closedReaderHelper); root != "" {
		runClosedReaderHelper(t, root)
		return
	}
	root := t.TempDir()
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := reader.Close(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestExecuteSurvivesClosedOutputReader$", "-test.count=1")
	var stdout bytes.Buffer
	cmd.Env = append(os.Environ(), closedReaderHelper+"="+root)
	cmd.Stdout, cmd.Stderr = &stdout, writer
	err = cmd.Run()
	_ = writer.Close()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			t.Fatalf("helper ended with %v; output: %s", exitErr.ProcessState, stdout.String())
		}
		t.Fatal(err)
	}
	recorded, err := os.ReadFile(filepath.Join(root, "recorded"))
	if err != nil {
		t.Fatalf("helper recorded no execution: %v; output: %s", err, stdout.String())
	}
	if !strings.Contains(string(recorded), "cleanup=complete") {
		t.Fatalf("execution %s", recorded)
	}
	requireEmptyRoot(t, filepath.Join(root, "workspaces"))
}

// runClosedReaderHelper runs one interpreted suite whose output goes to this
// process's standard error, which the parent made a pipe without a reader.
func runClosedReaderHelper(t *testing.T, root string) {
	bound, _ := boundFixture(t, preparedFixture(t))
	fake := &fakeExecutor{t: t}
	fake.output = func(command pipeline.IsolatedCommand) string {
		if command.Offline {
			return strings.Repeat("x", 1<<16) + fixtureTestOutput
		}
		return ""
	}
	workspaces := filepath.Join(root, "workspaces")
	result, _ := bound.execute(t.Context(), "nvke/nvkectl/contract", ExecuteOptions{WorkspaceRoot: workspaces, Stdout: os.Stderr, Stderr: os.Stderr}, fake.executor())
	record := "status=" + string(result.Status) + " cleanup=" + string(result.Cleanup)
	if err := os.WriteFile(filepath.Join(root, "recorded"), []byte(record), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _ = io.WriteString(os.Stdout, record+"\n")
}

const abandonedWriteHelper = "NVKR_VALIDATION_ABANDONED_WRITE_ROOT"

// A write abandoned on standard error after a suite returned stays covered by
// the SIGPIPE handling until it ends, so a log reader that goes away later
// does not kill this process.
func TestExecuteSurvivesReaderClosedAfterAbandonedWrite(t *testing.T) {
	if root := os.Getenv(abandonedWriteHelper); root != "" {
		runAbandonedWriteHelper(t, root)
		return
	}
	root := t.TempDir()
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestExecuteSurvivesReaderClosedAfterAbandonedWrite$", "-test.count=1")
	cmd.Env = append(os.Environ(), abandonedWriteHelper+"="+root)
	cmd.Stderr = writer
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	reapOnFailure(t, cmd)
	_ = writer.Close()
	// The helper reports that its suite returned with a write still blocked
	// on standard error; only then does the log reader go away.
	// The helper's suite was canceled while its output write was blocked.
	line, _ := bufio.NewReader(stdout).ReadString('\n')
	if line != "returned execution-error\n" {
		t.Fatalf("helper reported %q", line)
	}
	_ = reader.Close()
	_ = stdin.Close()
	_, _ = io.Copy(io.Discard, stdout)
	if err := cmd.Wait(); err != nil {
		t.Fatalf("helper ended with %v after %q", err, line)
	}
	recorded, err := os.ReadFile(filepath.Join(root, "recorded"))
	if err != nil {
		t.Fatalf("helper did not survive: %v", err)
	}
	if !strings.Contains(string(recorded), "status=execution-error cleanup=complete") {
		t.Fatalf("execution %s", recorded)
	}
}

// runAbandonedWriteHelper runs one interpreted suite whose output stalls on
// this process's standard error, then waits for the parent to close its
// reader, which fails the abandoned write with EPIPE.
func runAbandonedWriteHelper(t *testing.T, root string) {
	bound, _ := boundFixture(t, preparedFixture(t))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	fake := &fakeExecutor{t: t, cancel: cancel, outputGrace: 10 * time.Millisecond}
	stallThenCancel(fake, cancel, nil)
	result, _ := bound.execute(ctx, "nvke/nvkectl/contract", ExecuteOptions{WorkspaceRoot: filepath.Join(root, "workspaces"), Stdout: os.Stderr, Stderr: os.Stderr}, fake.executor())
	_, _ = io.WriteString(os.Stdout, "returned "+string(result.Status)+"\n")
	_, _ = io.Copy(io.Discard, os.Stdin)
	// The abandoned write fails once the reader is gone.
	time.Sleep(500 * time.Millisecond)
	record := "status=" + string(result.Status) + " cleanup=" + string(result.Cleanup)
	if err := os.WriteFile(filepath.Join(root, "recorded"), []byte(record), 0o600); err != nil {
		t.Fatal(err)
	}
}

// realTestCommand runs the suite's test command as a real child process that
// writes more than a pipe buffers, as the container runtime client does, so
// its output reaches the forwarding writer through os/exec's copy.
func realTestCommand(fake *fakeExecutor, waitDelay time.Duration, hooks childHooks, args ...string) suiteExecutor {
	x := fake.executor()
	x.run = func(ctx context.Context, command pipeline.IsolatedCommand, stdout, stderr io.Writer) error {
		if !command.Offline {
			return fake.run(ctx, command, stdout, stderr)
		}
		// A direct child, as the runtime client is, so SIGPIPE ends it rather
		// than a shell turning it into an exit status. WaitDelay stands in for
		// the isolated command's own.
		child := exec.CommandContext(ctx, args[0], args[1:]...)
		child.Stdout, child.Stderr, child.WaitDelay = stdout, stderr, waitDelay
		if err := child.Start(); err != nil {
			return err
		}
		if hooks.started != nil {
			hooks.started()
		}
		err := child.Wait()
		if hooks.exited != nil {
			hooks.exited()
		}
		return err
	}
	return x
}

// childHooks run when realTestCommand's child has started and once Wait has
// returned.
type childHooks struct{ started, exited func() }

// queuedBytes reports how many bytes a pipe's reader has not yet read.
func queuedBytes(t *testing.T, reader *os.File) int {
	t.Helper()
	conn, err := reader.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	var n int
	var ioctlErr error
	if err := conn.Control(func(fd uintptr) { n, ioctlErr = unix.IoctlGetInt(int(fd), fionread) }); err != nil || ioctlErr != nil {
		t.Fatal(err, ioctlErr)
	}
	return n
}

// whenQueued calls f once the suite's output has reached reader, polling for
// at most 10 seconds.
func whenQueued(t *testing.T, reader *os.File, f func()) {
	t.Helper()
	go func() {
		deadline := time.Now().Add(10 * time.Second)
		for queuedBytes(t, reader) == 0 && time.Now().Before(deadline) {
			time.Sleep(5 * time.Millisecond)
		}
		f()
	}()
}

// Through a real command boundary, with one writer for both streams as the
// CLI passes them, a stalled or closed log reader ends the suite as an
// execution error with its workspace removed.
func TestExecuteForwardsThroughARealCommand(t *testing.T) {
	for _, tc := range []struct {
		name   string
		closed bool
	}{{"stalled-reader", false}, {"closed-reader", true}} {
		t.Run(tc.name, func(t *testing.T) {
			bound, _ := boundFixture(t, preparedFixture(t))
			reader, writer, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = reader.Close(); _ = writer.Close() }()
			if tc.closed {
				_ = reader.Close()
			}
			ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
			defer cancel()
			fake := &fakeExecutor{t: t, outputGrace: 10 * time.Millisecond}
			// Cancel once the child's output has reached the stalled pipe, which
			// its 4 MiB then fills.
			var reached atomic.Bool
			if !tc.closed {
				whenQueued(t, reader, func() {
					reached.Store(queuedBytes(t, reader) > 0)
					cancel()
				})
			}
			root := t.TempDir()
			result, err := bound.execute(ctx, "nvke/nvkectl/contract", ExecuteOptions{WorkspaceRoot: root, Stdout: writer, Stderr: writer}, realTestCommand(fake, 5*time.Second, childHooks{}, "head", "-c", "4194304", "/dev/zero"))
			if !tc.closed && !reached.Load() {
				t.Fatal("the test command's output never reached the pipe")
			}
			if err == nil || result.Status != StatusExecutionError || result.Cleanup != CleanupComplete || result.Interpreter != "" {
				t.Fatalf("execution %+v, %v", result, err)
			}
			if ctx.Err() != nil && tc.closed {
				t.Fatal("a closed reader held the suite until its deadline")
			}
			requireEmptyRoot(t, root)
		})
	}
}

// A reader that pauses as the command exits, past the isolated command's
// WaitDelay, still receives everything, and the suite passes: the command
// writes to this process's own pipes, so os/exec has no copy to cut off.
func TestExecutePassesWhenTheReaderPausesAtExit(t *testing.T) {
	bound, _ := boundFixture(t, preparedFixture(t))
	report := filepath.Join(t.TempDir(), "report")
	if err := os.WriteFile(report, []byte(fixtureTestOutput), 0o600); err != nil {
		t.Fatal(err)
	}
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reader.Close(); _ = writer.Close() }()
	// The destination is full before the command starts, so its small report
	// is still undelivered when it exits; the reader resumes well past the
	// WaitDelay that follows that exit.
	filled := fillPipe(t, writer)
	const waitDelay = 500 * time.Millisecond
	exited := make(chan struct{})
	read := make(chan int, 1)
	go func() {
		<-exited
		time.Sleep(3 * waitDelay)
		n, _ := io.Copy(io.Discard, reader)
		read <- int(n)
	}()
	fake := &fakeExecutor{t: t}
	hooks := childHooks{exited: func() { close(exited) }}
	result, err := bound.execute(t.Context(), "nvke/nvkectl/contract", ExecuteOptions{WorkspaceRoot: t.TempDir(), Stdout: writer, Stderr: writer}, realTestCommand(fake, waitDelay, hooks, "cat", report))
	if err != nil || result.Status != StatusPassed {
		t.Fatalf("execution %+v, %v", result, err)
	}
	_ = writer.Close()
	if n := <-read; n != filled+len(fixtureTestOutput) {
		t.Fatalf("the reader received %d of %d bytes", n, filled+len(fixtureTestOutput))
	}
}

// fillPipe writes to a non-blocking pipe until it is full, and returns how
// many bytes it holds.
func fillPipe(t *testing.T, writer *os.File) int {
	t.Helper()
	conn, err := writer.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	filled := 0
	chunk := make([]byte, 4096)
	var writeErr error
	err = conn.Write(func(fd uintptr) bool {
		for {
			n, err := unix.Write(int(fd), chunk)
			if n > 0 {
				filled += n
			}
			if err != nil {
				if err != unix.EAGAIN {
					writeErr = err
				}
				return true
			}
		}
	})
	if err != nil || writeErr != nil || filled == 0 {
		t.Fatalf("filling the pipe: %v, %v, %d bytes", err, writeErr, filled)
	}
	return filled
}

// Output the destination refused is an execution error even when the command
// exited 0: the report was not delivered, so it is not interpreted.
func TestExecuteReportsUndeliveredOutput(t *testing.T) {
	bound, _ := boundFixture(t, preparedFixture(t))
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = writer.Close() }()
	_ = reader.Close()
	root := t.TempDir()
	// The fake's small report fits in the pipe, so the command exits 0 before
	// the copy finds the reader gone.
	result, err := bound.execute(t.Context(), "nvke/nvkectl/contract", ExecuteOptions{WorkspaceRoot: root, Stdout: writer, Stderr: writer}, (&fakeExecutor{t: t}).executor())
	catalogCode(t, err, e.CodeBuildFailed)
	// The command's own exit status is kept.
	if result.Status != StatusExecutionError || result.Termination != TerminationExited || result.ExitCode == nil || *result.ExitCode != 0 ||
		result.Interpreter != "" || !strings.Contains(result.Reason, "could not be delivered") {
		t.Fatalf("execution %+v, %v", result, err)
	}
	requireEmptyRoot(t, root)
}

// A process the command leaves behind holding its output pipe cannot hold the
// suite past cancellation by more than the stall grace.
func TestExecuteReleasesOutputHeldAfterExit(t *testing.T) {
	bound, _ := boundFixture(t, preparedFixture(t))
	sink, _ := drainedPipe(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	fake := &fakeExecutor{t: t, outputGrace: 10 * time.Millisecond}
	// The shell leaves a sleeper holding its output pipe, records its PID and
	// exits 0.
	pidFile := filepath.Join(t.TempDir(), "pid")
	t.Cleanup(func() { stopProcess(t, pidFile) })
	exited := make(chan struct{})
	command := realTestCommand(fake, 5*time.Second, childHooks{exited: func() { close(exited) }}, "sh", "-c", `sleep 30 & echo $! > "$1"; exit 0`, "sh", pidFile)
	done := make(chan struct{})
	var result SuiteExecution
	var err error
	go func() {
		defer close(done)
		result, err = bound.execute(ctx, "nvke/nvkectl/contract", ExecuteOptions{WorkspaceRoot: t.TempDir(), Stdout: sink, Stderr: sink}, command)
	}()
	select {
	case <-exited:
	case <-time.After(10 * time.Second):
		t.Fatal("the test command never exited")
	}
	if _, statErr := os.Stat(pidFile); statErr != nil {
		t.Fatal("the leftover process never started")
	}
	// The suite returns at the stall grace, well before the command's
	// five-second WaitDelay could end it.
	canceled := time.Now()
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("output held by a leftover process kept the suite running")
	}
	catalogCode(t, err, e.CodeTimeout)
	if result.Status != StatusExecutionError || result.Termination != TerminationExited || result.ExitCode == nil || *result.ExitCode != 0 {
		t.Fatalf("execution %+v after %v", result, time.Since(canceled))
	}
}

// stopProcess kills the process whose PID is in pidFile, if any, and waits
// for it to be gone.
func stopProcess(t *testing.T, pidFile string) {
	t.Helper()
	raw, err := os.ReadFile(pidFile)
	if err != nil {
		return
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Errorf("leftover process PID %q", raw)
		return
	}
	_ = syscall.Kill(pid, syscall.SIGKILL)
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if syscall.Kill(pid, 0) == syscall.ESRCH {
			return
		}
	}
	t.Errorf("leftover process %d was not stopped", pid)
}

// Once a suite whose file reader stalled returns, none of its output is still
// being written: the caller's next write to the file follows at most what the
// pipe already held, not the rest of the suite's output.
func TestExecuteStopsWritingAStalledOutputFile(t *testing.T) {
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	if n := requireSuiteStopsWriting(t, reader, writer, func() {}); n >= 1<<20 {
		t.Fatalf("the reader received %d bytes of the suite's 4 MiB", n)
	}
}

// requireSuiteStopsWriting runs a suite whose output stalls on writer, then
// checks that none of its output is still being written once it returns: the
// reader receives only what the pipe already held, then the caller's write.
// returned runs as soon as the suite returns, while writer is still open. It
// returns how many bytes of suite output reached the reader.
func requireSuiteStopsWriting(t *testing.T, reader, writer *os.File, returned func()) int {
	t.Helper()
	bound, _ := boundFixture(t, preparedFixture(t))
	defer func() { _ = reader.Close() }()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	fake := &fakeExecutor{t: t, cancel: cancel, outputGrace: 10 * time.Millisecond}
	// Cancel once the output has reached the stalled pipe.
	stallThenCancel(fake, cancel, func(cancel func()) { whenQueued(t, reader, cancel) })
	if _, err := bound.execute(ctx, "nvke/nvkectl/contract", ExecuteOptions{WorkspaceRoot: t.TempDir(), Stdout: writer, Stderr: writer}, fake.executor()); err == nil {
		t.Fatal("canceled execution succeeded")
	}
	returned()
	read := make(chan []byte, 1)
	go func() {
		all, _ := io.ReadAll(reader)
		read <- all
	}()
	if _, err := io.WriteString(writer, "\nfinal\n"); err != nil {
		t.Fatal(err)
	}
	_ = writer.Close()
	select {
	case all := <-read:
		at := bytes.Index(all, []byte("\nfinal\n"))
		if at < 0 || at+len("\nfinal\n") != len(all) {
			t.Fatalf("the caller's write is not the last of %d bytes", len(all))
		}
		if at == 0 {
			t.Fatal("no suite output reached the pipe, so the stall was not exercised")
		}
		return at
	case <-time.After(10 * time.Second):
		t.Fatal("the pipe was still open for writing after the suite returned")
	}
	return 0
}

// reapOnFailure stops and waits for a started helper the test did not wait
// for, as when it fails before reaching Wait.
func reapOnFailure(t *testing.T, cmd *exec.Cmd) {
	t.Cleanup(func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	})
}
