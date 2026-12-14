// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package catalog

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/material"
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
		{name: "depth", change: func(t *testing.T, root string) {
			name := filepath.Join(root, "recipes", strings.Repeat("nested/", 16), "config")
			if err := os.MkdirAll(filepath.Dir(name), 0755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(name, []byte("too deep"), 0644); err != nil {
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

func TestAuthoredSharedTreeCapturedOnce(t *testing.T) {
	root := authoredCatalogFixture(t)
	for i := 0; i < 600; i++ {
		if err := os.WriteFile(filepath.Join(root, "recipes", fmt.Sprintf("item-%03d", i)), []byte("shared"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	replaceAuthoredRegistry(t, root, "  recipe:\n    builderType:", "  recipe:\n    files: [recipes]\n    builderType:")
	loaded, err := LoadContext(t.Context(), Dir(root))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(loaded.Components["recipe"].Files, loaded.Components["bundle"].Files) {
		t.Fatal("shared producer trees differ")
	}
	bound, err := BindContext(t.Context(), Dir(root))
	if err != nil {
		t.Fatal(err)
	}
	provider := bound.(*boundContextProvider)
	first, err := provider.readFileTree("recipes")
	if err != nil {
		t.Fatal(err)
	}
	count, size := provider.directoryEntries, provider.totalBytes
	if err := os.WriteFile(filepath.Join(root, "recipes/values.yaml"), []byte("after capture"), 0644); err != nil {
		t.Fatal(err)
	}
	again, err := provider.readFileTree("recipes")
	if err != nil {
		t.Fatal(err)
	}
	if count != provider.directoryEntries || size != provider.totalBytes || !reflect.DeepEqual(first, again) {
		t.Fatal("shared tree was recaptured or charged twice")
	}
	again.Entries[0].Path = "mutated"
	final, err := provider.readFileTree("recipes")
	if err != nil || !reflect.DeepEqual(first, final) {
		t.Fatal("caller modified cached capture")
	}
}

func TestAuthoredDirectoryOwnershipAdmission(t *testing.T) {
	for _, tc := range []struct {
		name, content string
		code          e.Code
	}{
		{"external registry", "external: data\n", ""},
		{"external sequence", "- external\n- registry\n", ""},
		{"external scalar", "external-registry\n", ""},
		{"NVKR kind", "kind: SourceBuildRegistry\n", e.CodeAmbiguous},
		{"NVKR version", "apiVersion: nvkr.dev/catalog/v3\n", e.CodeAmbiguous},
		{"duplicate kind", "kind: SourceBuildRegistry\nkind: OtherKind\n", e.CodeInvalidCatalog},
		{"duplicate version", "apiVersion: nvkr.dev/catalog/v3\napiVersion: foreign/v1\n", e.CodeInvalidCatalog},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := authoredCatalogFixture(t)
			name := filepath.Join(root, "recipes/tools/disk-inspector/registry.yaml")
			if err := os.MkdirAll(filepath.Dir(name), 0755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(name, []byte(tc.content), 0644); err != nil {
				t.Fatal(err)
			}
			_, err := InventoryContext(t.Context(), root)
			if catalogErrorCode(err) != tc.code {
				t.Fatalf("inventory: %v", err)
			}
			for _, names := range [][]string{{RegistryFile}, {RegistryFile, "recipes/registry.yaml", "recipes/tools/disk-inspector/registry.yaml"}} {
				for _, maintenance := range []bool{false, true} {
					_, err = filterProducerFiles(t.Context(), root, names, maintenance)
					if catalogErrorCode(err) != tc.code {
						t.Fatalf("names=%v maintenance=%t: %v", names, maintenance, err)
					}
				}
			}
		})
	}
}

func TestAuthoredDeclarationsRefuseBeforeCapture(t *testing.T) {
	for _, tc := range []struct {
		name  string
		paths []string
		code  e.Code
	}{
		{"valid", []string{"recipes", "config.yaml"}, ""},
		{"traversal", []string{"../recipes"}, e.CodeInvalidCatalog},
		{"absolute", []string{"/recipes"}, e.CodeInvalidCatalog},
		{"overlap", []string{"recipes", "recipes/config"}, e.CodeInvalidCatalog},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := material.ValidateFileDeclarations(tc.paths); catalogErrorCode(err) != tc.code {
				t.Fatalf("declaration admission: %v", err)
			}
		})
	}
}

func TestAuthoredDiscoveryDepthBoundary(t *testing.T) {
	for _, depth := range []int{16, 17} {
		t.Run(fmt.Sprint(depth), func(t *testing.T) {
			root := authoredCatalogFixture(t)
			name := strings.Repeat("nested/", depth) + "config"
			if err := os.MkdirAll(filepath.Dir(filepath.Join(root, name)), 0755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(root, name), []byte("config"), 0644); err != nil {
				t.Fatal(err)
			}
			replaceAuthoredRegistry(t, root, "files: [recipes]", "files: [recipes, "+name+"]")
			replaceAuthoredRegistry(t, root, "toolArgs: [bundle,", `toolArgs: [bundle, '{{.File "`+name+`"}}',`)
			want := e.Code("")
			if depth == 17 {
				want = e.CodeInvalidCatalog
			}
			if _, err := LoadContext(t.Context(), Dir(root)); catalogErrorCode(err) != want {
				t.Fatalf("load: %v", err)
			}
			for _, maintenance := range []bool{false, true} {
				if _, err := filterProducerFiles(t.Context(), root, []string{RegistryFile}, maintenance); catalogErrorCode(err) != want {
					t.Fatalf("maintenance=%t: %v", maintenance, err)
				}
			}
		})
	}
}

func TestAuthoredDiscoveryFragmentBoundaries(t *testing.T) {
	for _, tc := range []struct{ name, directory, reference string }{
		{"sibling outside inventory", ".", "../shared.yaml"},
		{"nested maximum reference", "catalogs/leaf", strings.Repeat("nested/", 14) + "shared.yaml"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, reg, raw, _ := fragmentFixture(t)
			reg.Imports[0].Path = tc.reference
			catalogDir := filepath.Join(dir, tc.directory)
			if err := os.MkdirAll(filepath.Dir(filepath.Join(catalogDir, tc.reference)), 0755); err != nil {
				t.Fatal(err)
			}
			writeFragmentFixture(t, filepath.Join(catalogDir, tc.reference), raw)
			writeFragmentRegistry(t, catalogDir, reg)
			names := []string{filepath.ToSlash(filepath.Join(tc.directory, RegistryFile))}
			for _, maintenance := range []bool{false, true} {
				got, err := filterProducerFiles(t.Context(), dir, names, maintenance)
				if err != nil || !reflect.DeepEqual(got, names) {
					t.Fatalf("maintenance=%t: %v, %v", maintenance, got, err)
				}
			}
		})
	}
}

func TestAuthoredDiscoveryRejectsIntermediateSymlink(t *testing.T) {
	for _, maintenance := range []bool{false, true} {
		t.Run(fmt.Sprintf("maintenance=%t", maintenance), func(t *testing.T) {
			outside := authoredCatalogFixture(t)
			root := t.TempDir()
			if err := os.Symlink(filepath.Dir(outside), filepath.Join(root, "redirect")); err != nil {
				t.Fatal(err)
			}
			name := "redirect/" + filepath.Base(outside) + "/registry.yaml"
			var err error
			if maintenance {
				_, err = FilterMaintenanceFilesContext(t.Context(), root, []string{name})
			} else {
				_, err = FilterProducerFilesContext(t.Context(), root, []string{name})
			}
			if catalogErrorCode(err) != e.CodeInvalidCatalog {
				t.Fatalf("intermediate symlink: %v", err)
			}
		})
	}
}

func TestAuthoredIndividualOwnership(t *testing.T) {
	for _, name := range []string{"args.yaml", "data/registry.yaml"} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			registry := strings.Replace(pinnedToolRegistry, "    materials: {recipe: recipe}", "    files: ["+name+"]\n    materials: {recipe: recipe}", 1)
			registry = strings.Replace(registry, "toolArgs: [bundle,", `toolArgs: [bundle, '{{.File "`+name+`"}}',`, 1)
			for relative, raw := range map[string]string{RegistryFile: registry, LockFile: pinnedToolLock, name: pinnedToolRegistry, "data/" + LockFile: pinnedToolLock} {
				filename := filepath.Join(root, relative)
				if err := os.MkdirAll(filepath.Dir(filename), 0755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filename, []byte(raw), 0644); err != nil {
					t.Fatal(err)
				}
			}
			got, err := FilterProducerFilesContext(t.Context(), root, []string{name, RegistryFile})
			want := []string{RegistryFile}
			if name == "data/registry.yaml" {
				want = []string{name, RegistryFile}
			}
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Fatalf("got %v, %v; want %v", got, err, want)
			}
		})
	}
}

