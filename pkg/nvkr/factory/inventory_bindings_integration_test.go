// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	authored "github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

// Integration coverage for the catalog binding validator and inventory compiler.
func TestInventoryProducerCapturedBindings(t *testing.T) {
	for _, platform := range []string{"linux/amd64", "linux/arm64"} {
		t.Run(platform, func(t *testing.T) {
			for _, tc := range []struct {
				name, bindings string
				invalid        bool
			}{
				{"chart", "charts: {chart: {}}", false},
				{"explicit ignore", "ignoredArtifacts: {chart: {}}", false},
				{"missing binding", "charts: {}", true},
				{"wrong kind", "images: {chart: {}}", true},
				{"extra binding", "charts: {chart: {}, extra: {}}", true},
			} {
				t.Run(tc.name, func(t *testing.T) {
					definition, environment, stack := inventoryProducerInputs(t, platform)
					component := stack.Catalog.Components["inventory"]
					component.Bindings = "recipes/artifacts/bindings.yaml"
					component.BindingsContent = "apiVersion: aicr.run/v1beta1\nkind: ArtifactBindings\n" + tc.bindings + "\n"
					stack.Catalog.Components["inventory"] = component
					stack, err := catalog.ApplyStack(stack.Catalog)
					if err != nil {
						t.Fatal(err)
					}
					plan, err := Compile(t.Context(), definition, environment, stack, "test")
					if tc.invalid {
						assertFactoryErrorCode(t, err, e.CodeInvalidCatalog)
						if plan != nil {
							t.Fatal("invalid binding returned a partial Plan")
						}
						return
					}
					if err != nil {
						t.Fatal(err)
					}
					if err := plan.Validate(); err != nil {
						t.Fatal(err)
					}
				})
			}
		})
	}
}

func TestInventoryBindingsSavedPlanTampering(t *testing.T) {
	for _, platform := range []string{"linux/amd64", "linux/arm64"} {
		t.Run(platform, func(t *testing.T) {
			definition, environment, stack := inventoryProducerInputs(t, platform)
			c := stack.Catalog.Components["inventory"]
			c.Bindings = "bindings.yaml"
			const header = "apiVersion: aicr.run/v1beta1\nkind: ArtifactBindings\n"
			c.BindingsContent = header + "charts: {chart: {}}\n"
			stack.Catalog.Components["inventory"] = c
			stack, err := catalog.ApplyStack(stack.Catalog)
			if err != nil {
				t.Fatal(err)
			}
			plan, err := Compile(t.Context(), definition, environment, stack, "test")
			if err != nil {
				t.Fatal(err)
			}
			raw, err := json.Marshal(plan)
			if err != nil {
				t.Fatal(err)
			}
			for _, rebind := range []bool{false, true} {
				for _, tc := range []struct {
					name, content string
					remove        bool
					code          e.Code
				}{
					{"unchanged", c.BindingsContent, false, ""},
					{"missing", header + "charts: {}", false, e.CodeInvalidCatalog},
					{"wrong kind", header + "images: {chart: {}}", false, e.CodeInvalidCatalog},
					{"extra", header + "charts: {chart: {}, extra: {}}", false, e.CodeInvalidCatalog},
					{"changed bytes", c.BindingsContent + "# changed\n", false, e.CodeUnverifiedRef},
					{"removed", "", true, e.CodeUnverifiedRef},
				} {
					t.Run(fmt.Sprintf("%s/rebind=%t", tc.name, rebind), func(t *testing.T) {
						var saved Plan
						if err := json.Unmarshal(raw, &saved); err != nil {
							t.Fatal(err)
						}
						mutate := func(cat *catalog.Catalog) string {
							c := cat.Components["inventory"]
							c.BindingsContent = tc.content
							if tc.remove {
								c.Bindings = ""
							}
							cat.Components["inventory"] = c
							digest, err := cat.SnapshotDigest()
							if err != nil {
								t.Fatal(err)
							}
							return digest
						}
						digest := mutate(saved.CatalogSnapshot)
						if rebind {
							saved.CatalogDigest = digest
						}
						for i := range saved.Builds {
							digest := mutate(saved.Builds[i].CatalogSnapshot)
							if rebind {
								saved.Builds[i].CatalogDigest = digest
							}
						}
						want := tc.code
						if !rebind && want != "" {
							want = e.CodeUnverifiedRef
						}
						err := saved.Validate()
						if want == "" {
							if err != nil {
								t.Fatal(err)
							}
						} else {
							assertFactoryErrorCode(t, err, want)
						}
					})
				}
			}
		})
	}
}

