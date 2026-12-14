// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/derivedoutput"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/provenance"
)

func TestInventoryProducerProvenance(t *testing.T) {
	digest := "sha256:" + strings.Repeat("a", 64)
	binding := &derivedoutput.ProducerBinding{Schema: derivedoutput.InventoryV1, RepositoryPrefix: "registry.example.com/nvke", Inputs: []derivedoutput.ProducerInput{{Name: "chart", Output: "spire", Kind: "helm-oci", BuildDigest: digest}, {Name: "crds", Output: "spire-crds", Kind: "helm-oci", BuildDigest: digest}}}
	producers := []derivedoutput.ProducerEvidence{{Component: "inventory", Binding: binding, Materials: []derivedoutput.Material{{Name: "spire", Digest: digest}, {Name: "spire-crds", Digest: digest}}}}
	plan := &Plan{Builds: []BuildPlan{{Name: "inventory", Graph: &ir.Graph{Nodes: []ir.Node{{Component: "inventory", Inventory: binding}}}}}, LifecycleOutputs: []LifecycleOutputPlan{{Name: "inventory"}}}
	for _, tc := range []struct {
		name   string
		change func(*delivery.PublicationOutput, *[]provenance.Dependency)
		code   e.Code
	}{
		{"exact", nil, ""},
		{"missing all dependencies", func(_ *delivery.PublicationOutput, d *[]provenance.Dependency) { *d = nil }, e.CodeVerifyFailed},
		{"missing one dependency", func(_ *delivery.PublicationOutput, d *[]provenance.Dependency) { *d = (*d)[:1] }, e.CodeProvenanceMissing},
		{"substituted equal digest sibling", func(o *delivery.PublicationOutput, _ *[]provenance.Dependency) {
			o.InventoryProducers[0].Binding.Inputs[0].Output = "spire-crds"
		}, e.CodeVerifyFailed},
		{"changed prefix", func(o *delivery.PublicationOutput, _ *[]provenance.Dependency) {
			o.InventoryProducers[0].Binding.RepositoryPrefix = "registry.example.com/other"
		}, e.CodeVerifyFailed},
		{"omitted producer", func(o *delivery.PublicationOutput, _ *[]provenance.Dependency) { o.InventoryProducers = nil }, e.CodeVerifyFailed},
		{"changed package subject", func(o *delivery.PublicationOutput, _ *[]provenance.Dependency) {
			o.InventoryProducers[0].Materials[0].Digest = "sha256:" + strings.Repeat("b", 64)
		}, e.CodeVerifyFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			output := delivery.PublicationOutput{Output: delivery.Output{Name: "inventory"}, InventoryProducers: derivedoutput.CloneProducerEvidence(producers)}
			deps, err := inventoryMaterialDependencies(output.Name, output.InventoryProducers)
			if err != nil {
				t.Fatal(err)
			}
			if tc.change != nil {
				tc.change(&output, &deps)
			}
			var predicate provenance.Predicate
			predicate.BuildDefinition.ResolvedDependencies = deps
			raw, err := canonical.Marshal(predicate)
			if err != nil {
				t.Fatal(err)
			}
			for _, err := range []error{validateDerivedPredicateMaterials(raw, plan, output), ValidateQualificationRootMaterials(raw, plan, delivery.PublicationDescription{Outputs: []delivery.PublicationOutput{output}})} {
				if tc.code != "" {
					assertFactoryErrorCode(t, err, tc.code)
				} else if err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}
