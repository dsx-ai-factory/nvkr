// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package ownedcmd

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestCommandStartFailurePreservesPathError(t *testing.T) {
	for _, tc := range []struct {
		name string
		run  func(context.Context, string) error
	}{
		{"run", func(ctx context.Context, path string) error { return Run(ctx, exec.CommandContext(ctx, path)) }},
		{"output", func(ctx context.Context, path string) error { _, err := Output(ctx, path); return err }},
		{"combined output", func(ctx context.Context, path string) error { _, err := CombinedOutput(ctx, path); return err }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.run(t.Context(), filepath.Join(t.TempDir(), "missing-command")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("start failure lost its path error: %v", err)
			}
		})
	}
}

func TestRunStreamsConfiguredCommandOutput(t *testing.T) {
	var output bytes.Buffer
	cmd := exec.CommandContext(context.Background(), "sh", "-c", "printf streamed")
	cmd.Stdout = &output
	if err := Run(context.Background(), cmd); err != nil {
		t.Fatal(err)
	}
	if output.String() != "streamed" {
		t.Fatalf("output = %q", output.String())
	}
}

func TestRunRejectsCommandWithoutContextOwnership(t *testing.T) {
	if err := Run(context.Background(), exec.Command("sh", "-c", "exit 0")); err == nil {
		t.Fatal("contextless command unexpectedly ran")
	}
}

func TestOutputCleansDescendantsAfterSuccessfulParent(t *testing.T) {
	out, err := Output(context.Background(), "sh", "-c",
		"sleep 30 >/dev/null 2>&1 & printf '%s' \"$!\"")
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil {
		t.Fatalf("child pid %q: %v", out, err)
	}
	if err := awaitStopped(t.Context(), pid, time.Second); err != nil {
		t.Fatalf("successful parent left a descendant: %v", err)
	}
}

// A descendant that ignores SIGTERM is killed, and the group is gone by the time
// the command returns, so a caller can remove what the group wrote.
func TestOutputReturnsOnlyAfterADescendantThatIgnoresSIGTERMIsGone(t *testing.T) {
	out, err := Output(context.Background(), "sh", "-c",
		"(trap '' TERM; exec sleep 30) >/dev/null 2>&1 & printf '%s' \"$!\"")
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil {
		t.Fatalf("child pid %q: %v", out, err)
	}
	// The wait for the group is bounded, and a killed process can be visible for a
	// moment longer on a loaded host, so the test allows for that.
	if err := awaitStopped(t.Context(), pid, 5*time.Second); err != nil {
		t.Fatalf("after the command returned: %v", err)
	}
}

// Run returns only once the group has stopped, as far as the grace allows. The
// descendant ignores SIGTERM and is stopped by SIGKILL, and a caller that
// removes what it wrote does so the moment Run returns, so the check is made
// then and not after a wait of the test's own. A bound on the command ends the
// test if the descendant never reports, since the foreground shell waits for it.
func TestRunReturnsWithTheKilledGroupAlreadyStopped(t *testing.T) {
	dir := t.TempDir()
	ready, pidFile := filepath.Join(dir, "ready"), filepath.Join(dir, "pid")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "sh", "-c",
		`(trap '' TERM; echo ready > "$1"; exec sleep 30) >/dev/null 2>&1 &
		while [ ! -e "$1" ]; do sleep 0.01; done
		echo $! > "$2"`, "sh", ready, pidFile)
	cmd.WaitDelay = 3 * time.Second
	if err := Run(ctx, cmd); err != nil {
		t.Fatalf("Run: %v (the descendant reported readiness: %t)", err, fileExists(ready))
	}
	raw, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatalf("pid %q: %v", raw, err)
	}
	ok, err := processStopped(t.Context(), pid)
	if err != nil {
		t.Fatalf("descendant pid %d: the probe could not tell whether it stopped: %v", pid, err)
	}
	if !ok {
		t.Fatalf("descendant pid %d is still running when Run returned", pid)
	}
}

