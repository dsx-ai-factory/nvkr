// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package buildgraph

import (
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/execution"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
)

func TestCompileRootlessBuildKitRecordsNetworkAndBuilder(t *testing.T) {
	catalog := nixCatalog(ir.BuilderBuildKit)
	component := catalog.Components["tool"]
	component.OutputType = "oci-image"
	component.BuildCommand = []string{"buildctl-daemonless.sh", "build", "--frontend", "dockerfile.v0"}
	catalog.Components["tool"] = component
	resolved, err := Resolve(catalog, Selection{Components: []string{"tool"}, Platform: "linux/amd64"})
	if err != nil {
		t.Fatal(err)
	}
	graph := mustCompile(t, resolved)
	for _, node := range graph.Nodes {
		if node.Kind != ir.KindBuild {
			continue
		}
		if node.BuilderType != ir.BuilderBuildKit || node.Network != ir.NetworkDefault || node.OutputType != "oci-image" {
			t.Fatalf("incorrect wrapped build: %#v", node)
		}
		changed := node
		changed.Network = ir.NetworkNone
		if err := changed.Validate(); err == nil {
			t.Fatal("wrapped builder accepted a false hermetic declaration")
		}
		return
	}
	t.Fatal("no image build node")
}

func TestCompileNestedBuildPolicy(t *testing.T) {
	for _, arch := range []string{"amd64", "arm64"} {
		for _, scenario := range []string{"allowed", "not allowed", "podman", "unknown", "repeated", "standalone"} {
			t.Run(arch+"/"+scenario, func(t *testing.T) {
				catalog := nixCatalog(ir.BuilderBuildKit)
				component := catalog.Components["tool"]
				component.Platforms = []string{"linux/" + arch}
				component.BuildKitProfile = execution.RootlessNestedBuildProfile
				component.BuildCommand = []string{"buildctl-daemonless.sh", "build", "--allow", "security.insecure"}
				delete(catalog.Components, "tool")
				name := "qcow-imager-" + arch
				catalog.Components[name] = component
				resolved, err := Resolve(catalog, Selection{Components: []string{name}, Platform: "linux/" + arch})
				if err != nil {
					t.Fatal(err)
				}
				policy := BuildKitPolicy{Profiles: []string{execution.RootlessNestedBuildProfile}, Runtime: "docker"}
				switch scenario {
				case "not allowed":
					policy.Profiles = nil
				case "podman":
					policy.Runtime = "podman"
				case "unknown":
					policy.Profiles = []string{"unknown"}
				case "repeated":
					policy.Profiles = append(policy.Profiles, execution.RootlessNestedBuildProfile)
				}
				if scenario == "standalone" {
					for _, entry := range []struct {
						name    string
						compile func(*Resolved) (*ir.Graph, error)
					}{
						{"Compile", Compile},
						{"CompileForHostPlatforms", func(r *Resolved) (*ir.Graph, error) {
							return CompileForHostPlatforms(r, nil)
						}},
						{"CompileWithRuntimeTools", func(r *Resolved) (*ir.Graph, error) {
							return CompileWithRuntimeTools(r, nil, nil)
						}},
						{"CompileForRuntimeProducers", func(r *Resolved) (*ir.Graph, error) {
							return CompileForRuntimeProducers(r, nil, nil)
						}},
						{"CompileWithInventories", func(r *Resolved) (*ir.Graph, error) {
							return CompileWithInventories(r, nil, nil)
						}},
					} {
						t.Run(entry.name, func(t *testing.T) {
							graph, err := entry.compile(resolved)
							if code(err) != e.CodeEngineCapability || graph != nil {
								t.Fatalf("standalone profile refusal: graph returned=%t err=%v", graph != nil, err)
							}
						})
					}
					return
				}
				graph, err := CompileWithBindings(resolved, nil, nil, nil, policy)
				if scenario != "allowed" {
					if code(err) != e.CodeEngineCapability || graph != nil {
						t.Fatalf("profile refusal: graph returned=%t err=%v", graph != nil, err)
					}
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				found := false
				for _, node := range graph.Nodes {
					if node.Kind == ir.KindBuild {
						found = true
						if node.BuildKitProfileGrant != execution.RootlessNestedBuildProfile {
							t.Fatal("missing matched grant")
						}
					}
				}
				if !found {
					t.Fatal("missing build node")
				}
			})
		}
	}
}
