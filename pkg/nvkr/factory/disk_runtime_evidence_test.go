// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/sbom"
)

// Called with a compiled Plan on both architectures. Synthetic observations
// test document joins only; they cannot recreate the original image owner.
func testDiskRuntimeSBOMEvidence(t *testing.T, plan *Plan) {
	t.Helper()
	var build BuildPlan
	for _, candidate := range plan.Builds {
		if candidate.Name == plan.Definition.Outputs[0].Name {
			build = candidate
		}
	}
	subject := "sha256:" + strings.Repeat("a", 64)
	hashes := map[string]string{}
	for _, component := range build.ResolvedComponents {
		hashes[component.Name] = subject
	}
	observations := map[string]pipeline.ArtifactResult{}
	var runtimes []sbom.RuntimeToolchain
	for _, node := range build.Graph.Nodes {
		if node.Kind != ir.KindBuild || node.ProducedToolchain == nil {
			continue
		}
		binding := &pipeline.ProducedImageBinding{BuildDigest: node.ProducedToolchain.BuildDigest, Component: node.ProducedToolchain.Component,
			Platform: build.Platform, ArchiveDigest: subject, ManifestDigest: "sha256:" + strings.Repeat("b", 64), ConfigDigest: "sha256:" + strings.Repeat("c", 64), LocalImageDigest: "sha256:" + strings.Repeat("c", 64)}
		observed := pipeline.ArtifactResult{Component: node.Component, SHA256: subject, RuntimeImage: binding}
		observations[node.Component] = observed
		description, err := recordedDiskRuntimeToolchain(plan, build.Name, node.Component, observed)
		if err != nil {
			t.Fatal(err)
		}
		runtimes = append(runtimes, description...)
	}
	if len(runtimes) != 2 {
		t.Fatalf("want shell and Packer runtime consumers, got %d", len(runtimes))
	}
	documents, err := diskBuildDocuments(build, hashes, runtimes...)
	if err != nil {
		t.Fatal(err)
	}
	_, err = (&LocalRunResult{}).diskRuntimeToolchains(t.Context(), plan, build)
	assertFactoryErrorCode(t, err, e.CodeVerifyFailed)
	plan.Environment.DiskEvidence = sbom.DiskBuildProvenance
	for _, runtime := range runtimes {
		t.Run(runtime.Consumer, func(t *testing.T) {
			document := documents[runtime.Consumer]
			raw, err := document.Marshal()
			if err != nil {
				t.Fatal(err)
			}
			var persisted sbom.BOM
			if err := canonical.UnmarshalExact(raw, &persisted); err != nil {
				t.Fatal(err)
			}
			for _, mutation := range []string{"exact", "missing observation", "producer", "platform", "manifest", "config", "document manifest", "document config", "document producer"} {
				t.Run(mutation, func(t *testing.T) {
					observed := observations[runtime.Consumer]
					binding := *observed.RuntimeImage
					observed.RuntimeImage = &binding
					bom := persisted
					bom.Metadata.Component.Properties = append([]sbom.Property(nil), persisted.Metadata.Component.Properties...)
					switch mutation {
					case "missing observation":
						observed.RuntimeImage = nil
					case "producer":
						binding.BuildDigest = subject
					case "platform":
						binding.Platform = "linux/s390x"
					case "manifest":
						binding.ManifestDigest = subject
					case "config":
						binding.ConfigDigest = subject
					case "document manifest", "document config", "document producer":
						name := map[string]string{"document manifest": "nvkr:toolchainManifestDigest", "document config": "nvkr:toolchainConfigDigest", "document producer": "nvkr:toolchainBuildDigest"}[mutation]
						for i := range bom.Metadata.Component.Properties {
							if bom.Metadata.Component.Properties[i].Name == name {
								bom.Metadata.Component.Properties[i].Value = subject
							}
						}
					}
					err := validateReconciledDiskDocument(plan, build.Name, runtime.Consumer, subject, &bom, observed)
					if mutation == "exact" {
						if err != nil {
							t.Fatal(err)
						}
					} else {
						assertFactoryErrorCode(t, err, e.CodeVerifyFailed)
					}
				})
			}
		})
	}
	_, err = diskBuildDocuments(build, hashes)
	assertFactoryErrorCode(t, err, e.CodeProvenanceMissing)
}
