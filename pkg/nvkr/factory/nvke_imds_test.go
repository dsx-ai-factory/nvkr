// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"slices"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/sbom"
)

func TestNVKEIMDSNamedOutputEvidence(t *testing.T) {
	t.Chdir("../../..")
	const agent = "dsx-imds-node-attestor-agent"
	// Exercise recorded output identities without fetching source pin sets while
	// compiling Definitions. Separate graph tests cover authored selection changes.
	plan := nvkeBaselinePlan(t)
	families := []string{"disks", "disks-ubuntu24"}
	diskNames := map[string]bool{}
	for _, family := range families {
		doc := nvkeSplitDefinition(t, "inputs/definitions/nvke/"+family+".yaml")
		for _, output := range doc.Outputs {
			diskNames[output.Name] = true
		}
	}
	// Check the complete output set before filtering evidence by family. A
	// standalone IMDS output must not be hidden by the per-disk name filter.
	authored := map[string]bool{}
	for _, output := range plan.Definition.Outputs {
		authored[output.Name] = true
	}
	if len(plan.LifecycleOutputs) != len(authored) {
		t.Fatal("recorded output membership differs from the complete Definition")
	}
	seen := map[string]bool{}
	for _, output := range plan.LifecycleOutputs {
		if !authored[output.Name] {
			t.Fatalf("unexpected or duplicate output: %q", output.Name)
		}
		delete(authored, output.Name)
		if output.Kind != definition.OutputDiskImage {
			if slices.Contains(output.Components, agent) || output.Name == agent {
				t.Fatalf("internal IMDS producer became a standalone output: %+v", output)
			}
			continue
		}
		if !diskNames[output.Name] || seen[output.Name] {
			t.Fatalf("unexpected or duplicate disk output: %q", output.Name)
		}
		seen[output.Name] = true
	}
	if len(seen) != len(diskNames) {
		t.Fatalf("disk output membership = %v, want %v", seen, diskNames)
	}
	for _, family := range families {
		t.Run(family, func(t *testing.T) {
			doc := nvkeSplitDefinition(t, "inputs/definitions/nvke/"+family+".yaml")
			names := map[string]bool{}
			for _, output := range doc.Outputs {
				names[output.Name] = true
			}
			outputs := 0
			for _, output := range plan.LifecycleOutputs {
				if !names[output.Name] {
					continue
				}
				outputs++
				if output.Kind != definition.OutputDiskImage || !slices.Contains(output.Components, agent) {
					t.Fatalf("unexpected output or incomplete producer closure: %+v", output)
				}
			}
			var builds []BuildPlan
			for _, build := range plan.Builds {
				if names[build.Name] {
					builds = append(builds, build)
				}
			}
			if len(doc.Outputs) != 4 || outputs != 4 || len(builds) != 4 {
				t.Fatal("internal WLI producer changed Release membership")
			}
			for _, build := range builds {
				hashes := map[string]string{}
				for _, component := range build.ResolvedComponents {
					hashes[component.Name] = pipeline.FileDigest([]byte(build.Name + "/" + component.Name))
				}
				// Synthetic observations exercise the document join, not a live
				// runtime receipt or an externally executed package build.
				var runtimes []sbom.RuntimeToolchain
				for _, node := range build.Graph.Nodes {
					if node.Kind != ir.KindBuild || node.ToolchainProducer == nil {
						continue
					}
					observed := pipeline.ArtifactResult{Component: node.Component, SHA256: hashes[node.Component],
						RuntimeImage: &pipeline.ProducedImageBinding{BuildDigest: node.ToolchainProducer.BuildDigest,
							Component: node.ToolchainProducer.Component, Platform: build.Platform,
							ArchiveDigest:  pipeline.FileDigest([]byte("runtime archive")),
							ManifestDigest: pipeline.FileDigest([]byte("runtime manifest")),
							ConfigDigest:   pipeline.FileDigest([]byte("runtime config")), LocalImageDigest: pipeline.FileDigest([]byte("runtime config"))}}
					description, err := recordedDiskRuntimeToolchain(plan, build.Name, node.Component, observed)
					if err != nil {
						t.Fatal(err)
					}
					runtimes = append(runtimes, description...)
				}
				documents, err := diskBuildDocuments(build, hashes, runtimes...)
				if err != nil {
					t.Fatal(err)
				}
				bom := documents[agent]
				if bom == nil || len(bom.Metadata.Component.Hashes) != 1 || bom.Metadata.Component.Hashes[0].Content != strings.TrimPrefix(hashes[agent], "sha256:") {
					t.Fatal("disk producer evidence omits the observed IMDS executable")
				}
				props := map[string]string{}
				for _, property := range bom.Metadata.Component.Properties {
					props[property.Name] = property.Value
				}
				component := build.CatalogSnapshot.Components[agent]
				arch := strings.TrimPrefix(build.Platform, "linux/")
				if props["nvkr:commit"] != component.Commit || props["nvkr:treeHash"] != component.TreeHash || props["nvkr:toolchain"] != component.ToolchainImages[arch] {
					t.Fatalf("IMDS producer evidence lost source/toolchain binding: %v", props)
				}
				if err := validateDiskBuildDocument(plan, build.Name, agent, hashes[agent], bom); err != nil {
					t.Fatal(err)
				}
				if err := validateDiskBuildDocument(plan, build.Name, agent, pipeline.FileDigest([]byte("substitution")), bom); factoryErrorCode(err) != e.CodeVerifyFailed {
					t.Fatalf("substituted IMDS subject: %v", err)
				}
				for _, sibling := range builds {
					if sibling.Name != build.Name {
						if err := validateDiskBuildDocument(plan, sibling.Name, agent, hashes[agent], bom); factoryErrorCode(err) != e.CodeVerifyFailed {
							t.Fatalf("IMDS evidence reused across named outputs: %v", err)
						}
					}
				}
			}
		})
	}
}
