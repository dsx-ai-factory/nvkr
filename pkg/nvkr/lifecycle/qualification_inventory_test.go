// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"context"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/derivedoutput"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/factory"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/releaseview"
)

// Only the bounded comparison is used by these projection contracts. The
// delivery round-trip tests exercise the real retained publication owner.
type inventoryProjectionPublication struct {
	qualificationPublication
	archive []byte
}

func (p inventoryProjectionPublication) CompareDerivedInventory(ctx context.Context, _ string, raw []byte) error {
	return derivedoutput.ValidateInventoryArchive(ctx, p.archive, raw)
}

func TestQualificationInventoryProducerMembership(t *testing.T) {
	for _, consumer := range []bool{false, true} {
		for _, tc := range []struct {
			name string
			edit func(*delivery.PublicationDescription)
			code e.Code
		}{
			{"exact", nil, ""},
			{"missing sibling", func(p *delivery.PublicationDescription) { p.Outputs = p.Outputs[1:] }, e.CodeReleaseIncomplete},
			{"equal digest sibling substitution", func(p *delivery.PublicationDescription) { p.Outputs[0].Name = "other" }, e.CodeReleaseIncomplete},
			{"changed sibling build", func(p *delivery.PublicationDescription) {
				p.Outputs[0].BuildDigest = "sha256:" + strings.Repeat("e", 64)
			}, e.CodeVerifyFailed},
			{"changed sibling kind", func(p *delivery.PublicationDescription) { p.Outputs[0].Kind = "oci" }, e.CodeVerifyFailed},
			{"changed subject", func(p *delivery.PublicationDescription) { p.Outputs[0].Digest = "sha256:" + strings.Repeat("c", 64) }, e.CodeVerifyFailed},
			{"changed prefix", func(p *delivery.PublicationDescription) {
				p.Outputs[0].Reference = "registry.example.com/other/chart@" + p.Outputs[0].Digest
			}, e.CodeVerifyFailed},
			{"omitted producer", func(p *delivery.PublicationDescription) { p.Outputs[1].InventoryProducers = nil }, e.CodeVerifyFailed},
			{"changed inventory file", func(p *delivery.PublicationDescription) {
				p.Outputs[1].BuildSubjects[0].Digest = "sha256:" + strings.Repeat("d", 64)
			}, e.CodeVerifyFailed},
			{"missing inventory file subject", func(p *delivery.PublicationDescription) { p.Outputs[1].BuildSubjects = nil }, e.CodeVerifyFailed},
		} {
			name := "standalone/" + tc.name
			if consumer {
				name = "consumer/" + tc.name
			}
			t.Run(name, func(t *testing.T) {
				build := "sha256:" + strings.Repeat("a", 64)
				subject := "sha256:" + strings.Repeat("b", 64)
				binding := &derivedoutput.ProducerBinding{Schema: derivedoutput.InventoryV1, RepositoryPrefix: "registry.example.com/nvke", Inputs: []derivedoutput.ProducerInput{{Name: "controller", Output: "chart", Kind: "helm-oci", BuildDigest: build}}}
				producers := []derivedoutput.ProducerEvidence{{Component: "inventory", Binding: binding.Clone(), Materials: []derivedoutput.Material{{Name: "chart", Digest: subject}}}}
				output := delivery.PublicationOutput{Output: delivery.Output{Name: "inventory", Kind: "bundle-oci", BuildDigest: build, Digest: subject, Components: []string{"inventory"}}, InventoryProducers: producers}
				if consumer {
					output.Components = []string{"bundle", "inventory"}
				}
				publication := delivery.PublicationDescription{Outputs: []delivery.PublicationOutput{
					{Output: delivery.Output{Name: "chart", Kind: "helm-oci", BuildDigest: build, Digest: subject, Reference: "registry.example.com/nvke/chart@" + subject, ChartVersion: "1.2.3"}, ChartArchiveDigest: "sha256:" + strings.Repeat("c", 64)}, output,
				}}
				plan := &factory.Plan{Builds: []factory.BuildPlan{{Name: "inventory", Graph: &ir.Graph{Nodes: []ir.Node{{Component: "inventory", Inventory: binding}}}}}}
				description, err := releaseview.Describe(publication, releaseview.Options{})
				if err != nil {
					t.Fatal(err)
				}
				for i := range description.Outputs {
					if description.Outputs[i].Name == "chart" {
						description.Outputs[i].Name = "controller"
					}
				}
				raw, err := releaseview.ArtifactInventory(description, "controller")
				if err != nil {
					t.Fatal(err)
				}
				publication.Outputs[1].BuildSubjects = []delivery.BuildSubject{{Component: "inventory", Digest: pipeline.FileDigest(raw)}}
				archive, err := derivedoutput.InventoryArchive(t.Context(), raw)
				if err != nil {
					t.Fatal(err)
				}
				if tc.edit != nil {
					tc.edit(&publication)
				}
				candidate := publication.Outputs[len(publication.Outputs)-1]
				err = checkQualificationInventory(t.Context(), plan, publication, candidate, inventoryProjectionPublication{archive: archive})
				if tc.code != "" {
					assertCode(t, err, tc.code)
				} else if err != nil {
					t.Fatal(err)
				}
			})
		}
	}
}
