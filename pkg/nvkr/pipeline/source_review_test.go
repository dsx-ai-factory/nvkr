// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"golang.org/x/sys/unix"
)

func TestPreparedTreeDigestFailureCategories(t *testing.T) {
	for _, scenario := range []struct {
		name string
		want e.Code
	}{
		{"matching", ""},
		{"canceled", e.CodeTimeout},
		{"deadline", e.CodeTimeout},
		{"nil context", e.CodeFetchFailed},
		{"mismatch", e.CodeFetchFailed},
		{"missing reconstructed tree", e.CodeFetchFailed},
		{"missing actual tree", e.CodeFetchFailed},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			actual, expected := t.TempDir(), t.TempDir()
			ctx := t.Context()
			switch scenario.name {
			case "nil context":
				ctx = nil
			case "canceled":
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(ctx)
				cancel()
			case "deadline":
				var cancel context.CancelFunc
				ctx, cancel = context.WithDeadline(ctx, time.Now().Add(-time.Second))
				defer cancel()
			case "mismatch":
				if err := os.WriteFile(filepath.Join(actual, "extra"), []byte("drift"), 0o600); err != nil {
					t.Fatal(err)
				}
			case "missing reconstructed tree":
				expected = filepath.Join(expected, "missing")
			case "missing actual tree":
				actual = filepath.Join(actual, "missing")
			}
			digest, err := preparedTreeDigest(ctx, actual, expected)
			if code(err) != scenario.want {
				t.Fatalf("digest error=%v, want %s", err, scenario.want)
			}
			if err != nil && digest != "" || err == nil && digest == "" {
				t.Fatalf("digest=%q does not match comparison result: %v", digest, err)
			}
			if scenario.want == e.CodeTimeout && !e.Retryable(err) {
				t.Fatalf("canceled comparison lost retryable classification: %v", err)
			}
		})
	}
}

func TestSourceCopyPreservesSymlinkModesAcrossMasks(t *testing.T) {
	maskText := os.Getenv("NVKR_TEST_LINK_COPY_MASK")
	if maskText == "" {
		binary, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		for _, mask := range []string{"022", "077"} {
			t.Run(mask, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
				defer cancel()
				cmd := exec.CommandContext(ctx, binary, "-test.run=^TestSourceCopyPreservesSymlinkModesAcrossMasks$", "-test.timeout=20s")
				cmd.Env = append(os.Environ(), "NVKR_TEST_LINK_COPY_MASK="+mask)
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("isolated copy mask %s: %v\n%s", mask, err, out)
				}
			})
		}
		return
	}
	mask, err := strconv.ParseUint(maskText, 8, 9)
	if err != nil {
		t.Fatal(err)
	}
	// The sole test in this child process owns its mask; the parent is untouched.
	previous := unix.Umask(0o022)
	defer unix.Umask(previous)
	source, destination := t.TempDir(), t.TempDir()
	targetFile := filepath.Join(t.TempDir(), "outside")
	if err := os.WriteFile(targetFile, []byte("untouched target"), 0o600); err != nil {
		t.Fatal(err)
	}
	targets := map[string]string{"absolute": targetFile, "relative": "../missing/target"}
	for name, target := range targets {
		if err := os.Symlink(target, filepath.Join(source, name)); err != nil {
			t.Fatal(err)
		}
	}
	before, err := sourceTreeDigestContext(t.Context(), source)
	if err != nil {
		t.Fatal(err)
	}
	unix.Umask(int(mask))
	if err := copySourceTreeContext(t.Context(), source, destination, 0); err != nil {
		t.Fatal(err)
	}
	after, err := sourceTreeDigestContext(t.Context(), destination)
	if err != nil || after != before {
		t.Fatalf("copy under mask %s changed closure: %s != %s: %v", maskText, after, before, err)
	}
	for name, target := range targets {
		got, err := os.Readlink(filepath.Join(destination, name))
		if err != nil || got != target {
			t.Fatalf("copied target=%q, want %q: %v", got, target, err)
		}
	}
	info, err := os.Stat(targetFile)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("copy followed the absolute link and changed its target mode: %v %v", info, err)
	}
}
