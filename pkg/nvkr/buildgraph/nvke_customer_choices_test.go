// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package buildgraph

import (
	"slices"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/execution"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
)

// Supplier URLs and digests below are deliberate contract fixtures. No download
// or operational compatibility with NVKE's composition script is claimed.
func TestMaintainedNVKECustomerMaterialReplacement(t *testing.T) {
	const root = "../../../inputs/definitions/nvke"
	base, err := catalog.LoadContext(t.Context(), catalog.Dir(root+"/../../catalogs/node-images"))
	if err != nil {
		t.Fatal(err)
	}
	stack, err := catalog.ApplyStack(base)
	if err != nil {
		t.Fatal(err)
	}
	authored, err := definition.LoadDefinition(t.Context(), root+"/definition.yaml")
	if err != nil {
		t.Fatal(err)
	}
	for _, output := range authored.Outputs {
		if output.Format != definition.OutputDiskImage {
			continue
		}
		var siblingSelection Selection
		for _, sibling := range authored.Outputs {
			if sibling.Format == definition.OutputDiskImage && sibling.Platform != output.Platform {
				siblingSelection = Selection{Components: sibling.Components, Platform: sibling.Platform, OutputFormat: sibling.Format}
				break
			}
		}
		if siblingSelection.Platform == "" {
			t.Fatal("fixture requires the other architecture")
		}
		siblingBefore := compileCustomerDisk(t, stack.Catalog, siblingSelection, nil)
		siblingBeforeDigest, err := siblingBefore.Digest()
		if err != nil {
			t.Fatal(err)
		}
		for _, supplier := range []string{"source", "prebuilt"} {
			t.Run(output.Platform+"/"+supplier, func(t *testing.T) {
				calico := cloneComponent(stack.Catalog.Components["nvke-cni-calico"])
				replacement := catalog.ComponentReplacement{Component: &calico}
				wantKind := ir.KindBuild
				if supplier == "source" {
					calico.BuildCommand[2] = strings.Replace(calico.BuildCommand[2], "DEB_REVISION=1", "DEB_REVISION=2", 1)
				} else {
					wantKind = ir.KindPull
					replacement = catalog.ComponentReplacement{
						Version: "customer-1", SourceDateEpoch: calico.SourceDate,
						OutputType: calico.OutputType,
						Prebuilt: &catalog.Prebuilt{
							URL: "https://supplier.example/calico-{{.Arch}}.tar",
							Digests: map[string]string{
								"amd64": "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
								"arm64": "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
							},
							Evidence: &catalog.ExternalEvidence{None: true},
						},
					}
				}
				changed, err := catalog.ApplyStack(stack.Catalog, catalog.Overlay{
					APIVersion: catalog.OverlayAPIVersion, Kind: catalog.OverlayKind,
					Name: "customer-calico", RequiresCatalogDigest: stack.Digest,
					Components: map[string]catalog.ComponentReplacement{"nvke-cni-calico": replacement},
				})
				if err != nil {
					t.Fatal(err)
				}
				selection := Selection{Components: output.Components, Platform: output.Platform, OutputFormat: output.Format}
				before := compileCustomerDisk(t, stack.Catalog, selection, nil)
				runtimeTools := map[string]ir.ProducedToolchain{}
				for _, node := range before.Nodes {
					if node.Kind == ir.KindBuild && node.Component != "" && node.ToolchainProducer != nil {
						runtimeTools[node.Component] = *node.ToolchainProducer
					}
				}
				if supplier == "prebuilt" {
					resolved, err := Resolve(changed.Catalog, selection)
					if err != nil {
						t.Fatal(err)
					}
					root, err := DiskRootName(resolved.Components)
					if err != nil {
						t.Fatal(err)
					}
					_, err = CompileWithRuntimeTools(resolved, map[string]execution.HostPlatform{root: execution.HostPlatform(selection.Platform)}, runtimeTools)
					if code(err) != e.CodeEngineCapability {
						t.Fatalf("acquired supplier retained stale runtime selection: %v", err)
					}
					delete(runtimeTools, "nvke-cni-calico")
				}
				after := compileCustomerDisk(t, changed.Catalog, selection, runtimeTools)
				sibling := compileCustomerDisk(t, stack.Catalog, siblingSelection, nil)
				beforeDigest, err := before.Digest()
				if err != nil {
					t.Fatal(err)
				}
				siblingDigest, err := sibling.Digest()
				if err != nil || siblingDigest != siblingBeforeDigest {
					t.Fatal("supplier replacement changed the unchanged sibling's runtime selection", err)
				}
				afterDigest, err := after.Digest()
				if err != nil || afterDigest == beforeDigest {
					t.Fatalf("supplier replacement must change Build identity: %s/%s, %v", beforeDigest, afterDigest, err)
				}
				producer := ""
				for _, node := range after.Nodes {
					if node.Component == "nvke-cni-calico" && node.Kind == wantKind {
						if supplier == "prebuilt" && node.ToolchainProducer != nil {
							t.Fatal("acquisition retains a build runtime")
						}
						if producer != "" {
							t.Fatal("replacement selected more than one Calico producer")
						}
						producer = node.ID
					}
				}
				bindings := 0
				for _, node := range after.Nodes {
					if node.Component != "nvke-image-inputs" || node.Kind != ir.KindBuild {
						continue
					}
					for _, material := range node.Materials {
						if material.Component == "nvke-cni-calico" {
							bindings++
							if material.Producer != producer || !slices.Contains(node.Needs, producer) {
								t.Fatal("customer material lost its exact selected producer dependency")
							}
						}
					}
				}
				if producer == "" || bindings != 1 || changed.Catalog.Components["nvke-agent"].Commit != stack.Catalog.Components["nvke-agent"].Commit {
					t.Fatal("supplier replacement changed unrelated source or failed to select the supplier")
				}

				for _, invalid := range []struct {
					name string
					edit func(*Selection)
					code e.Code
				}{
					{"missing material", func(s *Selection) {
						s.Components = slices.DeleteFunc(s.Components, func(n string) bool { return n == "nvke-cni-calico" })
					}, e.CodeInvalidCatalog},
					{"unknown supplier", func(s *Selection) { s.Components = append(s.Components, "customer-calico") }, e.CodeInvalidCatalog},
					{"wrong architecture", func(s *Selection) {
						if s.Platform == "linux/amd64" {
							s.Platform = "linux/arm64"
						} else {
							s.Platform = "linux/amd64"
						}
					}, e.CodeEngineCapability},
				} {
					t.Run(invalid.name, func(t *testing.T) {
						candidate := selection
						candidate.Components = slices.Clone(selection.Components)
						invalid.edit(&candidate)
						resolved, err := Resolve(changed.Catalog, candidate)
						if resolved != nil || code(err) != invalid.code {
							t.Fatalf("invalid customer selection returned %+v/%v, want %s", resolved, err, invalid.code)
						}
					})
				}
			})
		}
	}
}