func TestAuthoredCaptureNormalizesModes(t *testing.T) {
	for _, tc := range []struct {
		mode os.FileMode
		want uint32
	}{{0644, 0444}, {0664, 0444}, {0600, 0444}, {0755, 0555}, {0775, 0555}, {0700, 0555}} {
		t.Run(fmt.Sprintf("%o", tc.mode), func(t *testing.T) {
			root := authoredCatalogFixture(t)
			if err := os.Chmod(filepath.Join(root, "recipes/values.yaml"), tc.mode); err != nil {
				t.Fatal(err)
			}
			loaded, err := LoadContext(t.Context(), Dir(root))
			if err != nil {
				t.Fatal(err)
			}
			for _, entry := range loaded.Components["bundle"].Files[0].Entries {
				if entry.Directory && entry.Mode != 0555 {
					t.Fatalf("directory mode %o", entry.Mode)
				}
				if entry.Path == "recipes/values.yaml" && entry.Mode != tc.want {
					t.Fatalf("file mode %o want %o", entry.Mode, tc.want)
				}
			}
		})
	}
}

func TestAuthoredDiscoveryIgnoresUnrelatedNames(t *testing.T) {
	for _, names := range [][]string{nil, {""}, {"docs/examples/a:b", `inputs/a\b`, strings.Repeat("x/", 20) + "data"}} {
		got, err := FilterProducerFilesContext(t.Context(), t.TempDir(), names)
		if err != nil || len(got) != len(names) {
			t.Fatalf("unrelated names rejected: %v %v", got, err)
		}
	}
}

func TestAuthoredSharedTreeConcurrentCapture(t *testing.T) {
	root := authoredCatalogFixture(t)
	bound, err := BindContext(t.Context(), Dir(root))
	if err != nil {
		t.Fatal(err)
	}
	provider := bound.(*boundContextProvider)
	results := make(chan error, 16)
	for range 16 {
		go func() { _, err := provider.readFileTree("recipes"); results <- err }()
	}
	var firstErr error
	for range 16 {
		if err := <-results; err != nil {
			firstErr = err
		}
	}
	if firstErr != nil {
		t.Fatal(firstErr)
	}
	if provider.directoryEntries != 4 {
		t.Fatalf("concurrent capture charged %d entries, want 4", provider.directoryEntries)
	}
}
