// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/material"
)

func TestAuthoredTreeSnapshotReplay(t *testing.T) {
	root := t.TempDir()
	directory := filepath.Join(root, "catalog/recipes/empty")
	if err := os.MkdirAll(directory, 0755); err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(root, "catalog/recipes/config")
	if err := os.WriteFile(name, []byte("original"), 0640); err != nil {
		t.Fatal(err)
	}
	state, err := rootedInputState(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	provider := &snapshotCatalogProvider{state: state, prefix: "catalog"}
	captured, err := provider.ReadFileTreeContext(t.Context(), "recipes")
	if err != nil {
		t.Fatal(err)
	}
	snapshot := state.snapshot("definition", "environment")
	if len(snapshot.Trees) != 1 || len(snapshot.Trees[0].Entries) != 3 {
		t.Fatalf("incomplete snapshot: %+v", snapshot.Trees)
	}
	if err := os.WriteFile(name, []byte("edited"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "catalog/recipes/added"), []byte("new"), 0644); err != nil {
		t.Fatal(err)
	}
	replay := newInputState()
	for _, tree := range snapshot.Trees {
		replay.trees[tree.Path] = material.CloneFileTrees([]material.FileTree{tree})[0]
	}
	replayProvider := &snapshotCatalogProvider{state: replay, prefix: "catalog"}
	restored, err := replayProvider.ReadFileTreeContext(t.Context(), "recipes")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(restored, captured) {
		t.Fatal("replay read current checkout instead of captured bytes, modes and membership")
	}
	fresh, err := catalog.Dir(root).(catalog.FileTreeProvider).ReadFileTreeContext(t.Context(), "catalog/recipes")
	if err != nil {
		t.Fatal(err)
	}
	if reflect.DeepEqual(fresh, snapshot.Trees[0]) {
		t.Fatal("fresh capture ignored edits or membership change")
	}
}

func TestAuthoredFilesCompileSnapshot(t *testing.T) {
	definition, environment, _ := pinnedToolFactoryInputs(t, nil)
	root := t.TempDir()
	registry := map[string]any{
		"apiVersion": "nvkr.dev/catalog/v3", "kind": "SourceBuildRegistry",
		"sources": map[string]any{
			"aicr":     map[string]any{"repo": "https://github.com/NVIDIA/aicr", "constraint": "1.2.x", "tool": map[string]any{"format": "tar-gzip", "url": "https://github.com/NVIDIA/aicr/releases/download/{{.Tag}}/aicr_{{.Version}}_linux_amd64.tar.gz", "platform": "linux/amd64", "executablePath": "aicr"}},
			"consumer": map[string]any{"repo": "https://example.test/consumer", "toolchainImage": "example.test/consumer@sha256:" + strings.Repeat("c", 64)},
		},
		"components": map[string]any{
			"recipe":   map[string]any{"builderType": "pinned-tool", "tool": "aicr", "toolchainImage": "example.test/runner@sha256:" + strings.Repeat("d", 64), "platforms": []string{"linux/amd64"}, "outputType": "file", "artifactPath": "recipe.yaml", "files": []string{"recipes"}, "toolArgs": []string{"recipe", "--data", `{{.File "recipes"}}`, "--output", "{{.Output}}/recipe.yaml"}},
			"consumer": map[string]any{"fromSource": true, "source": "consumer", "platforms": []string{"linux/amd64"}, "outputType": "tarball", "buildCommand": []string{"sh", "render.sh"}, "writeDir": "out", "artifactPath": "out/rendered.tar.gz", "materials": map[string]string{"recipe": "recipe"}},
		},
	}
	lock := map[string]any{"apiVersion": "nvkr.dev/lock/v1", "kind": "PinLock", "pins": map[string]any{
		"aicr":     map[string]any{"tag": "v1.2.0-rc1", "commit": strings.Repeat("a", 40), "treeHash": strings.Repeat("b", 40), "sourceDateEpoch": 1, "tool": pinnedToolFixturePin},
		"consumer": map[string]any{"tag": "v1.0.0", "commit": strings.Repeat("a", 40), "treeHash": strings.Repeat("b", 40), "sourceDateEpoch": 1},
	}}
	writeSnapshotFixtureDocument(t, root, "definition.json", definition)
	writeSnapshotFixtureDocument(t, root, "environment.json", environment)
	writeSnapshotFixtureDocument(t, root, "catalog/registry.yaml", registry)
	writeSnapshotFixtureDocument(t, root, "catalog/pins.lock.yaml", lock)
	writeSnapshotFixtureFile(t, root, "catalog/recipes/config", []byte("original"))
	plan, snapshot, err := CaptureCompileFiles(t.Context(), root, "definition.json", "environment.json", "files-test")
	if err != nil {
		t.Fatal(err)
	}
	fileDependencies, err := authoredFileDependencies(plan)
	if err != nil || len(fileDependencies) != 1 {
		t.Fatalf("file manifest dependency: %v %v", fileDependencies, err)
	}
	dependencies := resolvedDependencies(plan)
	assertFactoryErrorCode(t, requirePinnedToolDependencies(plan, dependencies), e.CodeProvenanceMissing)
	if err := requirePinnedToolDependencies(plan, append(dependencies, fileDependencies...)); err != nil {
		t.Fatal(err)
	}
	baseline, err := plan.Digest()
	if err != nil {
		t.Fatal(err)
	}
	writeSnapshotFixtureFile(t, root, "catalog/recipes/config", []byte("changed"))
	writeSnapshotFixtureFile(t, root, "catalog/recipes/added", []byte("new"))
	replay, err := CompileSnapshot(t.Context(), snapshot, "files-test")
	if err != nil {
		t.Fatal(err)
	}
	got, err := replay.Digest()
	if err != nil || got != baseline {
		t.Fatalf("replay changed Plan: %s %s %v", got, baseline, err)
	}
	changed, _, err := CaptureCompileFiles(t.Context(), root, "definition.json", "environment.json", "files-test")
	if err != nil {
		t.Fatal(err)
	}
	got, err = changed.Digest()
	if err != nil || got == baseline {
		t.Fatal("fresh capture ignored changed file bytes and membership")
	}
}
