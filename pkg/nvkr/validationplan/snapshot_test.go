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
	if err := os.MkdirAll(filepath.Join(dir, "fake"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "fake", "planner.json"), []byte(`{"a":1}`), 0o644); err != nil {
		t.Fatal(err)
	}
	snap, err := takeSnapshot(dir)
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
		{"too many directories", func(t *testing.T, dir string) {
			for i := 0; i <= snapshotMaxFiles; i++ {
				if err := os.Mkdir(filepath.Join(dir, fmt.Sprintf("d%d", i)), 0o755); err != nil {
					t.Fatal(err)
				}
			}
		}},
		{"more bytes than the total limit", func(t *testing.T, dir string) {
			// Each file is under the per-file limit, and together they pass the total.
			chunk := make([]byte, snapshotFileLimit)
			for i := 0; i < snapshotTotalLimit/snapshotFileLimit+1; i++ {
				if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("big%d", i)), chunk, 0o644); err != nil {
					t.Fatal(err)
				}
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
			snap, err := takeSnapshot(dir)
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
	if err := os.MkdirAll(filepath.Join(dir, "fake"), 0o755); err != nil {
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
		return described(reference, output("a", "a"), cliOutput()), nil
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

func TestTakeSnapshotWhenTheTemporaryDirectoryIsInsideThePlannersDirectory(t *testing.T) {
	dir := writePlanners(t, oneE2E)
	inside := filepath.Join(dir, ".tmp")
	if err := os.Mkdir(inside, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", inside)
	snap, err := takeSnapshot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = snap.Close() }()
	if got, err := os.ReadFile(filepath.Join(snap.Dir(), ConfigFile)); err != nil || string(got) != oneE2E {
		t.Fatalf("config = %q, %v, want the planners configuration", got, err)
	}
	// The copy holds the directory as it was, without a copy of itself.
	entries, err := os.ReadDir(filepath.Join(snap.Dir(), ".tmp"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("the snapshot holds a nested copy of itself: %v", entries)
	}
}

func TestReadRootFileReadsThroughTheRootItWasGiven(t *testing.T) {
	parent := t.TempDir()
	original := filepath.Join(parent, "planners")
	if err := os.Mkdir(original, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(original, "a.yaml"), []byte("original"), 0o644); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(original)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	// The pathname is replaced by another directory while the root is held.
	if err := os.Rename(original, filepath.Join(parent, "moved")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(original, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(original, "a.yaml"), []byte("replacement"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := readRootFile(root, "a.yaml", 1<<10)
	if err != nil || string(got) != "original" {
		t.Fatalf("read %q, %v, want the file the root was opened on", got, err)
	}
	if _, err := readRootFile(root, "../escape", 1<<10); err == nil || codeOf(t, err) != e.CodeUsage {
		t.Fatalf("err = %v, want a path outside the root refused", err)
	}
}

func TestTakeSnapshotWhenThePlannersDirectoryIsRelative(t *testing.T) {
	parent := t.TempDir()
	dir := filepath.Join(parent, "planners")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ConfigFile), []byte(oneE2E), 0o644); err != nil {
		t.Fatal(err)
	}
	inside := filepath.Join(dir, ".tmp")
	if err := os.Mkdir(inside, 0o755); err != nil {
		t.Fatal(err)
	}
	// The temporary directory is absolute and the planners directory is not.
	t.Setenv("TMPDIR", inside)
	t.Chdir(parent)
	snap, err := takeSnapshot("planners")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = snap.Close() }()
	entries, err := os.ReadDir(filepath.Join(snap.Dir(), ".tmp"))
	if err != nil || len(entries) != 0 {
		t.Fatalf("the snapshot holds %v, %v, want no nested copy of itself", entries, err)
	}
	if got, err := os.ReadFile(filepath.Join(snap.Dir(), ConfigFile)); err != nil || string(got) != oneE2E {
		t.Fatalf("config = %q, %v", got, err)
	}
}

func TestTakeSnapshotCopiesWhenThePlannersDirectoryIsRelativeAndTheDestinationIsOutside(t *testing.T) {
	parent := t.TempDir()
	dir := filepath.Join(parent, "planners")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ConfigFile), []byte(oneE2E), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", t.TempDir())
	t.Chdir(parent)
	snap, err := takeSnapshot("planners")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = snap.Close() }()
	if got, err := os.ReadFile(filepath.Join(snap.Dir(), ConfigFile)); err != nil || string(got) != oneE2E {
		t.Fatalf("config = %q, %v", got, err)
	}
}

func TestTakeSnapshotWhenAParentOfTheWorkingDirectoryIsALink(t *testing.T) {
	// A default macOS temporary directory is reached through a link, so the
	// working directory can be spelled through one while the destination is not.
	parent := t.TempDir()
	real := filepath.Join(parent, "real")
	if err := os.Mkdir(real, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, filepath.Join(parent, "link")); err != nil {
		t.Skip("symbolic links are unavailable:", err)
	}
	dir := filepath.Join(real, "planners")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ConfigFile), []byte(oneE2E), 0o644); err != nil {
		t.Fatal(err)
	}
	inside := filepath.Join(dir, ".tmp")
	if err := os.Mkdir(inside, 0o755); err != nil {
		t.Fatal(err)
	}
	// The temporary directory is the resolved path. The working directory is the link.
	t.Setenv("TMPDIR", inside)
	t.Chdir(filepath.Join(parent, "link"))
	snap, err := takeSnapshot("planners")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = snap.Close() }()
	entries, err := os.ReadDir(filepath.Join(snap.Dir(), ".tmp"))
	if err != nil || len(entries) != 0 {
		t.Fatalf("the snapshot holds %v, %v, want no nested copy of itself", entries, err)
	}
}