// A grace set on the command before Run is the one Run uses. A descendant that
// takes 700 ms to finish after SIGTERM is let finish with a 3 s grace and is
// killed with the default.
func TestRunUsesTheGraceTheCallerConfigured(t *testing.T) {
	run := func(t *testing.T, grace time.Duration) bool {
		dir := t.TempDir()
		marker, ready := filepath.Join(dir, "finished"), filepath.Join(dir, "ready")
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		// The paths are arguments and not part of the script, so a directory name
		// with spaces is one word. The descendant reports once its handler is
		// installed, and only then is the command canceled.
		cmd := exec.CommandContext(ctx, "sh", "-c",
			`(trap 'sleep 0.7; echo done > "$1"; exit 0' TERM; echo ready > "$2"; while :; do sleep 0.05; done) & wait`,
			"sh", marker, ready)
		cmd.WaitDelay = grace
		// The goroutine reports whether the handler was installed before Run
		// returned, and the test reads that report only after Run has returned. A
		// command that fails to start, or ends early, is then a failure and not a
		// run that merely left no marker.
		runDone := make(chan struct{})
		readiness := make(chan error, 1)
		go func() {
			timeout := time.After(10 * time.Second)
			for {
				if fileExists(ready) {
					readiness <- nil
					cancel()
					return
				}
				select {
				case <-runDone:
					readiness <- errors.New("Run returned before the descendant reported that its handler was installed")
					return
				case <-timeout:
					readiness <- errors.New("the descendant never reported that its handler was installed")
					cancel()
					return
				case <-time.After(10 * time.Millisecond):
				}
			}
		}()
		runErr := Run(ctx, cmd)
		close(runDone)
		if err := <-readiness; err != nil {
			t.Fatalf("%v (Run: %v)", err, runErr)
		}
		if !errors.Is(runErr, context.Canceled) {
			t.Fatalf("Run = %v, want the cancellation the test issued once the handler was installed", runErr)
		}
		return fileExists(marker)
	}
	if !run(t, 3*time.Second) {
		t.Error("with a 3 s grace, the descendant was killed before it finished")
	}
	if run(t, 0) {
		t.Error("with the default grace, a descendant that needs 700 ms was let finish")
	}
}

func TestCombinedOutputPreservesContextCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	ready := filepath.Join(t.TempDir(), "ready")
	if err := unix.Mkfifo(ready, 0o600); err != nil {
		t.Fatal(err)
	}
	var runErr error
	done := make(chan struct{})
	go func() {
		defer close(done)
		// CombinedOutput owns stdout, so the shell reports readiness through a FIFO,
		// only after it ignores TERM and has forked the descendant.
		_, runErr = CombinedOutput(ctx, "/bin/sh", "-c",
			`trap '' TERM; sleep 30 & printf '%s\n' "$$" > "$1"; wait`, "sh", ready)
	}()
	var pid int
	defer func() {
		cancel()
		select {
		case <-done:
		case <-time.After(processWatchdog(t)):
			// The owner hung, which already failed the test; force-stop the
			// reported group so the 30 s descendant cannot outlive the test.
			t.Error("canceled command did not return during cleanup")
			if pid > 0 {
				_ = syscall.Kill(-pid, syscall.SIGKILL)
				awaitProcessGroupExit(t, pid)
			}
		}
	}()
	reported := make(chan []byte, 1)
	// Opening the FIFO blocks until the shell opens it for writing. If the shell
	// exits first, this goroutine stays blocked until the test binary exits.
	go func() {
		line, _ := os.ReadFile(ready)
		reported <- line
	}()
	var line []byte
	select {
	case line = <-reported:
	case <-done:
		t.Fatalf("command exited before readiness: %v", runErr)
	case <-time.After(processWatchdog(t)):
		t.Fatal("command did not report readiness")
	}
	var err error
	if pid, err = strconv.Atoi(strings.TrimSpace(string(line))); err != nil {
		t.Fatalf("child pid %q: %v", line, err)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(processWatchdog(t)):
		t.Fatal("canceled command did not return")
	}
	if !errors.Is(runErr, context.Canceled) {
		t.Fatalf("canceled command error = %v, want context canceled", runErr)
	}
	awaitProcessGroupExit(t, pid)
}

// processWatchdog bounds waits on real processes: well below the fixtures'
// 30 s sleep, so a missed SIGKILL escalation fails, and before the test deadline.
func processWatchdog(t *testing.T) time.Duration {
	bound := 10 * time.Second
	if deadline, ok := t.Deadline(); ok {
		bound = min(bound, time.Until(deadline)/2)
	}
	return bound
}

