// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"context"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	authored "github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestCompositeInventoryProducerCompilation(t *testing.T) {
	for _, platform := range []string{"linux/amd64", "linux/arm64"} {
		t.Run(platform, func(t *testing.T) {
			definition, environment, stack := inventoryProducerInputs(t, platform)
			owned := definition.Outputs[1]
			owned.Catalog = &definition.Catalog
			definition.Outputs = definition.Outputs[:1]
			digest, err := definition.Digest()
			if err != nil {
				t.Fatal(err)
			}
			composite := authored.CompositeDefinition{
				APIVersion: authored.CompositeAPIVersion, Kind: authored.CompositeKind,
				Metadata: authored.Metadata{Name: "release"},
				Members:  []authored.CompositeMember{{Name: definition.Metadata.Name, Definition: "member.json", Digest: digest}},
				Outputs:  []authored.DefinitionOutput{owned},
			}
			composition, err := authored.AdmitComposite(t.Context(), "composite.json", mustCanonical(t, composite),
				func(context.Context, string) ([]byte, error) { return mustCanonical(t, definition), nil })
			if err != nil {
				t.Fatal(err)
			}
			plan, err := compileComposition(t.Context(), composition, "environment.json", environment, "test",
				func(context.Context, authored.Catalog) (*catalog.Stack, error) { return stack, nil })
			if err != nil {
				t.Fatal(err)
			}
			if _, member := plan.Composition.MemberOf("inventory"); member || len(plan.Builds) != 2 {
				t.Fatal("composite inventory lost its independent native build")
			}
			const path = ".github/nvkr-run/plan.json"
			tree, err := renderPlanTree(t.Context(), plan, path)
			if err != nil {
				t.Fatal(err)
			}
			decoded, _, err := joinPlanTree(t.Context(), path, tree)
			if err != nil {
				t.Fatal(err)
			}
			if err := decoded.Validate(); err != nil {
				t.Fatal(err)
			}
			decoded.Composition.OwnedOutputs = nil
			assertFactoryErrorCode(t, decoded.Validate(), e.CodeUnverifiedRef)
		})
	}
}
