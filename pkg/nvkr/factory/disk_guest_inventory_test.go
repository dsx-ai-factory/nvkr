// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/buildgraph"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/sbom"
)

// These are signed-document joins, not simulated guest execution. Real guest
// acceptance remains a separate native Run requirement on both architectures.
func TestValidateGuestDiskDocumentRejectsBindingSubstitution(t *testing.T) {
	for _, platform := range []string{"linux/amd64", "linux/arm64"} {
		for _, inRun := range []bool{false, true} {
			plan := diskPublicationPlanFixture(t, platform)
			output := plan.LifecycleOutputs[0]
			_, artifacts := planIndex(plan)
			component := artifacts[output.ArtifactID].Component
			var build *BuildPlan
			for i := range plan.Builds {
				if plan.Builds[i].Name == output.Name {
					build = &plan.Builds[i]
				}
			}
			if build == nil {
				t.Fatal("no disk Build")
			}
			scanner := "sha256:" + strings.Repeat("c", 64)
			var runtimes []sbom.RuntimeToolchain
			if inRun {
				for i := range build.ResolvedComponents {
					if build.ResolvedComponents[i].Name == component {
						build.ResolvedComponents[i].ToolchainImage, build.ResolvedComponents[i].ToolchainImages, build.ResolvedComponents[i].ToolchainFromRun = "", nil, true
					}
				}
			}
			for i := range build.Graph.Nodes {
				node := &build.Graph.Nodes[i]
				if node.Kind == ir.KindBuild && node.Component == component {
					if inRun {
						node.Toolchain, node.ToolchainPlatform = "", platform
						node.ToolchainProducer = &ir.ProducedToolchain{BuildDigest: "sha256:" + strings.Repeat("d", 64), Component: "runtime"}
						binding := pipeline.ProducedImageBinding{BuildDigest: node.ToolchainProducer.BuildDigest, Component: "runtime", Platform: platform,
							ArchiveDigest: scanner, ManifestDigest: "sha256:" + strings.Repeat("e", 64), ConfigDigest: "sha256:" + strings.Repeat("a", 64), LocalImageDigest: "sha256:" + strings.Repeat("a", 64)}
						var err error
						runtimes, err = diskRuntimeToolchain(*node, pipeline.ArtifactResult{RuntimeImage: &binding})
						if err != nil {
							t.Fatal(err)
						}
					}
					packer := *node.Packer
					packer.GuestSBOMFile, packer.GuestScannerBinding = "guest.cdx.json", "guest-syft"
					node.Packer = &packer
					node.Materials = append(node.Materials, ir.MaterialBinding{Binding: "guest-syft", Producer: "guest-scanner"})
				}
			}
			build.Graph.Nodes = append(build.Graph.Nodes, ir.Node{ID: "guest-scanner", Kind: ir.KindPull, Platform: platform, Digest: scanner, ExecutableArchive: &ir.ExecutableArchive{}})
			subject := "sha256:" + strings.Repeat("b", 64)
			resolved := &buildgraph.Resolved{Platform: platform}
			for _, source := range build.ResolvedComponents {
				if source.Name == component {
					resolved.Components = append(resolved.Components, source)
				}
			}
			sources, _, err := sbom.PerArtifact(resolved, build.BuildDigest, map[string]string{component: subject}, runtimes...)
			if err != nil {
				t.Fatal(err)
			}
			for _, mutation := range []string{"exact", "subject", "source version", "nvkr:buildDigest", "nvkr:artifact", "nvkr:dependencyScannerDigest", "scanner platform", "missing scanner"} {
				t.Run(platform+"/"+mutation, func(t *testing.T) {
					source, reportedSubject := sources[component], subject
					switch mutation {
					case "subject":
						reportedSubject = "sha256:" + strings.Repeat("f", 64)
					case "nvkr:buildDigest":
						source, err = sbom.NewSubject("sha256:"+strings.Repeat("f", 64), component, subject)
					case "nvkr:artifact":
						source, err = sbom.NewSubject(build.BuildDigest, "sibling", subject)
					}
					if err != nil {
						t.Fatal(err)
					}
					bom, err := sbom.ForDiskGuestInventory(source, reportedSubject, []byte(`{"bomFormat":"CycloneDX","specVersion":"1.5","components":[{"type":"library","name":"fixture-package","version":"1"}]}`), scanner)
					if err != nil {
						t.Fatal(err)
					}
					want := e.CodeVerifyFailed
					switch mutation {
					case "exact":
						want = ""
					case "subject", "nvkr:buildDigest", "nvkr:artifact":
					case "source version":
						bom.Metadata.Component.Version = "other-version"
					case "scanner platform", "missing scanner":
						index := len(build.Graph.Nodes) - 1
						original := build.Graph.Nodes[index]
						defer func() { build.Graph.Nodes[index] = original }()
						if mutation == "scanner platform" {
							build.Graph.Nodes[index].Platform = "linux/s390x"
						} else {
							build.Graph.Nodes[index].ExecutableArchive = nil
						}
						want = e.CodeProvenanceMissing
					default:
						for i := range bom.Metadata.Props {
							if bom.Metadata.Props[i].Name == mutation {
								bom.Metadata.Props[i].Value = "sha256:" + strings.Repeat("f", 64)
							}
						}
					}
					if err := bom.Validate(); err != nil {
						t.Fatalf("substitution must reach factory binding admission: %v", err)
					}
					err = validateGuestDiskDocument(plan, output.Name, component, subject, bom, runtimes...)
					if want == "" {
						if err != nil {
							t.Fatal(err)
						}
						return
					}
					assertFactoryErrorCode(t, err, want)
				})
			}
		}
	}
}