// awaitProcessGroupExit observes the kernel reaping every member of pgid, which
// happens asynchronously after the owner returns.
func awaitProcessGroupExit(t *testing.T, pgid int) {
	t.Helper()
	deadline := time.Now().Add(processWatchdog(t))
	for time.Now().Before(deadline) {
		if errors.Is(syscall.Kill(-pgid, 0), syscall.ESRCH) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("canceled command left process group %d", pgid)
}

func TestOutputRejectsNilContextBeforeStart(t *testing.T) {
	//nolint:staticcheck // The exported boundary must reject a nil context before starting work.
	if _, err := Output(nil, "must-not-run"); err == nil {
		t.Fatal("nil context unexpectedly started a command")
	}
}

func TestRunOwnsDetachedSessionAndCancellation(t *testing.T) {
	for _, detached := range []bool{false, true} {
		t.Run(strconv.FormatBool(detached), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			reader, writer, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			defer reader.Close()
			defer writer.Close()
			if err := reader.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
				t.Fatal(err)
			}
			command := exec.CommandContext(ctx, "/bin/sh", "-c", "trap '' TERM; sleep 30 & printf '%s\\n' \"$$\"; wait")
			command.SysProcAttr = &syscall.SysProcAttr{Setsid: detached}
			command.Stdout = writer
			joined := make(chan error, 1)
			go func() { joined <- Run(ctx, command) }()
			defer func() {
				cancel()
				if joined != nil {
					<-joined
				}
			}()
			line, err := bufio.NewReader(reader).ReadString('\n')
			if err != nil {
				t.Fatal(err)
			}
			pid, err := strconv.Atoi(strings.TrimSpace(line))
			if err != nil {
				t.Fatal(err)
			}
			if group, err := syscall.Getpgid(pid); err != nil || group != pid {
				t.Fatalf("child group = %d, %v; want PID %d", group, err, pid)
			}
			session, err := unix.Getsid(pid)
			if err != nil || (session == pid) != detached {
				t.Fatalf("child session = %d, %v; detached = %t", session, err, detached)
			}
			cancel()
			err = <-joined
			joined = nil
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("canceled command = %v", err)
			}
			awaitProcessGroupExit(t, pid)
		})
	}
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// processProbe holds what a process probe reads, so a test can supply the
// signal, the procfs directory and the ps binary.
type processProbe struct {
	kill    func(pid int) error
	procDir string
	ps      string
}

var defaultProbe = processProbe{
	kill:    func(pid int) error { return syscall.Kill(pid, 0) },
	procDir: "/proc",
	ps:      "ps",
}

// processStopped reports whether pid is no longer running. A process that has
// exited and has not yet been collected by its parent is a zombie. It can do no
// work, and when it is collected is up to the host's init, which a container may
// not run as a reaper, so it counts as stopped. An error means the probe could
// not tell, which is evidence neither way, and a canceled or failed probe is
// never taken for a stopped process.
func processStopped(ctx context.Context, pid int) (stopped bool, err error) {
	return defaultProbe.stopped(ctx, pid)
}

func (p processProbe) stopped(ctx context.Context, pid int) (stopped bool, err error) {
	if errors.Is(p.kill(pid), syscall.ESRCH) {
		return true, nil
	}
	stopped, err = p.state(ctx, pid)
	if err != nil && errors.Is(p.kill(pid), syscall.ESRCH) {
		// The process was collected between the signal and the state read, so
		// neither could find it. Only the signal's own answer is new evidence that
		// it is gone, and any other outcome leaves the probe's error as it was.
		return true, nil
	}
	return stopped, err
}

func (p processProbe) state(ctx context.Context, pid int) (stopped bool, err error) {
	if raw, err := os.ReadFile(filepath.Join(p.procDir, strconv.Itoa(pid), "stat")); err == nil {
		// The state follows the command name, which is in parentheses and can
		// itself hold parentheses and spaces.
		end := bytes.LastIndexByte(raw, ')')
		if end < 0 || end+2 >= len(raw) {
			return false, fmt.Errorf("the procfs state of pid %d is unreadable", pid)
		}
		return raw[end+2] == 'Z' || raw[end+2] == 'X', nil
	}
	return psStopped(ctx, p.ps, pid)
}

