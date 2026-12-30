// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package catalogmaintenance

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
)

func TestFamilyAuthoredDirectoryDoesNotAcquireRegistryGuard(t *testing.T) {
	_, promote := familyFixture(t)
	const producer = "catalog/tools/render"
	if err := os.MkdirAll(producer+"/recipes", 0755); err != nil {
		t.Fatal(err)
	}
	tool := map[string]any{"format": "tar-gzip", "url": "https://example.invalid/tool/{{.Tag}}.tar.gz", "platform": "linux/amd64", "executablePath": "tool"}
	writeJSON(t, producer+"/registry.yaml", map[string]any{
		"apiVersion": "nvkr.dev/catalog/v3", "kind": "SourceBuildRegistry",
		"sources":    map[string]any{"renderer": map[string]any{"repo": "https://example.invalid/tool", "tool": tool}},
		"components": map[string]any{"render": map[string]any{"builderType": "pinned-tool", "tool": "renderer", "toolchainImage": "busybox@sha256:" + strings.Repeat("a", 64), "platforms": []string{"linux/amd64"}, "outputType": "file", "artifactPath": "render.yaml", "files": []string{"recipes"}, "toolArgs": []string{"--recipes", `{{.File "recipes"}}`, "--output", "{{.Output}}/render.yaml"}}},
	})
	pinTool := map[string]any{"format": "tar-gzip", "url": "https://example.invalid/tool/v1.0.0.tar.gz", "platform": "linux/amd64", "executablePath": "tool", "archiveDigest": "sha256:" + strings.Repeat("b", 64), "executableDigest": "sha256:" + strings.Repeat("c", 64)}
	writeJSON(t, producer+"/pins.lock.yaml", map[string]any{"apiVersion": "nvkr.dev/lock/v1", "kind": "PinLock", "pins": map[string]any{"renderer": map[string]any{"tag": "v1.0.0", "commit": strings.Repeat("a", 40), "treeHash": strings.Repeat("b", 40), "sourceDateEpoch": 1, "tool": pinTool}}})
	const foreign = producer + "/recipes/registry.yaml"
	writeFixture(t, foreign, []byte("external: recipe data\n"))
	before := readFixture(t, foreign)
	if _, err := catalog.LoadContext(t.Context(), catalog.Dir(producer)); err != nil {
		t.Fatal(err)
	}
	promote("1.1.0")
	result, err := BumpFamily(t.Context(), "maintenance.yaml", "fixture", "test (deadbeef)", false)
	if err != nil || !result.Complete {
		t.Fatalf("family refresh: %+v %v", result, err)
	}
	if !bytes.Equal(before, readFixture(t, foreign)) {
		t.Fatal("family refresh changed authored registry")
	}
	if _, err := os.Stat(producer + "/recipes/.pins.lock.yaml.lock"); !os.IsNotExist(err) {
		t.Fatalf("foreign registry acquired a writer guard: %v", err)
	}
	if _, err := os.Stat(producer + "/.pins.lock.yaml.lock"); err != nil {
		t.Fatalf("nested producer was not guarded: %v", err)
	}
}

func TestFamilyRefreshRetainsLockFreeAuthoredTemplate(t *testing.T) {
	_, promote := familyFixture(t)
	const template = "catalog/templates/render"
	if err := os.MkdirAll(template, 0755); err != nil {
		t.Fatal(err)
	}
	tool := map[string]any{"format": "tar-gzip", "url": "https://example.invalid/tool/{{.Tag}}.tar.gz", "platform": "linux/amd64", "executablePath": "tool"}
	writeJSON(t, template+"/registry.yaml", map[string]any{
		"apiVersion": "nvkr.dev/catalog/v3", "kind": "SourceBuildRegistry",
		"sources":    map[string]any{"renderer": map[string]any{"repo": "https://example.invalid/tool", "tool": tool}},
		"components": map[string]any{"render": map[string]any{"builderType": "pinned-tool", "tool": "renderer", "toolchainImage": "busybox@sha256:" + strings.Repeat("a", 64), "platforms": []string{"linux/amd64"}, "outputType": "file", "artifactPath": "render.yaml", "files": []string{"recipes"}, "toolArgs": []string{"--recipes", `{{.File "recipes"}}`, "--output", "{{.Output}}/render.yaml"}}},
	})
	before := readFixture(t, template+"/registry.yaml")
	const nested = template + "/recipes/maintained"
	if err := os.MkdirAll(nested, 0755); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{catalog.RegistryFile, catalog.LockFile} {
		writeFixture(t, nested+"/"+file, readFixture(t, "catalog/"+file))
	}
	if _, err := catalog.LoadContext(t.Context(), catalog.Dir(nested)); err != nil {
		t.Fatalf("nested maintenance input: %v", err)
	}
	promote("1.1.0")
	result, err := BumpFamily(t.Context(), "maintenance.yaml", "fixture", "test (deadbeef)", false)
	if err != nil || !result.Complete {
		t.Fatalf("family refresh: %+v %v", result, err)
	}
	if !bytes.Equal(before, readFixture(t, template+"/registry.yaml")) {
		t.Fatal("family refresh changed a lock-free template")
	}
	if _, err := os.Stat(template + "/.pins.lock.yaml.lock"); err != nil {
		t.Fatalf("template was not guarded: %v", err)
	}
	if _, err := os.Stat(template + "/pins.lock.yaml"); !os.IsNotExist(err) {
		t.Fatalf("template acquired a pin lock: %v", err)
	}
	if _, err := os.Stat(nested + "/.pins.lock.yaml.lock"); err != nil {
		t.Fatalf("nested maintenance input was not guarded: %v", err)
	}
}
