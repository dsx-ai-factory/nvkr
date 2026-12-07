// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package buildgraph

import (
	"slices"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/derivedoutput"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestInventoryBindingAdmission(t *testing.T) {
	for _, platform := range []string{"linux/amd64", "linux/arm64"} {
		for _, tc := range []struct {
			name string
			edit func(map[string]*derivedoutput.ProducerBinding)
			want e.Code
		}{
			{"exact", nil, ""},
			{"missing", func(b map[string]*derivedoutput.ProducerBinding) { delete(b, "inventory") }, e.CodeEngineCapability},
			{"unselected", func(b map[string]*derivedoutput.ProducerBinding) { b["other"] = b["inventory"] }, e.CodeInvalidCatalog},
			{"substituted output", func(b map[string]*derivedoutput.ProducerBinding) { b["inventory"].Inputs[0].Output = "other" }, e.CodeInvalidCatalog},
			{"substituted material name", func(b map[string]*derivedoutput.ProducerBinding) { b["inventory"].Inputs[0].Name = "other" }, e.CodeInvalidCatalog},
		} {
			t.Run(platform+"/"+tc.name, func(t *testing.T) {
				cat := &catalog.Catalog{Components: map[string]catalog.Component{"inventory": {BuilderType: catalog.BuilderReleaseInventory, Schema: derivedoutput.InventoryV1, OutputType: "file", ArtifactPath: "inventory.yaml", Platforms: []string{platform}, Materials: map[string]string{"controller": "chart"}}}}
				resolved, err := Resolve(cat, Selection{Components: []string{"inventory"}, Platform: platform, OutputFormat: definition.OutputBundle})
				if err != nil {
					t.Fatal(err)
				}
				bindings := map[string]*derivedoutput.ProducerBinding{"inventory": {Schema: derivedoutput.InventoryV1, RepositoryPrefix: "registry.example.com/nvke", Inputs: []derivedoutput.ProducerInput{{Name: "controller", Output: "chart", Kind: "helm-oci", BuildDigest: "sha256:" + strings.Repeat("a", 64)}}}}
				if tc.edit != nil {
					tc.edit(bindings)
				}
				graph, err := CompileWithInventories(resolved, nil, bindings)
				if code(err) != tc.want {
					t.Fatalf("got %v, want %s", err, tc.want)
				}
				if err != nil {
					if graph != nil {
						t.Fatal("failed admission returned graph")
					}
					return
				}
				if len(graph.Nodes) != 2 || graph.Nodes[0].Inventory == nil {
					t.Fatalf("missing inventory producer: %+v", graph.Nodes)
				}
			})
		}
	}
}

func TestInventoryMaterialClosure(t *testing.T) {
	for _, tc := range []struct {
		name     string
		selected []string
		want     e.Code
	}{
		{"inventory alone", []string{"inventory"}, ""},
		{"inventory consumed by layout", []string{"inventory", "bundle"}, ""},
		{"ordinary file alone", []string{"recipe"}, e.CodeInvalidCatalog},
		{"sibling output does not bind local file", []string{"inventory", "chart"}, e.CodeInvalidCatalog},
		{"missing inventory", []string{"bundle"}, e.CodeInvalidCatalog},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cat := pinnedToolCatalog()
			cat.Components["chart"] = cat.Components["recipe"]
			cat.Components["inventory"] = catalog.Component{BuilderType: catalog.BuilderReleaseInventory, Schema: derivedoutput.InventoryV1, OutputType: "file", ArtifactPath: "inventory.yaml", Platforms: []string{"linux/arm64"}, Materials: map[string]string{"controller": "chart"}}
			bundle := cat.Components["recipe"]
			bundle.OutputType, bundle.ArtifactPath = catalog.PinnedToolOutputOCILayout, ""
			bundle.Materials = map[string]string{"inventory.yaml": "inventory"}
			bundle.ToolArgs = []string{"bundle", `{{.Material "inventory.yaml"}}`, "oci-layout:{{.Output}}"}
			cat.Components["bundle"] = bundle
			resolved, err := Resolve(cat, Selection{Components: tc.selected, Platform: "linux/arm64", OutputFormat: definition.OutputBundle})
			if code(err) != tc.want {
				t.Fatalf("Resolve: %v, want %s", err, tc.want)
			}
			if tc.name == "sibling output does not bind local file" && (err == nil || !strings.Contains(err.Error(), `file producer "chart" is not bound as a material`)) {
				t.Fatalf("sibling name bypassed local file admission: %v", err)
			}
			if err != nil {
				return
			}
			graph, err := CompileWithInventories(resolved, nil, map[string]*derivedoutput.ProducerBinding{"inventory": {Schema: derivedoutput.InventoryV1, RepositoryPrefix: "registry.example.com/nvke", Inputs: []derivedoutput.ProducerInput{{Name: "controller", Output: "chart", Kind: "helm-oci", BuildDigest: "sha256:" + strings.Repeat("a", 64)}}}})
			if err != nil {
				t.Fatal(err)
			}
			if slices.Contains(tc.selected, "bundle") {
				found := false
				for _, node := range graph.Nodes {
					if node.ID != "build-bundle" {
						continue
					}
					found = true
					if !slices.Contains(node.Needs, "build-inventory") || len(node.Materials) != 1 || node.Materials[0].Binding != "inventory.yaml" || node.Materials[0].Producer != "build-inventory" {
						t.Fatalf("layout lacks exact inventory dependency: %+v", node)
					}
				}
				if !found {
					t.Fatal("missing layout build")
				}
			}
		})
	}
}