// psStopped asks ps for the state of pid, for a host without procfs. The call is
// bounded, and any failure of ps, including its exit status, is an unknown and
// not a stopped process.
func psStopped(ctx context.Context, ps string, pid int) (stopped bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, ps, "-o", "state=", "-p", strconv.Itoa(pid))
	// A wrapper's child can keep the output pipe open after the wrapper is killed
	// at the deadline, so the wait for the pipe is bounded too.
	cmd.WaitDelay = 200 * time.Millisecond
	out, err := cmd.Output()
	if err != nil {
		return false, fmt.Errorf("%s could not report pid %d: %w", ps, pid, err)
	}
	state := strings.TrimSpace(string(out))
	if state == "" {
		return false, fmt.Errorf("%s reported no state for pid %d", ps, pid)
	}
	return state[0] == 'Z', nil
}

// awaitStopped polls until pid is stopped or within has passed. One deadline
// bounds the polling and every probe in it, so a probe started near the end
// cannot run past it. The last probe error is kept, so a probe that could not
// tell is not reported as a process that kept running.
func awaitStopped(ctx context.Context, pid int, within time.Duration) error {
	return defaultProbe.await(ctx, pid, within)
}

func (p processProbe) await(ctx context.Context, pid int, within time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, within)
	defer cancel()
	var probeErr error
	var probed bool
	for ctx.Err() == nil {
		probed = true
		ok, err := p.stopped(ctx, pid)
		if ok {
			return nil
		}
		probeErr = err
		select {
		case <-ctx.Done():
		case <-time.After(10 * time.Millisecond):
		}
	}
	if !probed {
		return fmt.Errorf("pid %d was not observed, because the probe was canceled before it ran: %w", pid, ctx.Err())
	}
	if probeErr != nil {
		return fmt.Errorf("pid %d was not shown to have stopped, and the last probe said: %w", pid, probeErr)
	}
	return fmt.Errorf("pid %d is still running", pid)
}

// The probe the cleanup tests rely on: a process that has exited and is not yet
// collected is still signalable, and counts as stopped, while a live one does not.
func TestProcessStoppedCountsAnUncollectedExitAndNotALiveProcess(t *testing.T) {
	live := exec.CommandContext(t.Context(), "sleep", "30")
	if err := live.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = live.Process.Kill()
		_ = live.Wait()
	}()
	if ok, err := processStopped(t.Context(), live.Process.Pid); ok || err != nil {
		t.Fatalf("a running process pid %d was reported stopped=%t (err %v)", live.Process.Pid, ok, err)
	}

	exited := exec.CommandContext(t.Context(), "sh", "-c", "exit 0")
	if err := exited.Start(); err != nil {
		t.Fatal(err)
	}
	// The child is collected when the test ends, including when an assertion below
	// fails, and not before the probe has looked at it.
	defer func() { _ = exited.Wait() }()
	pid := exited.Process.Pid
	// It is not collected until then, so it stays a zombie that kill 0 still
	// finds. Poll for the probe to see the exit.
	if err := awaitStopped(t.Context(), pid, 5*time.Second); err != nil {
		t.Fatalf("an exited, uncollected process: %v", err)
	}
	if err := syscall.Kill(pid, 0); err != nil {
		t.Fatalf("the uncollected process pid %d is not signalable (%v), so the test does not exercise a zombie", pid, err)
	}
}

