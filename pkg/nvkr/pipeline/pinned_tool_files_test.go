// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/material"
)

func TestPinnedToolAuthoredStaging(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*testing.T, string)
		code   e.Code
	}{
		{name: "read-only captured bytes"},
		{name: "substituted bytes", change: func(t *testing.T, root string) {
			name := filepath.Join(root, "recipes/config")
			if err := os.Chmod(name, 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(name, []byte("changed"), 0600); err != nil {
				t.Fatal(err)
			}
		}, code: e.CodeVerifyFailed},
		{name: "extra file", change: func(t *testing.T, root string) {
			dir := filepath.Join(root, "recipes")
			if err := os.Chmod(dir, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "extra"), nil, 0444); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(dir, 0555); err != nil {
				t.Fatal(err)
			}
		}, code: e.CodeVerifyFailed},
		{name: "extra empty directory", change: func(t *testing.T, root string) {
			dir := filepath.Join(root, "recipes")
			if err := os.Chmod(dir, 0755); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(filepath.Join(dir, "extra"), 0555); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(dir, 0555); err != nil {
				t.Fatal(err)
			}
		}, code: e.CodeVerifyFailed},
		{name: "missing empty directory", change: func(t *testing.T, root string) {
			dir := filepath.Join(root, "recipes")
			if err := os.Chmod(dir, 0755); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(filepath.Join(dir, "empty")); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(dir, 0555); err != nil {
				t.Fatal(err)
			}
		}, code: e.CodeVerifyFailed},
		{name: "directory mode", change: func(t *testing.T, root string) {
			if err := os.Chmod(filepath.Join(root, "recipes/empty"), 0500); err != nil {
				t.Fatal(err)
			}
		}, code: e.CodeVerifyFailed},
		{name: "directory special bits", change: func(t *testing.T, root string) {
			if err := os.Chmod(filepath.Join(root, "recipes/empty"), 0555|os.ModeSticky); err != nil {
				t.Fatal(err)
			}
		}, code: e.CodeVerifyFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			node := pinnedToolNode([]byte("tool"))
			data := []byte("captured")
			node.Files = []material.FileTree{{Path: "recipes", Entries: []material.FileEntry{{Path: "recipes", Directory: true, Mode: 0755}, {Path: "recipes/config", Mode: 0644, Data: data, Size: int64(len(data)), Digest: FileDigest(data)}, {Path: "recipes/empty", Directory: true, Mode: 0755}}}}
			staged, err := stagePinnedToolFiles(t.Context(), node, nil, t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := removePrivateTree(staged.root); err != nil {
					t.Error(err)
				}
			})
			raw, err := os.ReadFile(filepath.Join(staged.root, "recipes/config"))
			if err != nil || string(raw) != "captured" {
				t.Fatalf("staged bytes: %s, %v", raw, err)
			}
			info, err := os.Stat(filepath.Join(staged.root, "recipes/config"))
			if err != nil || info.Mode().Perm() != 0444 {
				t.Fatalf("file is not read-only: %v", err)
			}
			if _, err := os.Stat(filepath.Join(staged.root, "recipes/empty")); err != nil {
				t.Fatal(err)
			}
			if tc.change != nil {
				tc.change(t, staged.root)
			}
			if err := verifyPinnedToolFiles(t.Context(), staged); pinnedToolCode(err) != tc.code {
				t.Fatalf("verify: %v", err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			parent := t.TempDir()
			if _, err := stagePinnedToolFiles(ctx, node, nil, parent); pinnedToolCode(err) != e.CodeTimeout {
				t.Fatalf("canceled staging: %v", err)
			}
			children, err := os.ReadDir(parent)
			if err != nil || len(children) != 0 {
				t.Fatalf("cancellation created output: %v %v", children, err)
			}
		})
	}
}

func TestPinnedToolAuthoredNestedMaterial(t *testing.T) {
	binding := "recipes/artifacts/inventory.yaml"
	payload := []byte("payload for " + binding + "\n")
	inputs, cleanup := testBuildMaterials(t, []material.Observation{{Binding: binding, Component: "inventory", Kind: "file", Architecture: "arm64", Digest: FileDigest(payload)}})
	defer cleanup()
	node := pinnedToolNode([]byte("tool"))
	node.Materials = []ir.MaterialBinding{{Binding: binding, Component: "inventory", Producer: "build-inventory"}}
	node.Files = []material.FileTree{{Path: "recipes", Entries: []material.FileEntry{{Path: "recipes", Directory: true, Mode: 0755}}}}
	staged, err := stagePinnedToolFiles(t.Context(), node, inputs, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := removePrivateTree(staged.root); err != nil {
			t.Error(err)
		}
	}()
	raw, err := os.ReadFile(filepath.Join(staged.root, binding))
	if err != nil || string(raw) != string(payload) {
		t.Fatalf("nested material: %q %v", raw, err)
	}
	if err := verifyPinnedToolFiles(t.Context(), staged); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"recipes", "recipes/artifacts"} {
		info, err := os.Stat(filepath.Join(staged.root, name))
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0555 {
			t.Fatalf("directory %s mode = %o, want 555", name, info.Mode().Perm())
		}
	}
	node.Materials[0].Component = "sibling"
	parent := t.TempDir()
	if _, err := stagePinnedToolFiles(t.Context(), node, inputs, parent); pinnedToolCode(err) != e.CodePipelineDrift {
		t.Fatalf("sibling material accepted: %v", err)
	}
	children, err := os.ReadDir(parent)
	if err != nil || len(children) != 0 {
		t.Fatal("rejected material created staging output")
	}
}
