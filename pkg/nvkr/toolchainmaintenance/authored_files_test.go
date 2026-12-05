// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package toolchainmaintenance

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestRepinPreservesAuthoredFilesAndDiscoversNestedProducer(t *testing.T) {
	testRepinAuthoredFiles(t, false, false, "")
}

func TestRepinRebindsCapturedNestedRegistry(t *testing.T) {
	for _, tc := range []struct {
		name      string
		fragments bool
		capture   string
	}{
		{"direct", false, ""},
		{"imported", true, ""},
		{"captured fragment", true, "tools/disk-inspector/fragments/sources.yaml"},
		{"captured fragment directory", true, "tools/disk-inspector/fragments"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testRepinAuthoredFiles(t, true, tc.fragments, tc.capture)
		})
	}
}

func testRepinAuthoredFiles(t *testing.T, captureNested, fragments bool, captureFragment string) {
	t.Helper()
	isolateGitEnvironment(t)
	root := t.TempDir()
	base := "inputs/catalogs/bundle"
	oldImage := Registry + "/packer-native@" + digest("old-arm")
	registry := map[string]any{
		"apiVersion": "nvkr.dev/catalog/v3", "kind": "SourceBuildRegistry",
		"sources":    map[string]any{"tool": map[string]any{"repo": "https://example.invalid/tool", "tool": map[string]any{"format": "tar-gzip", "url": "https://example.invalid/tool/{{.Tag}}.tar.gz", "platform": "linux/arm64", "executablePath": "tool"}}},
		"components": map[string]any{"bundle": map[string]any{"builderType": "pinned-tool", "tool": "tool", "toolchainImage": "registry.example/runner@" + digest("runner"), "platforms": []string{"linux/arm64"}, "outputType": "file", "artifactPath": "bundle.yaml", "files": []string{"recipes"}, "toolArgs": []string{"--recipe", `{{.File "recipes"}}`, "--output", "{{.Output}}/bundle.yaml"}}},
	}
	lock := map[string]any{"apiVersion": "nvkr.dev/lock/v1", "kind": "PinLock", "pins": map[string]any{"tool": map[string]any{"tag": "v1.0.0", "commit": strings.Repeat("a", 40), "treeHash": strings.Repeat("b", 40), "sourceDateEpoch": 1, "tool": map[string]any{"format": "tar-gzip", "url": "https://example.invalid/tool/v1.0.0.tar.gz", "platform": "linux/arm64", "executablePath": "tool", "archiveDigest": digest("archive"), "executableDigest": digest("executable")}}}}
	component := registry["components"].(map[string]any)["bundle"].(map[string]any)
	component["files"] = []string{"recipes", "args.yaml"}
	component["toolArgs"] = append(component["toolArgs"].([]string), `{{.File "args.yaml"}}`)
	nested := base + "/tools/disk-inspector"
	if captureFragment != "" {
		component["files"] = append(component["files"].([]string), captureFragment)
		component["toolArgs"] = append(component["toolArgs"].([]string), fmt.Sprintf(`{{.File %q}}`, captureFragment))
	}
	if captureNested {
		component["files"] = append(component["files"].([]string), "tools/disk-inspector/registry.yaml")
		component["toolArgs"] = append(component["toolArgs"].([]string), `{{.File "tools/disk-inspector/registry.yaml"}}`)
		registry["sources"].(map[string]any)["tool"].(map[string]any)["toolchainImagesByArch"] = map[string]string{"arm64": "registry.example/runner@" + digest("runner")}
		registry["components"].(map[string]any)["ordinary"] = map[string]any{"fromSource": true, "source": "tool", "platforms": []string{"linux/arm64"}, "outputType": "host-package", "artifactPath": "tool", "buildCommand": []string{"go", "build", "-o", "tool", "."}}
	}
	for _, directory := range []string{base, nested} {
		producer := registry
		if directory == nested {
			producer = map[string]any{
				"apiVersion": "nvkr.dev/catalog/v3", "kind": "SourceBuildRegistry",
				"sources":    map[string]any{"tool": map[string]any{"repo": "https://example.invalid/tool", "toolchainImagesByArch": map[string]string{"arm64": oldImage}, "tool": registry["sources"].(map[string]any)["tool"].(map[string]any)["tool"]}},
				"components": map[string]any{"tool": map[string]any{"fromSource": true, "source": "tool", "platforms": []string{"linux/arm64"}, "outputType": "host-package", "artifactPath": "tool", "buildCommand": []string{"go", "build", "-o", "tool", "."}}},
			}
			if fragments {
				fragmentPath := filepath.Join(root, nested, "fragments/sources.yaml")
				writeJSON(t, fragmentPath, map[string]any{"apiVersion": "nvkr.dev/catalog-fragment/v1", "kind": "CatalogFragment", "sources": producer["sources"]})
				fragment, err := os.ReadFile(fragmentPath)
				if err != nil {
					t.Fatal(err)
				}
				delete(producer, "sources")
				producer["imports"] = []any{map[string]any{"path": "fragments/sources.yaml", "sha256": fmt.Sprintf("%x", sha256.Sum256(fragment)), "sources": map[string]string{"tool": "tool"}}}
			}
		}
		writeJSON(t, filepath.Join(root, directory, catalog.RegistryFile), producer)
		writeJSON(t, filepath.Join(root, directory, catalog.LockFile), lock)
		// A foreign registry with a matching image string must remain exact authored bytes.
		if directory == base {
			writeJSON(t, filepath.Join(root, directory, "recipes/registry.yaml"), map[string]string{"externalRecipeImage": oldImage})
			if err := os.WriteFile(filepath.Join(root, directory, "args.yaml"), []byte("- --offline\n- "+oldImage+"\n"), 0644); err != nil {
				t.Fatal(err)
			}
		}
	}
	overlayPath := filepath.Join(root, "inputs/catalogs/variants/overlay.yaml")
	if captureNested {
		parent, err := catalog.LoadContext(t.Context(), catalog.Dir(filepath.Join(root, base)))
		if err != nil {
			t.Fatal(err)
		}
		parentDigest, err := parent.SnapshotDigest()
		if err != nil {
			t.Fatal(err)
		}
		ordinary := parent.Components["ordinary"]
		writeJSON(t, overlayPath, catalog.Overlay{APIVersion: catalog.OverlayAPIVersion, Kind: catalog.OverlayKind, Name: "parent", RequiresCatalogDigest: parentDigest,
			Components: map[string]catalog.ComponentReplacement{"ordinary": {Component: &ordinary}}})
	}
	for _, args := range [][]string{{"init", "--quiet"}, {"add", "inputs"}} {
		if _, err := command(t.Context(), root, "git", args...); err != nil {
			t.Fatal(err)
		}
	}
	before := map[string][]byte{}
	for _, relative := range []string{"recipes/registry.yaml", "args.yaml"} {
		name := filepath.Join(root, base, relative)
		raw, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		before[name] = raw
	}
	changed, err := repin(t.Context(), root, recordFixture(), true)
	if err != nil {
		t.Fatal(err)
	}
	image, err := selectedImage(recordFixture(), "arm64", "packer")
	if err != nil {
		t.Fatal(err)
	}
	for _, directory := range []string{nested} {
		if !slices.Contains(changed, directory+"/registry.yaml") {
			t.Fatalf("producer was not refreshed: %s (%v)", directory, changed)
		}
		loaded, err := catalog.LoadContext(t.Context(), catalog.Dir(filepath.Join(root, directory)))
		if err != nil {
			t.Fatal(err)
		}
		if loaded.Components["tool"].ToolchainImages["arm64"] != image.Reference() {
			t.Fatalf("producer retained old toolchain: %s", directory)
		}
	}
	for name, raw := range before {
		after, err := os.ReadFile(name)
		if err != nil || !bytes.Equal(raw, after) {
			t.Fatalf("authored recipe was rewritten: %s: %v", name, err)
		}
	}
	if captureNested {
		parent, err := catalog.LoadContext(t.Context(), catalog.Dir(filepath.Join(root, base)))
		if err != nil {
			t.Fatal(err)
		}
		overlay, err := catalog.LoadOverlayContext(t.Context(), overlayPath)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := catalog.ApplyStack(parent, overlay); err != nil {
			t.Fatalf("parent overlay does not describe staged files: %v", err)
		}
		changed, err := repin(t.Context(), root, recordFixture(), true)
		if err != nil || len(changed) != 0 {
			t.Fatalf("repin not idempotent: %v %v", changed, err)
		}
	}
}

