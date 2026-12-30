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

func TestReadFileRefusesANamedPipeWithoutWaiting(t *testing.T) {
	dir := writePlanners(t, "x")
	pipe := filepath.Join(dir, "pipe.yaml")
	if err := syscall.Mkfifo(pipe, 0o600); err != nil {
		t.Skipf("no named pipes here: %v", err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := ReadFile(dir, "pipe.yaml", 10)
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil || codeOf(t, err) != e.CodeUsage {
			t.Fatalf("err = %v, want a usage error", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the read waited for a writer")
	}
}

// A directory that is replaced after it was listed is opened the way a
// directory is, so a pipe in its place is refused at once.
func TestOpenRootDirRefusesWhatIsNotADirectoryWithoutWaiting(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "d"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "f"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(dir, "p"), 0o600); err != nil {
		t.Skip("named pipes are unavailable:", err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()

	f, err := openRootDir(root, "d")
	if err != nil {
		t.Fatalf("a directory was refused: %v", err)
	}
	_ = f.Close()
	for _, name := range []string{"f", "p"} {
		done := make(chan error, 1)
		go func() {
			f, err := openRootDir(root, name)
			if f != nil {
				_ = f.Close()
			}
			done <- err
		}()
		select {
		case err := <-done:
			if err == nil || codeOf(t, err) != e.CodeUsage {
				t.Fatalf("%s: err = %v, want a usage error", name, err)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s: opening it as a directory waited", name)
		}
	}
}