// ps is the probe on a host without procfs. Only a state it reports answers the
// question. A failure of ps, whatever its exit status, an empty answer, and a
// stalled ps that the bound cancels are all unknown, so none of them can make a
// live process look stopped.
func TestPSStoppedTreatsAFailureOfPSAsUnknown(t *testing.T) {
	fake := func(t *testing.T, script string) string {
		t.Helper()
		path := filepath.Join(t.TempDir(), "ps")
		if err := os.WriteFile(path, []byte("#!/bin/sh\n"+script+"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		return path
	}
	tests := []struct {
		name        string
		script      string
		wantStopped bool
		wantErr     bool
		wantStarted bool // the fake wrote its start marker, so the deadline reached a running probe
	}{
		{name: "a zombie", script: "echo Z", wantStopped: true},
		{name: "a sleeping process", script: "echo S"},
		{name: "an exit status of 2", script: "exit 2", wantErr: true},
		{name: "an exit status of 1", script: "exit 1", wantErr: true},
		{name: "no output", script: "exit 0", wantErr: true},
		{name: "a stalled ps and a parent with no deadline", script: `echo started > "$PS_MARK"; exec sleep 30`, wantErr: true, wantStarted: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			mark := filepath.Join(t.TempDir(), "started")
			t.Setenv("PS_MARK", mark)
			start := time.Now()
			got, err := psStopped(ctx, fake(t, tc.script), 12345)
			if got != tc.wantStopped || (err != nil) != tc.wantErr {
				t.Fatalf("psStopped = (%t, %v), want stopped=%t and an error=%t", got, err, tc.wantStopped, tc.wantErr)
			}
			if tc.wantStarted {
				if !fileExists(mark) {
					t.Fatalf("the fake ps never started, so the deadline did not reach a running probe (err %v)", err)
				}
				if !strings.Contains(err.Error(), "could not report") {
					t.Fatalf("err = %v, want the probe's own failure to report", err)
				}
			}
			if elapsed := time.Since(start); elapsed > 5*time.Second {
				t.Fatalf("psStopped took %s, so its bound did not hold", elapsed)
			}
		})
	}
}

// A descendant can be collected after the first signal found it and before the
// state was read, so neither the procfs file nor ps can find it. The signal is
// asked again, and only its answer that the process is gone counts. A failed
// state read alone is never the proof.
func TestProcessProbeRechecksTheSignalAfterAnInconclusiveRead(t *testing.T) {
	failingPS := func(t *testing.T) string {
		t.Helper()
		path := filepath.Join(t.TempDir(), "ps")
		if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 1\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		return path
	}
	tests := []struct {
		name        string
		answers     []error
		wantStopped bool
		wantErr     bool
	}{
		{name: "the process is collected after the first signal", answers: []error{nil, syscall.ESRCH}, wantStopped: true},
		{name: "the process is still there on the second signal", answers: []error{nil, nil}, wantErr: true},
		{name: "the second signal is refused", answers: []error{nil, syscall.EPERM}, wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var calls int
			probe := processProbe{
				kill: func(int) error {
					if calls >= len(tc.answers) {
						t.Fatalf("the signal was sent %d times, want at most %d", calls+1, len(tc.answers))
					}
					calls++
					return tc.answers[calls-1]
				},
				procDir: t.TempDir(),
				ps:      failingPS(t),
			}
			got, err := probe.stopped(t.Context(), 12345)
			if got != tc.wantStopped || (err != nil) != tc.wantErr {
				t.Fatalf("stopped = (%t, %v), want stopped=%t and an error=%t", got, err, tc.wantStopped, tc.wantErr)
			}
			if calls != len(tc.answers) {
				t.Fatalf("the signal was sent %d times, want %d", calls, len(tc.answers))
			}
		})
	}
}

// One deadline bounds the polling, including a probe that is still running when
// it ends.
func TestAwaitStoppedEndsAtItsDeadlineEvenWithAStalledPS(t *testing.T) {
	dir := t.TempDir()
	stalled := filepath.Join(dir, "ps")
	started := filepath.Join(dir, "started")
	// The marker path reaches the script through the environment, so a temporary
	// directory with spaces or apostrophes in its name is still one word.
	t.Setenv("PS_STARTED", started)
	if err := os.WriteFile(stalled, []byte("#!/bin/sh\necho started > \"$PS_STARTED\"\nexec sleep 30\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	live := exec.CommandContext(t.Context(), "sleep", "30")
	if err := live.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = live.Process.Kill()
		_ = live.Wait()
	}()
	probe := processProbe{
		kill:    func(pid int) error { return syscall.Kill(pid, 0) },
		procDir: t.TempDir(),
		ps:      stalled,
	}
	start := time.Now()
	err := probe.await(t.Context(), live.Process.Pid, 300*time.Millisecond)
	if err == nil {
		t.Fatal("a running process behind a stalled ps was reported stopped")
	}
	// A second is well above the 300 ms deadline and below the two seconds that
	// psStopped allows a probe on its own, so the check does not depend on that
	// bound.
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("polling ran %s past a 300 ms deadline, with the error %v", elapsed, err)
	}
	if !fileExists(started) {
		t.Fatalf("the fake ps never started, so the deadline did not reach a running probe (err %v)", err)
	}
	if !strings.Contains(err.Error(), "could not report") {
		t.Fatalf("err = %v, want the stalled probe's failure to be the last thing it saw", err)
	}
}

