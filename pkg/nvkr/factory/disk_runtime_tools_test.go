// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
)

func TestRuntimeImageDockerAdmission(t *testing.T) {
	for _, tc := range []struct {
		name, format, runtime string
		code                  e.Code
	}{
		{"OCI Docker", definition.OutputOCI, "docker", ""},
		{"OCI Podman", definition.OutputOCI, "podman", e.CodeEngineCapability},
		{"executable admission belongs to its owner", definition.OutputExecutable, "podman", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan := &Plan{InternalTools: []InternalToolPlan{{Name: "runtime", Format: tc.format}}, Definition: definition.Definition{Outputs: []definition.DefinitionOutput{{RuntimeTools: map[string]string{"disk": "runtime"}}}}}
			plan.Environment.Runtime.Runtime = tc.runtime
			err := admitRuntimeImageRuntime(plan)
			if tc.code != "" {
				assertFactoryErrorCode(t, err, tc.code)
			} else if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestCompositeRuntimeBuildUsesExplicitToolAttribution(t *testing.T) {
	for _, platform := range []string{"linux/amd64", "linux/arm64"} {
		t.Run(platform, func(t *testing.T) {
			_, plan := internalRuntimePlanFixture(t, platform)
			plan.Graph.Nodes = nil // The persisted tree admits inputs before restoring its graph.
			record := &CompositionRecord{Outputs: []definition.OutputAttribution{{Output: plan.Definition.Outputs[0].Name, Member: "disks"}}, InternalTools: []definition.InternalToolAttribution{{Tool: plan.InternalTools[0].Name, Member: "disks"}}}
			if err := checkCrossMemberProducers(*plan, record); err != nil {
				t.Fatal(err)
			}
			record.InternalTools = nil
			assertFactoryErrorCode(t, checkCrossMemberProducers(*plan, record), e.CodeUnverifiedRef)
		})
	}
}

func TestRuntimeBuildOnlyFinalizerUsesDiskOwner(t *testing.T) {
	for _, platform := range []string{"linux/amd64", "linux/arm64"} {
		t.Run(platform, func(t *testing.T) {
			_, plan := internalRuntimePlanFixture(t, platform)
			plan.Environment.Publication, plan.Environment.Signing = nil, nil
			plan.Environment.DiskEvidence, plan.Routes = "", nil
			plan.Environment.GitHubARC = "native-kvm-v1"
			plan.Qualification = TierStaticUnqualified
			for _, build := range plan.Builds {
				for _, node := range build.Graph.Nodes {
					if node.ExecutionBinding != nil {
						node.ExecutionBinding.Class.RunsOn = githubARCRunner(platform)
					}
				}
			}
			runner, err := githubDiskBuildFinalizerRunner(plan)
			if err != nil || runner != githubARCRunner(platform) {
				t.Fatalf("runtime-backed disk finalizer = %q, %v", runner, err)
			}
			plan.Builds = append(plan.Builds, plan.Builds[0])
			_, err = githubDiskBuildFinalizerRunner(plan)
			assertFactoryErrorCode(t, err, e.CodeEngineCapability)
		})
	}
}

func TestRuntimeToolChangesLogicalBuildAndBindsEvidence(t *testing.T) {
	for _, platform := range []string{"linux/amd64", "linux/arm64"} {
		t.Run(platform, func(t *testing.T) {
			base := diskPublicationPlanFixtureForHost(t, platform, platform)
			d := base.Definition.Clone()
			d.InternalTools = []definition.InternalTool{{Name: "runtime", Platform: platform, Format: definition.OutputOCI, Components: []string{"packer-runtime"}, Result: "packer-runtime"}}
			d.Outputs[0].RuntimeTools = map[string]string{"image": "runtime", "agent": "runtime"}
			c := base.CatalogSnapshot.Components["image"]
			c.BuilderType, c.OutputType, c.Disk, c.Packer = catalog.BuilderBuildKit, "oci-image", nil, nil
			c.BuildCommand, c.ArtifactPath, c.WriteDir = []string{"buildctl-daemonless.sh", "build"}, "bin/runtime.tar", "bin"
			c.Materials, c.BuildRequirements = nil, nil
			c.ToolchainImage = "moby/buildkit@sha256:" + strings.Repeat("b", 64)
			c.ToolchainImages = nil
			base.CatalogSnapshot.Components["packer-runtime"] = c
			agent := c
			agent.BuilderType, agent.OutputType = catalog.BuilderOCIHermetic, "host-package"
			agent.ToolchainImage, agent.ToolchainFromRun = "", true
			agent.BuildCommand, agent.ArtifactPath = []string{"sh", "-c", "true"}, "bin/agent"
			agent.VendorCommand = []string{"sh", "-c", "true"}
			base.CatalogSnapshot.Components["agent"] = agent
			root := base.CatalogSnapshot.Components["image"]
			root.ToolchainImage, root.ToolchainImages, root.ToolchainFromRun = "", nil, true
			root.VendorCommand = agent.VendorCommand
			base.CatalogSnapshot.Components["image"] = root
			stack, err := catalog.ApplyStack(base.CatalogSnapshot)
			if err != nil {
				t.Fatal(err)
			}
			plan, err := Compile(t.Context(), d, base.Environment, stack, "test")
			if err != nil {
				t.Fatal(err)
			}
			if err := plan.Validate(); err != nil {
				t.Fatal(err)
			}
			missing := d.Clone()
			delete(missing.Outputs[0].RuntimeTools, "agent")
			_, err = Compile(t.Context(), missing, base.Environment, stack, "test")
			assertFactoryErrorCode(t, err, e.CodeEngineCapability)
			if plan.Builds[0].BuildDigest == base.Builds[0].BuildDigest {
				t.Fatal("runtime dependency did not change logical Build")
			}
			var consumer Node
			for _, node := range plan.Graph.Nodes {
				_, instruction, err := plan.producerInstruction(node)
				if err == nil && instruction.Component == "image" && instruction.Kind == ir.KindBuild {
					consumer = node
				}
			}
			tool, ok := plan.runtimeToolForNode(consumer)
			if !ok || tool.Name != "runtime" {
				t.Fatal("consumer lost selected runtime")
			}
			for _, input := range tool.inputs() {
				if !containsString(consumer.Inputs, input) {
					t.Fatalf("runtime lacks evidence dependency %s", input)
				}
			}
			consumers := 0
			for _, node := range plan.Graph.Nodes {
				if selected, ok := plan.runtimeToolForNode(node); ok {
					consumers++
					for _, input := range selected.inputs() {
						if !containsString(node.Inputs, input) {
							t.Fatalf("consumer %s lacks runtime evidence %s", node.ID, input)
						}
					}
				}
			}
			if consumers != 3 {
				t.Fatalf("got %d runtime consumers, want VM, OCI build and shared vendor", consumers)
			}
			testDiskRuntimeSBOMEvidence(t, plan)
		})
	}
}