func TestInventoryBindingsImageIndexCompile(t *testing.T) {
	for _, platform := range []string{"linux/amd64", "linux/arm64"} {
		for _, kind := range []string{"images", "charts"} {
			t.Run(platform+"/"+kind, func(t *testing.T) {
				definition, environment, stack := inventoryProducerInputs(t, platform)
				image := stack.Catalog.Components["containerd"]
				image.OutputType, image.ArtifactPath = "oci-image", "bin/image.tar"
				image.Platforms = []string{"linux/amd64", "linux/arm64"}
				stack.Catalog.Components["containerd"] = image
				definition.Outputs[0].Format = authored.OutputOCI
				definition.Outputs[0].Platform = ""
				definition.Outputs[0].Platforms = []string{"linux/amd64", "linux/arm64"}
				c := stack.Catalog.Components["inventory"]
				c.Bindings = "bindings.yaml"
				c.BindingsContent = "apiVersion: aicr.run/v1beta1\nkind: ArtifactBindings\n" + kind + ": {chart: {}}"
				stack.Catalog.Components["inventory"] = c
				stack, err := catalog.ApplyStack(stack.Catalog)
				if err != nil {
					t.Fatal(err)
				}
				plan, err := Compile(t.Context(), definition, environment, stack, "test")
				if kind == "charts" {
					assertFactoryErrorCode(t, err, e.CodeInvalidCatalog)
					if plan != nil {
						t.Fatal("partial Plan")
					}
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				indexDigest := ""
				for _, output := range plan.LifecycleOutputs {
					if output.Name != "chart" {
						continue
					}
					if output.Kind != authored.OutputOCI || output.ImageIndex == nil || len(output.ImageIndex.Children) != 2 {
						t.Fatalf("not a two-platform image index: %+v", output)
					}
					if output.ImageIndex.Children[0].Platform != "linux/amd64" || output.ImageIndex.Children[1].Platform != "linux/arm64" {
						t.Fatal("index lost native membership")
					}
					indexDigest = output.BuildDigest
				}
				if indexDigest == "" {
					t.Fatal("image index output missing")
				}
				found := false
				for _, build := range plan.Builds {
					for _, node := range build.Graph.Nodes {
						if node.Inventory == nil {
							continue
						}
						found = true
						if len(node.Inventory.Inputs) != 1 || node.Inventory.Inputs[0].Kind != authored.OutputOCI || node.Inventory.Inputs[0].BuildDigest != indexDigest {
							t.Fatal("inventory must bind aggregate index identity")
						}
					}
				}
				if !found {
					t.Fatal("inventory producer missing")
				}
				if err := plan.Validate(); err != nil {
					t.Fatal(err)
				}
			})
		}
	}
}

func TestCompilePreservesDefinitionBuildOrder(t *testing.T) {
	definition, environment, stack := inventoryProducerInputs(t, "linux/amd64")
	inventory := definition.Outputs[1]
	inventory.Name = "a-inventory"
	producer := stack.Catalog.Components["inventory"]
	producer.Materials = map[string]string{"chart": "controller-chart", "image": "controller"}
	stack.Catalog.Components["inventory"] = producer
	chart := definition.Outputs[0]
	chart.Name = "controller-chart"
	image := stack.Catalog.Components["containerd"]
	image.OutputType, image.ArtifactPath = "oci-image", "bin/image.tar"
	image.Platforms = []string{"linux/amd64", "linux/arm64"}
	stack.Catalog.Components["controller"] = image
	definition.Outputs = []authored.DefinitionOutput{
		inventory,
		{Name: "controller", Format: authored.OutputOCI, Platforms: []string{"linux/amd64", "linux/arm64"}, Components: []string{"controller"}},
		chart,
	}
	stack, err := catalog.ApplyStack(stack.Catalog)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := Compile(t.Context(), definition, environment, stack, "test")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"a-inventory", "controller/linux/amd64", "controller/linux/arm64", "controller-chart"}
	if len(plan.Builds) != len(want) {
		t.Fatalf("builds: %d", len(plan.Builds))
	}
	for i, name := range want {
		if plan.Builds[i].Name != name {
			t.Fatalf("build %d = %q, want %q", i, plan.Builds[i].Name, name)
		}
	}
	before, err := plan.Digest()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	var replay Plan
	if err := json.Unmarshal(raw, &replay); err != nil {
		t.Fatal(err)
	}
	if err := replay.Validate(); err != nil {
		t.Fatal(err)
	}
	after, err := replay.Digest()
	if err != nil || after != before {
		t.Fatalf("replay changed Plan identity: %s, %v", after, err)
	}
}
