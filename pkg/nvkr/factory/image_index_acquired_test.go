// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/sbom"
)

// Synthetic native OCI closures exercise the acquired-image contract without a registry.
func acquiredIndexFixture(t *testing.T) (*Plan, Node, map[string]Artifact) {
	t.Helper()
	t.Chdir(t.TempDir())
	platforms := []string{"linux/amd64", "linux/arm64"}
	plans := make([]*Plan, 2)
	inputs := make([]map[string]Artifact, 2)
	results := make([]pipeline.ArtifactResult, 2)
	for i, platform := range platforms {
		plans[i], inputs[i], results[i] = acquiredImagePlanFixtureNamed(t, platform, []string{"amd", "arm"}[i])
	}
	component := plans[0].CatalogSnapshot.Components["worker"]
	component.Platforms = platforms
	component.Prebuilt.Digests["arm64"] = results[1].SHA256
	stack, err := catalog.ApplyStack(&catalog.Catalog{Components: map[string]catalog.Component{"worker": component}})
	if err != nil {
		t.Fatal(err)
	}
	definition := plans[0].Definition
	definition.Outputs[0].Name = "worker"
	definition.Outputs[0].Platform = ""
	definition.Outputs[0].Platforms = platforms
	plan, err := Compile(t.Context(), definition, plans[0].Environment, stack, "test")
	if err != nil {
		t.Fatal(err)
	}
	_, artifacts := planIndex(plan)
	node := planNode(plan, "package/worker")
	for i, child := range node.ImageIndex.Children {
		source := inputs[i]["artifact/"+[]string{"amd", "arm"}[i]+"/worker"].Path
		if _, err := delivery.ImportAcquiredContainerImage(t.Context(), source, results[i].SHA256, child.Platform, artifacts[child.ArtifactID].Path); err != nil {
			t.Fatal(err)
		}
		writeAcquiredImageResult(t, artifacts[child.ResultArtifactID].Path, results[i])
		bom, err := sbom.NewSubject(child.BuildDigest, "worker", results[i].SHA256)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := bom.Marshal()
		if err != nil {
			t.Fatal(err)
		}
		digest, err := bom.Digest()
		if err != nil {
			t.Fatal(err)
		}
		index, err := canonical.Marshal(sbom.Index{SchemaVersion: sbom.IndexSchemaVersion, BuildDigest: child.BuildDigest, Entries: []sbom.IndexEntry{{Artifact: "worker", ArtifactSHA: results[i].SHA256, SBOMDigest: digest}}})
		if err != nil {
			t.Fatal(err)
		}
		for name, bytes := range map[string][]byte{"index.json": index, "worker.cdx.json": raw} {
			if err := writeFactoryFile(t.Context(), filepath.Join(artifacts[child.SBOMArtifactID].Path, name), bytes, 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	return plan, node, artifacts
}

func TestAcquiredImageIndexPackagingAndObservation(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(Node, map[string]Artifact)
		code   e.Code
	}{
		{name: "exact"},
		{name: "missing arm64", mutate: func(n Node, a map[string]Artifact) { delete(a, n.ImageIndex.Children[1].ArtifactID) }, code: e.CodeReleaseIncomplete},
		{name: "substituted arm64", mutate: func(n Node, a map[string]Artifact) {
			b := a[n.ImageIndex.Children[1].ArtifactID]
			b.Path = a[n.ImageIndex.Children[0].ArtifactID].Path
			a[b.ID] = b
		}, code: e.CodeProvenanceMissing},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan, node, artifacts := acquiredIndexFixture(t)
			if tc.mutate != nil {
				tc.mutate(node, artifacts)
			}
			err := executePackage(t.Context(), plan, node, artifacts, io.Discard)
			if tc.mutate != nil {
				assertFactoryErrorCode(t, err, tc.code)
				if _, err := os.Lstat(artifacts[node.Outputs[0]].Path); !os.IsNotExist(err) {
					t.Fatalf("partial output: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			observed, err := ObserveLifecyclePayload(t.Context(), plan, plan.LifecycleOutputs[0], artifacts)
			if err != nil {
				t.Fatal(err)
			}
			if observed.ImageIndex == nil || len(observed.ImageIndex.Children) != 2 {
				t.Fatal("lost native children")
			}
			for i, child := range observed.ImageIndex.Children {
				instruction, err := producerInstructionFor(plan, artifacts[node.ImageIndex.Children[i].ArtifactID])
				if err != nil {
					t.Fatal(err)
				}
				if child.Platform != node.ImageIndex.Children[i].Platform || child.ManifestDigest != instruction.Digest || child.BuildSubject != instruction.Digest {
					t.Fatalf("acquired native subject changed: %+v", child)
				}
			}
		})
	}
}

func TestAcquiredImageIndexRetainedPublication(t *testing.T) {
	plan, node, artifacts := acquiredIndexFixture(t)
	if err := executePackage(t.Context(), plan, node, artifacts, io.Discard); err != nil {
		t.Fatal(err)
	}
	held, digest, err := captureRetainedOrdinaryPublication(t.Context(), plan, artifacts)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	root := filepath.Join(t.TempDir(), "retained")
	if err := held.WriteLayout(t.Context(), root); err != nil {
		t.Fatal(err)
	}
	inspection, err := delivery.Inspect(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	if inspection.RootDigest != digest {
		t.Fatal("retained publication changed identity")
	}
	seen := map[string]bool{}
	for _, object := range inspection.Root.Objects {
		if binding := object.Evidence; binding != nil {
			if binding.InspectionInputDigest != "" || binding.SubjectKind != "oci-manifest" || seen[binding.Platform] {
				t.Fatalf("acquired image evidence has a substituted subject: %+v", binding)
			}
			seen[binding.Platform] = true
		}
	}
	if len(seen) != 2 || !seen["linux/amd64"] || !seen["linux/arm64"] {
		t.Fatalf("missing native evidence: %v", seen)
	}
}
