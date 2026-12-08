// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package ownedcmd

import (
	"bufio"
	"bytes"
	"context"
	"errors"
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
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if stopped(pid) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("successful parent left descendant pid %d running", pid)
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
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if stopped(pid) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("descendant pid %d still running after the command returned", pid)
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
	if !stopped(pid) {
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

// stopped reports whether pid is no longer running. A process that has exited
// and has not yet been collected by its parent is a zombie. It can do no work,
// and when it is collected is up to the host's init, which a container may not
// run as a reaper, so it counts as stopped.
func stopped(pid int) bool {
	if err := syscall.Kill(pid, 0); errors.Is(err, syscall.ESRCH) {
		return true
	}
	if raw, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat"); err == nil {
		// The state follows the command name, which is in parentheses and can
		// itself hold parentheses and spaces.
		if end := bytes.LastIndexByte(raw, ')'); end >= 0 && end+2 < len(raw) {
			return raw[end+2] == 'Z' || raw[end+2] == 'X'
		}
		return false
	}
	out, err := exec.Command("ps", "-o", "state=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		var exit *exec.ExitError
		return errors.As(err, &exit)
	}
	state := strings.TrimSpace(string(out))
	return state == "" || state[0] == 'Z'
}

// The probe the cleanup tests rely on: a process that has exited and is not yet
// collected is still signalable, and counts as stopped, while a live one does not.
func TestStoppedCountsAnUncollectedExitAndNotALiveProcess(t *testing.T) {
	live := exec.CommandContext(t.Context(), "sleep", "30")
	if err := live.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = live.Process.Kill()
		_ = live.Wait()
	}()
	if stopped(live.Process.Pid) {
		t.Fatalf("a running process pid %d was reported stopped", live.Process.Pid)
	}

	exited := exec.CommandContext(t.Context(), "sh", "-c", "exit 0")
	if err := exited.Start(); err != nil {
		t.Fatal(err)
	}
	pid := exited.Process.Pid
	// The child is not collected until Wait, so it stays a zombie that kill 0 still
	// finds. Poll for the probe to see the exit.
	deadline := time.Now().Add(5 * time.Second)
	for !stopped(pid) {
		if time.Now().After(deadline) {
			t.Fatalf("an exited, uncollected process pid %d was never reported stopped", pid)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := syscall.Kill(pid, 0); err != nil {
		t.Fatalf("the uncollected process pid %d is not signalable (%v), so the test does not exercise a zombie", pid, err)
	}
	_ = exited.Wait()
}
