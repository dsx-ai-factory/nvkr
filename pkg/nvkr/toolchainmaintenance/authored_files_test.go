// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package toolchainmaintenance

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
)

func TestRepinPreservesAuthoredFilesAndDiscoversNestedProducer(t *testing.T) {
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
	nested := base + "/tools/disk-inspector"
	for _, directory := range []string{base, nested} {
		producer := registry
		if directory == nested {
			producer = map[string]any{
				"apiVersion": "nvkr.dev/catalog/v3", "kind": "SourceBuildRegistry",
				"sources":    map[string]any{"tool": map[string]any{"repo": "https://example.invalid/tool", "toolchainImagesByArch": map[string]string{"arm64": oldImage}, "tool": registry["sources"].(map[string]any)["tool"].(map[string]any)["tool"]}},
				"components": map[string]any{"tool": map[string]any{"fromSource": true, "source": "tool", "platforms": []string{"linux/arm64"}, "outputType": "host-package", "artifactPath": "tool", "buildCommand": []string{"go", "build", "-o", "tool", "."}}},
			}
		}
		writeJSON(t, filepath.Join(root, directory, catalog.RegistryFile), producer)
		writeJSON(t, filepath.Join(root, directory, catalog.LockFile), lock)
		// A foreign registry with a matching image string must remain exact authored bytes.
		if directory == base {
			writeJSON(t, filepath.Join(root, directory, "recipes/registry.yaml"), map[string]string{"externalRecipeImage": oldImage})
		}
	}
	for _, args := range [][]string{{"init", "--quiet"}, {"add", "inputs"}} {
		if _, err := command(t.Context(), root, "git", args...); err != nil {
			t.Fatal(err)
		}
	}
	before := map[string][]byte{}
	for _, directory := range []string{base} {
		name := filepath.Join(root, directory, "recipes/registry.yaml")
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
}
