// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package validationplan

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

// startedChild runs a child that sleeps and returns the process id it wrote.
func startedChild(t *testing.T, child Child, ctx context.Context) (<-chan error, int) {
	t.Helper()
	pidFile := filepath.Join(t.TempDir(), "pid")
	child.Env = append(append([]string{}, child.Env...), helperPIDFile+"="+pidFile)
	done := make(chan error, 1)
	go func() {
		_, err := child.Plan(ctx, Input{})
		done <- err
	}()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if raw, err := os.ReadFile(pidFile); err == nil && len(raw) > 0 {
			pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
			if err != nil {
				t.Fatal(err)
			}
			return done, pid
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("the child never started")
	return nil, 0
}

func assertGone(t *testing.T, pid int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if err := syscall.Kill(pid, 0); err == syscall.ESRCH {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("process %d outlived the call", pid)
}

func TestChildIsStoppedWhenTheContextIsCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done, pid := startedChild(t, helperChild(t, "sleep"), ctx)
	cancel()
	select {
	case err := <-done:
		if err == nil || codeOf(t, err) != e.CodeTimeout || !strings.Contains(err.Error(), "canceled") {
			t.Fatalf("err = %v, want a timeout error naming the cancellation", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("Plan did not return after the context was canceled")
	}
	assertGone(t, pid)
}

func TestChildIsStoppedWhenItsTimeoutPasses(t *testing.T) {
	child := helperChild(t, "sleep")
	child.Timeout = 500 * time.Millisecond
	done, pid := startedChild(t, child, context.Background())
	select {
	case err := <-done:
		if err == nil || codeOf(t, err) != e.CodeTimeout || !strings.Contains(err.Error(), "did not finish within") {
			t.Fatalf("err = %v, want a timeout error", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("Plan did not return after its timeout")
	}
	assertGone(t, pid)
}

func TestChildRefusesACanceledContextWithoutStartingAProcess(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	pidFile := filepath.Join(t.TempDir(), "pid")
	child := helperChild(t, "sleep")
	child.Env = append(child.Env, helperPIDFile+"="+pidFile)
	if _, err := child.Plan(ctx, Input{}); err == nil || codeOf(t, err) != e.CodeTimeout {
		t.Fatalf("err = %v, want a timeout error", err)
	}
	if _, err := os.Stat(pidFile); !os.IsNotExist(err) {
		t.Fatalf("a process was started for a canceled context: %v", err)
	}
}

// A planner that fetches a source tree leaves it in its temporary directory, and
// a child that is stopped cannot remove it. The directory is the parent's, made
// for the call and removed when the call ends, so a stopped child leaves nothing.
func TestAStoppedChildLeavesNoScratchBehind(t *testing.T) {
	parentTmp := t.TempDir()
	t.Setenv("TMPDIR", parentTmp)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	pidFile := filepath.Join(t.TempDir(), "scratch")
	child := helperChild(t, "scratch")
	child.Env = append(child.Env, helperPIDFile+"="+pidFile)
	done := make(chan error, 1)
	go func() {
		_, err := child.Plan(ctx, Input{})
		done <- err
	}()
	var scratch string
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) && scratch == "" {
		if raw, err := os.ReadFile(pidFile); err == nil && len(raw) > 0 {
			scratch = strings.TrimSpace(string(raw))
		}
		time.Sleep(20 * time.Millisecond)
	}
	if scratch == "" {
		t.Fatal("the child never started")
	}
	if filepath.Dir(scratch) != parentTmp {
		t.Fatalf("the child's temporary directory %q is not one made for it under %q", scratch, parentTmp)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("Plan did not return after the context was canceled")
	}
	if _, err := os.Stat(scratch); !os.IsNotExist(err) {
		t.Fatalf("the stopped child left %q behind: %v", scratch, err)
	}
	if entries, _ := os.ReadDir(parentTmp); len(entries) != 0 {
		t.Fatalf("the caller's temporary directory holds %d entries after the call", len(entries))
	}
}

// startedDescendantChild runs a child that starts a process of its own and
// returns the ids of both.
func startedDescendantChild(t *testing.T, child Child, ctx context.Context) (done <-chan error, childPID, descendantPID int) {
	t.Helper()
	descendantFile := filepath.Join(t.TempDir(), "descendant")
	child.Env = append(append([]string{}, child.Env...), helperDescendantFile+"="+descendantFile)
	done, childPID = startedChild(t, child, ctx)
	raw, err := os.ReadFile(descendantFile)
	if err != nil {
		t.Fatal(err)
	}
	descendantPID, err = strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	return done, childPID, descendantPID
}

// A process the child started, such as a Git command, is stopped with it, even
// one that ignores SIGTERM, whether the run is canceled or times out.
func TestAStoppedChildStopsTheProcessesItStarted(t *testing.T) {
	for _, mode := range []string{"descendant", "stubborn"} {
		t.Run(mode+" canceled", func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done, pid, descendant := startedDescendantChild(t, helperChild(t, mode), ctx)
			cancel()
			if err := <-done; err == nil || codeOf(t, err) != e.CodeTimeout {
				t.Fatalf("err = %v, want a timeout error", err)
			}
			assertGone(t, pid)
			assertGone(t, descendant)
		})
		t.Run(mode+" timed out", func(t *testing.T) {
			child := helperChild(t, mode)
			child.Timeout = time.Second
			done, pid, descendant := startedDescendantChild(t, child, context.Background())
			if err := <-done; err == nil || codeOf(t, err) != e.CodeTimeout {
				t.Fatalf("err = %v, want a timeout error", err)
			}
			assertGone(t, pid)
			assertGone(t, descendant)
		})
	}
}
