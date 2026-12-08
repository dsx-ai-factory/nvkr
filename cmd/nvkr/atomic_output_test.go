// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	nvkrerr "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestWriteAtomicRejectsCanceledContextBeforeOutput(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	path := filepath.Join(t.TempDir(), "output.json")
	err := writeAtomic(ctx, path, []byte("payload"), 0o640)
	if cliErrorCode(err) != nvkrerr.CodeTimeout {
		t.Fatalf("got %v, want %s", err, nvkrerr.CodeTimeout)
	}
	if _, statErr := os.Lstat(path); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("canceled write created output: %v", statErr)
	}
}

func TestWriteAtomicPublishesCompleteFileWithRequestedMode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "output.json")
	want := []byte("complete payload")
	if err := writeAtomic(context.Background(), path, want, 0o640); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if gotMode := info.Mode().Perm(); gotMode != 0o640 {
		t.Fatalf("got mode %o, want 640", gotMode)
	}
	matches, err := filepath.Glob(filepath.Join(filepath.Dir(path), ".nvkr-*.tmp"))
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 0 {
		t.Fatalf("successful write leaked temporary files: %v", matches)
	}
}

func TestWriteAtomicDirectoryOpenFailurePreservesOutput(t *testing.T) {
	for _, existing := range []bool{false, true} {
		t.Run(fmt.Sprintf("existing=%t", existing), func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "output.json")
			if existing {
				if err := os.WriteFile(path, []byte("original"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			// Creation and rename need write/search permission, while opening
			// the parent for syncing also needs read permission.
			if err := os.Chmod(dir, 0o300); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := os.Chmod(dir, 0o700); err != nil {
					t.Error(err)
				}
			})
			if directory, err := os.Open(dir); err == nil {
				_ = directory.Close()
				t.Skip("host permits opening an unreadable directory")
			} else if !errors.Is(err, os.ErrPermission) {
				t.Fatal(err)
			}
			err := writeAtomic(t.Context(), path, []byte("replacement"), 0o644)
			if cliErrorCode(err) != nvkrerr.CodeInternal || !errors.Is(err, os.ErrPermission) {
				t.Fatalf("got %v, want coded directory permission failure", err)
			}
			if err := os.Chmod(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			raw, readErr := os.ReadFile(path)
			if existing {
				if readErr != nil || string(raw) != "original" {
					t.Fatalf("failed output replaced original: %q, %v", raw, readErr)
				}
			} else if !errors.Is(readErr, os.ErrNotExist) {
				t.Fatalf("failed output created file: %q, %v", raw, readErr)
			}
			entries, err := os.ReadDir(dir)
			if err != nil {
				t.Fatal(err)
			}
			wantEntries := 0
			if existing {
				wantEntries = 1
			}
			if len(entries) != wantEntries {
				t.Fatalf("failed output leaked temporary files: %v", entries)
			}
		})
	}
}

type failingAtomicOutputDirectory struct {
	*os.File
	syncErr  error
	closeErr error
	closes   int
}

func (d *failingAtomicOutputDirectory) Sync() error {
	return d.syncErr
}

func (d *failingAtomicOutputDirectory) Close() error {
	d.closes++
	return errors.Join(d.File.Close(), d.closeErr)
}

func TestWriteAtomicDurabilityFailureReportsCommittedOutput(t *testing.T) {
	for _, stage := range []string{"sync", "close"} {
		t.Run(stage, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "output.json")
			if err := os.WriteFile(path, []byte("original"), 0o600); err != nil {
				t.Fatal(err)
			}
			failure := errors.New("injected directory " + stage + " failure")
			var directory *failingAtomicOutputDirectory
			err := writeAtomicWithDirectory(t.Context(), path, []byte("replacement"), 0o644, func(dir string) (atomicOutputDirectory, error) {
				file, err := os.Open(dir)
				if err != nil {
					return nil, err
				}
				directory = &failingAtomicOutputDirectory{File: file}
				if stage == "sync" {
					directory.syncErr = failure
				} else {
					directory.closeErr = failure
				}
				return directory, nil
			})
			if cliErrorCode(err) != nvkrerr.CodeInternal || !errors.Is(err, errAtomicOutputCommitted) || !errors.Is(err, failure) {
				t.Fatalf("got %v, want coded committed-output failure", err)
			}
			if !strings.Contains(err.Error(), "output was replaced but its durability could not be confirmed") {
				t.Fatalf("missing committed-output diagnostic: %v", err)
			}
			if directory.closes != 1 {
				t.Fatalf("directory closed %d times, want once", directory.closes)
			}
			raw, readErr := os.ReadFile(path)
			if readErr != nil || string(raw) != "replacement" {
				t.Fatalf("committed output=%q, %v", raw, readErr)
			}
			entries, err := os.ReadDir(filepath.Dir(path))
			if err != nil || len(entries) != 1 {
				t.Fatalf("committed output left temporary files: %v, %v", entries, err)
			}
		})
	}
}
