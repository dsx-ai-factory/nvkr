// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package validationplan

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestTakeSnapshotRefusesANamedPipeWithoutBlocking(t *testing.T) {
	dir := writePlanners(t, oneE2E)
	if err := syscall.Mkfifo(filepath.Join(dir, "pipe"), 0o600); err != nil {
		t.Skip("named pipes are unavailable:", err)
	}
	t.Setenv("TMPDIR", t.TempDir())
	done := make(chan error, 1)
	go func() {
		snap, err := takeSnapshot(dir)
		if snap != nil {
			_ = snap.Close()
		}
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil || codeOf(t, err) != e.CodeUsage {
			t.Fatalf("err = %v, want a usage error for a file that is not regular", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the snapshot blocked on a named pipe")
	}
	if left, _ := filepath.Glob(filepath.Join(os.Getenv("TMPDIR"), "nvkr-planners-*")); len(left) != 0 {
		t.Fatalf("the failed snapshot left %v behind", left)
	}
}