func compileCustomerDisk(t *testing.T, cat *catalog.Catalog, selection Selection, runtimeTools map[string]ir.ProducedToolchain) *ir.Graph {
	t.Helper()
	resolved, err := Resolve(cat, selection)
	if err != nil {
		t.Fatal(err)
	}
	root, err := DiskRootName(resolved.Components)
	if err != nil {
		t.Fatal(err)
	}
	if runtimeTools == nil {
		runtimeTools = fixtureRuntimeTools(resolved)
	}
	graph, err := CompileWithRuntimeTools(resolved, map[string]execution.HostPlatform{root: execution.HostPlatform(selection.Platform)}, runtimeTools)
	if err != nil {
		t.Fatal(err)
	}
	if err := graph.Validate(); err != nil {
		t.Fatal(err)
	}
	return graph
}

// These compiler descriptions exercise runtime dependency identity; they do not
// authorize execution or replace the factory's selected runtime producer.
func fixtureRuntimeTools(resolved *Resolved) map[string]ir.ProducedToolchain {
	tools := map[string]ir.ProducedToolchain{}
	for _, component := range resolved.Components {
		if component.ToolchainFromRun {
			tools[component.Name] = ir.ProducedToolchain{BuildDigest: "sha256:" + strings.Repeat("a", 64), Component: "runtime"}
		}
	}
	return tools
}
