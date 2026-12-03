// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sourcegit

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/dsx-ai-factory/nvkr/internal/securepath"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestExportPinnedTree(t *testing.T) {
	dir, commit, tree, pins := submoduleFixture(t, "")
	root, _, err := securepath.OpenDirectory(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	index, _, err := securepath.OpenDirectory(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer index.Close()
	destinationPath := t.TempDir()
	destination, _, err := securepath.OpenDirectory(destinationPath)
	if err != nil {
		t.Fatal(err)
	}
	defer destination.Close()
	baseline, err := Baseline(os.Getenv("PATH"))
	if err != nil {
		t.Fatal(err)
	}
	if err := ExportPinnedTree(t.Context(), baseline, root, index, destination, commit, tree, pins); err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile(filepath.Join(dir, ".gitmodules"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(destinationPath, ".gitmodules"))
	if err != nil || string(got) != string(want) {
		t.Fatalf("export descriptor: %q, %v", got, err)
	}
}

func TestExportPinnedTreeRejectsUnpinnedMetadata(t *testing.T) {
	for _, relative := range []string{"info/attributes", "info/grafts", "objects/info/alternates", "objects/info/http-alternates"} {
		t.Run(relative, func(t *testing.T) {
			dir, commit, tree, pins := submoduleFixture(t, "")
			path := filepath.Join(dir, ".git", relative)
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte("untracked configuration\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			root, _, err := securepath.OpenDirectory(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			index, _, err := securepath.OpenDirectory(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer index.Close()
			destination, _, err := securepath.OpenDirectory(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer destination.Close()
			baseline, err := Baseline(os.Getenv("PATH"))
			if err != nil {
				t.Fatal(err)
			}
			if err := ExportPinnedTree(t.Context(), baseline, root, index, destination, commit, tree, pins); errorCode(err) != e.CodeEngineCapability {
				t.Fatalf("export error=%v", err)
			}
		})
	}
}
