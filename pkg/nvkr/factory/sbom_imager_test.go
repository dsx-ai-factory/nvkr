// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"bytes"
	"context"
	"io"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/internal/testimager"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/sbom"
)

func TestImagerSBOMProducerToPublication(t *testing.T) {
	const dir = "inputs/experiments/qcow-imager/"
	const name = "qcow-imager-amd64"
	plan, err := CompileAuthoredFiles(t.Context(), "../../..", dir+"definition-amd64.yaml", dir+"environment-local-amd64.yaml", "test")
	if err != nil {
		t.Fatal(err)
	}
	_, artifacts := planIndex(plan)
	node := planNode(plan, name+"/sbom")
	payload := artifacts["artifact/"+name+"/"+name]
	producer := planNode(plan, payload.Producer)
	if plan.Definition.SBOMTool == "" || !slices.Contains(node.Inputs, "tool/"+plan.Definition.SBOMTool) ||
		!slices.Contains(node.Inputs, payload.ID) || node.Network != ir.NetworkNone {
		t.Fatal("missing offline executable SBOM inputs")
	}
	for _, tc := range []struct {
		name string
		edit func(*Plan, *Artifact, *ir.Node)
	}{
		{"no binary scan fallback", func(p *Plan, _ *Artifact, _ *ir.Node) { p.Definition.Outputs[0].Imager = nil }},
		{"wrong member", func(p *Plan, _ *Artifact, _ *ir.Node) { p.Definition.Outputs[0].Imager.Member = "other.efi" }},
		{"wrong output format", func(p *Plan, _ *Artifact, _ *ir.Node) { p.Definition.Outputs[0].Format = "other" }},
		{"wrong platform", func(p *Plan, _ *Artifact, _ *ir.Node) { p.Definition.Outputs[0].Platform = "linux/arm64" }},
		{"extra component", func(p *Plan, _ *Artifact, _ *ir.Node) { p.Definition.Outputs[0].Components = []string{name, "extra"} }},
		{"wrong component", func(_ *Plan, a *Artifact, _ *ir.Node) { a.Component = "sibling" }},
		{"wrong artifact", func(_ *Plan, a *Artifact, _ *ir.Node) { a.ID = "other" }},
		{"wrong producer", func(_ *Plan, a *Artifact, _ *ir.Node) { a.Producer = "other" }},
		// Each nested-producer condition alone: the other two stay valid.
		{"wrong builder", func(_ *Plan, _ *Artifact, n *ir.Node) { n.BuilderType = ir.BuilderPinnedTool }},
		{"other profile", func(_ *Plan, _ *Artifact, n *ir.Node) { n.BuildKitProfile, n.BuildKitProfileGrant = "other", "other" }},
		{"ungranted profile", func(_ *Plan, _ *Artifact, n *ir.Node) { n.BuildKitProfileGrant = "" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			other, input := *plan, payload
			other.Definition.Outputs = slices.Clone(plan.Definition.Outputs)
			imager := *other.Definition.Outputs[0].Imager
			other.Definition.Outputs[0].Imager = &imager
			// Builds and their graph nodes are shared with plan; edit copies.
			other.Builds = slices.Clone(plan.Builds)
			var instruction *ir.Node
			for i, build := range other.Builds {
				if build.Name != payload.BuildTarget || build.Graph == nil {
					continue
				}
				graph := *build.Graph
				graph.Nodes = slices.Clone(graph.Nodes)
				other.Builds[i].Graph = &graph
				for j := range graph.Nodes {
					if graph.Nodes[j].ID == producer.IRNode {
						instruction = &graph.Nodes[j]
					}
				}
			}
			if instruction == nil {
				t.Fatal("missing producer instruction")
			}
			tc.edit(&other, &input, instruction)
			_, err := other.sbomPayloadKind(input)
			assertFactoryErrorCode(t, err, e.CodeEngineCapability)
		})
	}
	raw := testimager.UKI("amd64")
	digest := pipeline.FileDigest(raw)
	report := strings.TrimPrefix(digest, "sha256:") + "  qcow-imager.efi\n" + `{
		"manifest_version":1,"config":{"name":"image","distribution":"ubuntu","architecture":"x86-64","output_format":"uki","release":"resolute"},
		"packages":[{"type":"deb","name":"systemd","version":"259.1","architecture":"amd64"}],"extension":{}}`
	for _, tc := range []struct {
		name string
		want e.Code
	}{
		{"exact", ""}, {"missing", e.CodeProvenanceMissing}, {"wrong subject", e.CodeVerifyFailed},
		{"changed EFI", e.CodeVerifyFailed}, {"changed report at publication", e.CodeVerifyFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			// Substitute only nested execution. The producer writes the real
			// result slot and the SBOM node reopens both it and the EFI.
			run := func(n ir.Node, opts pipeline.RunOptions) (*pipeline.ArtifactResult, error) {
				if !opts.CollectImagerInventory {
					t.Fatal("producer omitted in-build inventory collection")
				}
				body, inventory := raw, report
				switch tc.name {
				case "missing":
					inventory = ""
				case "wrong subject":
					inventory = strings.Repeat("0", 64) + report[64:]
				case "changed EFI":
					body = []byte("other EFI")
				}
				if err := writeFactoryFile(t.Context(), payload.Path, body, 0o644); err != nil {
					return nil, err
				}
				return &pipeline.ArtifactResult{
					Component: n.Component, BuilderType: n.BuilderType, Toolchain: n.Toolchain, OutputType: n.OutputType,
					Path: n.ArtifactPath, AbsPath: payload.Path, SHA256: digest, Size: int64(len(raw)), ImagerInventory: inventory,
				}, nil
			}
			access := producerRuntimeAccess{admitNested: func(context.Context, *Plan, BuildPlan, ir.Node, string, pipeline.ImageAccess) (*pipeline.NestedBuildAdmission, error) {
				return &pipeline.NestedBuildAdmission{}, nil
			}}
			if err := executeProducerWithRuntime(t.Context(), plan, producer, "docker", 1, io.Discard, io.Discard, run, nil, access); err != nil {
				t.Fatal(err)
			}
			// Like the archive reader, this method does not run the scanner.
			set := artifacts[node.Outputs[0]]
			err := executeSBOM(t.Context(), plan, node, artifacts, io.Discard)
			if tc.want != "" && tc.name != "changed report at publication" {
				assertFactoryErrorCode(t, err, tc.want)
				if _, err := os.Stat(set.Path); !os.IsNotExist(err) {
					t.Fatalf("refusal exposed SBOM output: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if tc.name == "changed report at publication" {
				path := artifacts["result/"+name+"/"+name].Path
				data, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, bytes.ReplaceAll(data, []byte("259.1"), []byte("259.2")), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			objects, err := sbomPublicationObjects(t.Context(), plan, set, artifacts, func(path string) (string, error) { return path, nil })
			if tc.want != "" {
				assertFactoryErrorCode(t, err, tc.want)
				return
			}
			if err != nil || len(objects) != 2 {
				t.Fatalf("publication objects=%d: %v", len(objects), err)
			}
			var bom sbom.BOM
			if err := canonical.UnmarshalExact(bytes.TrimSpace(objects[1].Bytes), &bom); err != nil {
				t.Fatal(err)
			}
			if "sha256:"+bom.Metadata.Component.Hashes[0].Content != digest || len(bom.Components) != 1 ||
				bom.Components[0].PURL != "pkg:deb/ubuntu/systemd@259.1?arch=amd64&distro=resolute" ||
				!slices.Contains(bom.Metadata.Props, sbom.Property{Name: "nvkr:dependencyInspection", Value: sbom.ImagerInventoryMethod}) {
				t.Fatalf("wrong EFI inventory: %+v", bom)
			}
		})
	}
}
