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
	t.Setenv(helperPIDFile, pidFile)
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
	t.Setenv(helperPIDFile, pidFile)
	if _, err := helperChild(t, "sleep").Plan(ctx, Input{}); err == nil || codeOf(t, err) != e.CodeTimeout {
		t.Fatalf("err = %v, want a timeout error", err)
	}
	if _, err := os.Stat(pidFile); !os.IsNotExist(err) {
		t.Fatalf("a process was started for a canceled context: %v", err)
	}
}
