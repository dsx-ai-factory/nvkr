// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package catalog

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func authoredCatalogFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	registry := strings.Replace(pinnedToolRegistry, "    materials: {recipe: recipe}", "    files: [recipes]\n    materials: {recipes/artifacts/inventory.yaml: recipe}", 1)
	registry = strings.Replace(registry, `'{{.Material "recipe"}}'`, `'{{.File "recipes"}}'`, 1)
	for name, data := range map[string]string{RegistryFile: registry, LockFile: pinnedToolLock, "recipes/registry.yaml": "external: recipe data\n", "recipes/values.yaml": "value: initial\n"} {
		filename := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(filename), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filename, []byte(data), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(root, "recipes/empty"), 0755); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestAuthoredFilesCaptureAndAdmission(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*testing.T, string)
		code   e.Code
	}{
		{name: "directory and nested material"},
		{name: "symlink", change: func(t *testing.T, root string) {
			if err := os.Symlink("values.yaml", filepath.Join(root, "recipes/link")); err != nil {
				t.Fatal(err)
			}
		}, code: e.CodeInvalidCatalog},
		{name: "collision", change: func(t *testing.T, root string) {
			if err := os.MkdirAll(filepath.Join(root, "recipes/artifacts"), 0755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(root, "recipes/artifacts/inventory.yaml"), []byte("fixture"), 0644); err != nil {
				t.Fatal(err)
			}
		}, code: e.CodeInvalidCatalog},
		{name: "file ancestor", change: func(t *testing.T, root string) {
			if err := os.WriteFile(filepath.Join(root, "recipes/artifacts"), []byte("file"), 0644); err != nil {
				t.Fatal(err)
			}
		}, code: e.CodeInvalidCatalog},
		{name: "byte limit", change: func(t *testing.T, root string) {
			if err := os.WriteFile(filepath.Join(root, "recipes/large"), make([]byte, MaxCatalogFileBytes+1), 0644); err != nil {
				t.Fatal(err)
			}
		}, code: e.CodeInvalidCatalog},
		{name: "overlap", change: func(t *testing.T, root string) {
			replaceAuthoredRegistry(t, root, "files: [recipes]", "files: [recipes, recipes/values.yaml]")
		}, code: e.CodeInvalidCatalog},
		{name: "traversal", change: func(t *testing.T, root string) {
			replaceAuthoredRegistry(t, root, "files: [recipes]", "files: [../recipes]")
		}, code: e.CodeInvalidCatalog},
		{name: "absolute", change: func(t *testing.T, root string) {
			replaceAuthoredRegistry(t, root, "files: [recipes]", "files: [/recipes]")
		}, code: e.CodeInvalidCatalog},
		{name: "unknown file token", change: func(t *testing.T, root string) {
			replaceAuthoredRegistry(t, root, `{{.File "recipes"}}`, `{{.File "unknown"}}`)
		}, code: e.CodeInvalidCatalog},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := authoredCatalogFixture(t)
			if tc.change != nil {
				tc.change(t, root)
			}
			loaded, err := LoadContext(t.Context(), Dir(root))
			if got := catalogErrorCode(err); got != tc.code {
				t.Fatalf("code %s want %s: %v", got, tc.code, err)
			}
			if err != nil {
				return
			}
			tree := loaded.Components["bundle"].Files[0]
			if len(tree.Entries) != 4 || tree.Entries[1].Path != "recipes/empty" || !tree.Entries[1].Directory {
				t.Fatalf("lost complete membership: %+v", tree)
			}
		})
	}
}

func replaceAuthoredRegistry(t *testing.T, root, before, after string) {
	t.Helper()
	name := filepath.Join(root, RegistryFile)
	raw, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), before) {
		t.Fatal("fixture replacement absent")
	}
	if err := os.WriteFile(name, []byte(strings.Replace(string(raw), before, after, 1)), 0644); err != nil {
		t.Fatal(err)
	}
}

func TestAuthoredFilesInventoryOwnership(t *testing.T) {
	root := authoredCatalogFixture(t)
	nested := filepath.Join(root, "tools/disk-inspector")
	if err := os.MkdirAll(nested, 0755); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string]string{RegistryFile: pinnedToolRegistry, LockFile: pinnedToolLock} {
		if err := os.WriteFile(filepath.Join(nested, name), []byte(data), 0644); err != nil {
			t.Fatal(err)
		}
	}
	inventory, err := InventoryContext(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	if len(inventory) != 2 || inventory[0].Path != "." || inventory[1].Path != "tools/disk-inspector" {
		t.Fatalf("wrong registries: %+v", inventory)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := LoadContext(ctx, Dir(root)); catalogErrorCode(err) != e.CodeTimeout {
		t.Fatalf("cancellation: %v", err)
	}
}

func TestAuthoredFilesMaintenanceDiscovery(t *testing.T) {
	root := authoredCatalogFixture(t)
	if _, err := DescribeStackContext(t.Context(), root, ".", nil); err != nil {
		t.Fatalf("inspection cannot read authored tree: %v", err)
	}
	names := []string{"recipes/registry.yaml", "recipes/values.yaml", RegistryFile, LockFile}
	filtered, err := FilterProducerFilesContext(t.Context(), root, names)
	if err != nil {
		t.Fatal(err)
	}
	if len(filtered) != 2 || filtered[0] != LockFile || filtered[1] != RegistryFile {
		t.Fatalf("maintenance discovered producer-owned files: %v", filtered)
	}
}

func TestAuthoredFileDoesNotHideNestedCatalog(t *testing.T) {
	root := authoredCatalogFixture(t)
	replaceAuthoredRegistry(t, root, "files: [recipes]", "files: [recipes/registry.yaml]")
	replaceAuthoredRegistry(t, root, `'{{.File "recipes"}}'`, `'{{.File "recipes/registry.yaml"}}', '{{.Material "recipes/artifacts/inventory.yaml"}}'`)
	_, err := FilterProducerFilesContext(t.Context(), root, []string{RegistryFile, LockFile, "recipes/registry.yaml"})
	if catalogErrorCode(err) != e.CodeInvalidCatalog {
		t.Fatalf("individual file declaration hid an invalid nested catalog: %v", err)
	}
}