// The entry limit is one budget for the whole tree. A subdirectory that sorts
// before its siblings must not let the siblings escape the count.
func TestTakeSnapshotCountsEntriesAcrossDirectories(t *testing.T) {
	fill := func(t *testing.T, dir string, files int) {
		t.Helper()
		for i := 0; i < files; i++ {
			if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("f%03d", i)), nil, 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	nested := func(t *testing.T, rootFiles, childFiles int) string {
		t.Helper()
		dir := writePlanners(t, oneE2E)
		// The planners directory already holds config.yaml and the planner's own
		// file, so the counts below leave room for them.
		child := filepath.Join(dir, "a")
		if err := os.Mkdir(child, 0o755); err != nil {
			t.Fatal(err)
		}
		fill(t, dir, rootFiles)
		fill(t, child, childFiles)
		return dir
	}
	existing := countEntries(t, writePlanners(t, oneE2E))
	t.Run("a tree at the limit is accepted", func(t *testing.T) {
		// 1 directory, and the rest split across both levels.
		rootFiles := (snapshotMaxFiles - existing - 1) / 2
		childFiles := snapshotMaxFiles - existing - 1 - rootFiles
		snap, err := takeSnapshot(nested(t, rootFiles, childFiles))
		if err != nil {
			t.Fatalf("a tree of exactly %d entries was refused: %v", snapshotMaxFiles, err)
		}
		_ = snap.Close()
	})
	t.Run("a tree one entry over the limit is refused", func(t *testing.T) {
		rootFiles := (snapshotMaxFiles - existing - 1) / 2
		childFiles := snapshotMaxFiles - existing - rootFiles
		snap, err := takeSnapshot(nested(t, rootFiles, childFiles))
		if err == nil {
			_ = snap.Close()
			t.Fatal("a tree one entry over the limit was accepted")
		}
		if codeOf(t, err) != e.CodeUsage {
			t.Fatalf("code = %v, want usage", codeOf(t, err))
		}
	})
	t.Run("each level filled to the per-directory limit is refused", func(t *testing.T) {
		snap, err := takeSnapshot(nested(t, snapshotMaxFiles-2, snapshotMaxFiles-1))
		if err == nil {
			_ = snap.Close()
			t.Fatal("two levels that each fit alone were accepted together")
		}
		if codeOf(t, err) != e.CodeUsage {
			t.Fatalf("code = %v, want usage", codeOf(t, err))
		}
	})
}

// countEntries is the number of files and directories under dir.
func countEntries(t *testing.T, dir string) int {
	t.Helper()
	n := 0
	err := filepath.WalkDir(dir, func(path string, _ os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path != dir {
			n++
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return n
}
