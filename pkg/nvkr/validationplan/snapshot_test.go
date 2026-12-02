// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package validationplan

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/lifecycle"
)

// readingPlanner reads its own configuration file when it runs, as a built-in
// planner reads its own documents, and records what it read.
type readingPlanner struct {
	read   string
	target Target
}

func (p *readingPlanner) Plan(_ context.Context, in Input) (Result, error) {
	raw, err := ReadFile(in.Root, "fake/planner.json", 1<<20)
	if err != nil {
		return Result{}, err
	}
	p.read = string(raw)
	return Result{Targets: []Target{p.target}}, nil
}

func TestTakeSnapshotCopiesEveryFileAndCloseRemovesIt(t *testing.T) {
	dir := writePlanners(t, oneE2E)
	if err := os.Mkdir(filepath.Join(dir, "fake"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "fake", "planner.json"), []byte(`{"a":1}`), 0o644); err != nil {
		t.Fatal(err)
	}
	snap, err := TakeSnapshot(dir)
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{ConfigFile: oneE2E, "fake/planner.json": `{"a":1}`} {
		got, err := os.ReadFile(filepath.Join(snap.Dir(), filepath.FromSlash(name)))
		if err != nil || string(got) != want {
			t.Errorf("snapshot %s = %q, %v, want %q", name, got, err, want)
		}
	}
	if snap.Dir() == dir {
		t.Fatal("the snapshot is the original directory")
	}
	if err := snap.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(snap.Dir()); !os.IsNotExist(err) {
		t.Fatalf("the snapshot is still there after Close: %v", err)
	}
}

func TestTakeSnapshotFailsClosed(t *testing.T) {
	tests := []struct {
		name  string
		build func(t *testing.T, dir string)
	}{
		{"a symbolic link", func(t *testing.T, dir string) {
			if err := os.Symlink(filepath.Join(dir, ConfigFile), filepath.Join(dir, "link")); err != nil {
				t.Skip("symbolic links are unavailable:", err)
			}
		}},
		{"a file over the size limit", func(t *testing.T, dir string) {
			big := make([]byte, snapshotFileLimit+1)
			if err := os.WriteFile(filepath.Join(dir, "big"), big, 0o644); err != nil {
				t.Fatal(err)
			}
		}},
		{"too many files", func(t *testing.T, dir string) {
			for i := 0; i <= snapshotMaxFiles; i++ {
				if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("f%d", i)), nil, 0o644); err != nil {
					t.Fatal(err)
				}
			}
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			scratch := t.TempDir()
			t.Setenv("TMPDIR", scratch)
			dir := writePlanners(t, oneE2E)
			tc.build(t, dir)
			snap, err := TakeSnapshot(dir)
			if err == nil {
				_ = snap.Close()
				t.Fatal("a snapshot was taken")
			}
			if snap != nil || codeOf(t, err) != e.CodeUsage {
				t.Fatalf("snap = %v, err = %v, want a usage error and no snapshot", snap, err)
			}
			left, _ := filepath.Glob(filepath.Join(scratch, "nvkr-planners-*"))
			if len(left) != 0 {
				t.Fatalf("a failed snapshot left %v behind", left)
			}
		})
	}
}

func TestGenerateReadsPlannerFilesFromTheSnapshotTakenBeforeTheRelease(t *testing.T) {
	scratch := t.TempDir()
	t.Setenv("TMPDIR", scratch)
	dir := writePlanners(t, oneE2E)
	if err := os.Mkdir(filepath.Join(dir, "fake"), 0o755); err != nil {
		t.Fatal(err)
	}
	original := `{"stream":"original"}`
	file := filepath.Join(dir, "fake", "planner.json")
	if err := os.WriteFile(file, []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}
	// A planner's own document, not config.yaml, is replaced while the release
	// is fetched.
	read := func(context.Context, string, string, lifecycle.QualificationRuntimeOptions) (lifecycle.ReleaseBuild, error) {
		if err := os.WriteFile(file, []byte(`{"stream":"replaced"}`), 0o644); err != nil {
			t.Fatal(err)
		}
		return described(reference, output("a", "a")), nil
	}
	planner := &readingPlanner{target: runnable("fake", "e2e/a")}
	if _, err := generate(context.Background(), generateReq(dir), map[string]Planner{"fake": planner}, lifecycle.QualificationRuntimeOptions{}, read); err != nil {
		t.Fatal(err)
	}
	if planner.read != original {
		t.Fatalf("the planner read %q, want the file as it was before the release was fetched", planner.read)
	}
	left, _ := filepath.Glob(filepath.Join(scratch, "nvkr-planners-*"))
	if len(left) != 0 {
		t.Fatalf("the snapshot was left behind: %v", left)
	}
}
