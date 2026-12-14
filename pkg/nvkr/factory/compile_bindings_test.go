// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"sigs.k8s.io/yaml"
)

func TestCompileSnapshotCapturesInventoryBindings(t *testing.T) {
	root, definition, _ := snapshotFixture(t)
	definition.Catalog.Overlays = nil
	writeSnapshotFixtureDocument(t, root, snapshotDefinition, definition)
	raw, err := os.ReadFile(filepath.Join(root, "catalog/registry.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var registry map[string]any
	if err := yaml.UnmarshalStrict(raw, &registry); err != nil {
		t.Fatal(err)
	}
	registry["components"].(map[string]any)["inventory"] = map[string]any{
		"builderType": "release-inventory", "schema": "aicr-inventory-v1", "platforms": []string{"linux/amd64", "linux/arm64"},
		"outputType": "file", "artifactPath": "inventory.yaml", "bindings": "recipes/artifacts/bindings.yaml", "materials": map[string]string{"chart": "chart-output"},
	}
	writeSnapshotFixtureDocument(t, root, "catalog/registry.yaml", registry)
	const bindingPath = "catalog/recipes/artifacts/bindings.yaml"
	const bindings = "apiVersion: aicr.run/v1beta1\nkind: ArtifactBindings\ncharts: {chart: {component: helm}}\n"
	writeSnapshotFixtureFile(t, root, bindingPath, []byte(bindings))
	plan, snapshot, err := CaptureCompileFiles(t.Context(), root, snapshotDefinition, snapshotEnvironment, "bindings-test")
	if err != nil {
		t.Fatal(err)
	}
	want, err := plan.Digest()
	if err != nil {
		t.Fatal(err)
	}
	index := slices.IndexFunc(snapshot.Files, func(file InputFile) bool { return file.Path == bindingPath })
	if index < 0 || string(snapshot.Files[index].Data) != bindings {
		t.Fatal("bindings bytes absent from compile snapshot")
	}
	// Replay must use captured bytes even when the live input no longer parses.
	writeSnapshotFixtureFile(t, root, bindingPath, []byte("not a bindings document"))
	for _, tc := range []struct {
		name              string
		mutate            func(*InputSnapshot)
		refuse, different bool
	}{
		{name: "exact replay", mutate: func(*InputSnapshot) {}},
		{name: "missing file", refuse: true, mutate: func(s *InputSnapshot) {
			s.Files = slices.DeleteFunc(s.Files, func(f InputFile) bool { return f.Path == bindingPath })
		}},
		{name: "unknown schema", refuse: true, mutate: func(s *InputSnapshot) { s.Files[index].Data = []byte("apiVersion: unknown/v1\nkind: ArtifactBindings") }},
		{name: "duplicate name", refuse: true, mutate: func(s *InputSnapshot) { s.Files[index].Data = []byte(bindings + "images: {chart: {}}\n") }},
		{name: "changed exact bytes", different: true, mutate: func(s *InputSnapshot) { s.Files[index].Data = []byte(bindings + "# changed bytes\n") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			replay := snapshot
			replay.Files = slices.Clone(snapshot.Files)
			tc.mutate(&replay)
			got, err := CompileSnapshot(t.Context(), replay, "bindings-test")
			if tc.refuse {
				assertFactoryErrorCode(t, err, e.CodeInvalidCatalog)
				if got != nil {
					t.Fatal("refused snapshot returned a Plan")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			digest, err := got.Digest()
			if err != nil {
				t.Fatal(err)
			}
			if (digest != want) != tc.different {
				t.Fatalf("unexpected replay identity: got %s, original %s", digest, want)
			}
		})
	}
}