func TestRepinLockFreeAuthoredTemplate(t *testing.T) {
	for _, tc := range []struct {
		name                     string
		change, nested, fragment bool
		fragmentName             string
		escaped, untracked       bool
		code                     e.Code
	}{
		{name: "unchanged"},
		{name: "changed requires lock", change: true, code: e.CodeUnpinnedSource},
		{name: "unchanged fragment", fragment: true},
		{name: "changed fragment requires lock", change: true, fragment: true, code: e.CodeUnpinnedSource},
		{name: "does not hide nested registry", nested: true, code: e.CodeInvalidCatalog},
		{name: "escaped changed fragment requires lock", change: true, fragment: true, escaped: true, code: e.CodeUnpinnedSource},
		{name: "yml fragment", fragment: true, fragmentName: "sources.yml"},
		{name: "extensionless fragment", fragment: true, fragmentName: "sources"},
		{name: "changed yml fragment requires lock", fragment: true, change: true, fragmentName: "sources.yml", code: e.CodeUnpinnedSource},
		{name: "untracked fragment", fragment: true, untracked: true, code: e.CodeInvalidCatalog},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolateGitEnvironment(t)
			root := t.TempDir()
			base := "docs/examples/template"
			image := "registry.example/runner@" + digest("runner")
			if tc.change {
				image = Registry + "/packer-native@" + digest("old-arm")
			}
			registry := map[string]any{
				"apiVersion": "nvkr.dev/catalog/v3", "kind": "SourceBuildRegistry",
				"sources":    map[string]any{"tool": map[string]any{"repo": "https://example.invalid/tool", "tool": map[string]any{"format": "tar-gzip", "url": "https://example.invalid/tool/{{.Tag}}.tar.gz", "platform": "linux/arm64", "executablePath": "tool"}}},
				"components": map[string]any{"bundle": map[string]any{"builderType": "pinned-tool", "tool": "tool", "toolchainImage": image, "platforms": []string{"linux/arm64"}, "outputType": "file", "artifactPath": "bundle.yaml", "files": []string{"recipes"}, "toolArgs": []string{`{{.File "recipes"}}`, "{{.Output}}/bundle.yaml"}}},
			}
			source := registry["sources"].(map[string]any)["tool"].(map[string]any)
			source["toolchainImagesByArch"] = map[string]string{"arm64": image}
			registry["components"].(map[string]any)["bundle"].(map[string]any)["toolchainImage"] = "registry.example/runner@" + digest("runner")
			var fragmentBefore []byte
			fragmentName := tc.fragmentName
			if fragmentName == "" {
				fragmentName = "sources.yaml"
			}
			fragmentPath := filepath.Join(root, base, fragmentName)
			if tc.fragment {
				writeJSON(t, fragmentPath, map[string]any{"apiVersion": "nvkr.dev/catalog-fragment/v1", "kind": "CatalogFragment", "sources": registry["sources"]})
				var err error
				fragmentBefore, err = os.ReadFile(fragmentPath)
				if err != nil {
					t.Fatal(err)
				}
				delete(registry, "sources")
				registry["imports"] = []any{map[string]any{"path": fragmentName, "sha256": fmt.Sprintf("%x", sha256.Sum256(fragmentBefore)), "sources": map[string]string{"tool": "tool"}}}
			}
			registryPath := filepath.Join(root, base, catalog.RegistryFile)
			writeJSON(t, registryPath, registry)
			registryBefore, err := os.ReadFile(registryPath)
			if err != nil {
				t.Fatal(err)
			}
			if tc.escaped {
				digest := fmt.Sprintf("%x", sha256.Sum256(fragmentBefore))
				escapeAt := strings.IndexAny(digest, "abcdef")
				if escapeAt < 0 {
					t.Fatal("fixture digest has no letter to escape")
				}
				escaped := digest[:escapeAt] + fmt.Sprintf(`\u%04x`, digest[escapeAt]) + digest[escapeAt+1:]
				registryBefore = []byte(strings.Replace(string(registryBefore), digest, escaped, 1))
				if bytes.Contains(registryBefore, []byte(digest)) {
					t.Fatal("fixture still contains the literal digest")
				}
				if err := os.WriteFile(registryPath, registryBefore, 0644); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.MkdirAll(filepath.Join(root, base, "recipes"), 0755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(root, base, "recipes/data.txt"), []byte("authored data"), 0644); err != nil {
				t.Fatal(err)
			}
			if tc.nested {
				if err := os.WriteFile(filepath.Join(root, base, "recipes/registry.yaml"), []byte("- foreign\n"), 0644); err != nil {
					t.Fatal(err)
				}
			}
			for _, args := range [][]string{{"init", "--quiet"}, {"add", "docs"}} {
				if _, err := command(t.Context(), root, "git", args...); err != nil {
					t.Fatal(err)
				}
			}
			if tc.untracked {
				if _, err := command(t.Context(), root, "git", "rm", "--cached", "--", filepath.Join(base, fragmentName)); err != nil {
					t.Fatal(err)
				}
			}
			changed, err := repin(t.Context(), root, recordFixture(), true)
			if after, readErr := os.ReadFile(registryPath); readErr != nil || !bytes.Equal(registryBefore, after) {
				t.Fatalf("lock-free registry was changed: %v", readErr)
			}
			if tc.fragment {
				after, readErr := os.ReadFile(fragmentPath)
				if readErr != nil || !bytes.Equal(fragmentBefore, after) {
					t.Fatalf("lock-free fragment was changed: %v", readErr)
				}
			}
			if tc.code == "" {
				if err != nil || len(changed) != 0 {
					t.Fatalf("unchanged template: %v, %v", changed, err)
				}
			} else {
				var coded *e.Error
				if !errors.As(err, &coded) || coded.Code != tc.code {
					t.Fatalf("want %s, got %v", tc.code, err)
				}
			}
		})
	}
}