// A context that is already canceled lets no probe run, so the process was not
// observed. That is reported as the cancellation and not as a process that is
// still running.
func TestAwaitStoppedReportsACanceledContextAsUnobserved(t *testing.T) {
	var signals int
	probe := processProbe{
		kill:    func(int) error { signals++; return nil },
		procDir: t.TempDir(),
		ps:      "ps",
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	err := probe.await(ctx, 12345, time.Second)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want the cancellation", err)
	}
	if signals != 0 {
		t.Fatalf("the process was signaled %d times, but the context was canceled before the first probe", signals)
	}
	if strings.Contains(err.Error(), "still running") {
		t.Fatalf("err = %v, which asserts a state that was not observed", err)
	}
}

// A ps wrapper can leave a child that keeps the output pipe open after the
// wrapper is killed at the deadline. The probe still returns near its own bound
// and does not wait for the child.
func TestPSStoppedDoesNotWaitForAPipeAChildHolds(t *testing.T) {
	dir := t.TempDir()
	child := filepath.Join(dir, "child")
	wrapper := filepath.Join(dir, "ps")
	t.Setenv("PS_CHILD", child)
	script := "#!/bin/sh\nsleep 8 &\necho $! > \"$PS_CHILD\"\nwait\n"
	if err := os.WriteFile(wrapper, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if raw, err := os.ReadFile(child); err == nil {
			if pid, err := strconv.Atoi(strings.TrimSpace(string(raw))); err == nil {
				_ = syscall.Kill(pid, syscall.SIGKILL)
			}
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	got, err := psStopped(ctx, wrapper, 12345)
	if got || err == nil {
		t.Fatalf("psStopped = (%t, %v), want an unknown", got, err)
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("psStopped waited %s for a pipe a child held, past a 300 ms deadline", elapsed)
	}
	if !fileExists(child) {
		t.Fatal("the wrapper never started its child, so the test did not hold a pipe")
	}
}

// A caller's cancellation ends a stalled ps before the probe's own two-second
// bound does. The probe is started first, its marker is awaited under a
// watchdog, and only then is the context canceled, so the time between
// preparing the fake and canceling cannot decide the outcome.
func TestPSStoppedEndsWhenTheCallerCancelsBeforeItsOwnBound(t *testing.T) {
	mark := filepath.Join(t.TempDir(), "started")
	t.Setenv("PS_MARK", mark)
	stalled := filepath.Join(t.TempDir(), "ps")
	if err := os.WriteFile(stalled, []byte("#!/bin/sh\necho started > \"$PS_MARK\"\nexec sleep 30\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	type outcome struct {
		stopped bool
		err     error
	}
	done := make(chan outcome, 1)
	go func() {
		stopped, err := psStopped(ctx, stalled, 12345)
		done <- outcome{stopped, err}
	}()
	watchdog := time.Now().Add(5 * time.Second)
	for !fileExists(mark) {
		if time.Now().After(watchdog) {
			cancel()
			<-done
			t.Fatal("the fake ps never started, so there was no running probe to cancel")
		}
		time.Sleep(10 * time.Millisecond)
	}
	canceledAt := time.Now()
	cancel()
	select {
	case got := <-done:
		if got.stopped || got.err == nil {
			t.Fatalf("psStopped = (%t, %v), want an unknown", got.stopped, got.err)
		}
		if !strings.Contains(got.err.Error(), "could not report") {
			t.Fatalf("err = %v, want the probe's own failure to report", got.err)
		}
		// One second is above the wait delay and below the two seconds psStopped
		// allows on its own, so only the cancellation can have ended it.
		if elapsed := time.Since(canceledAt); elapsed > time.Second {
			t.Fatalf("psStopped took %s to stop after the caller canceled it", elapsed)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("psStopped did not return after the caller canceled it")
	}
}
