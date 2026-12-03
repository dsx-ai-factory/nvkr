// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

// Integration coverage for the catalog binding validator and inventory compiler.
func TestInventoryProducerCapturedBindings(t *testing.T) {
	for _, platform := range []string{"linux/amd64", "linux/arm64"} {
		t.Run(platform, func(t *testing.T) {
			for _, tc := range []struct {
				name, bindings string
				invalid        bool
			}{
				{"chart", "charts: {chart: {}}", false},
				{"explicit ignore", "ignoredArtifacts: {chart: {}}", false},
				{"missing binding", "charts: {}", true},
				{"wrong kind", "images: {chart: {}}", true},
				{"extra binding", "charts: {chart: {}, extra: {}}", true},
			} {
				t.Run(tc.name, func(t *testing.T) {
					definition, environment, stack := inventoryProducerInputs(t, platform)
					component := stack.Catalog.Components["inventory"]
					component.Bindings = "recipes/artifacts/bindings.yaml"
					component.BindingsContent = "apiVersion: aicr.run/v1beta1\nkind: ArtifactBindings\n" + tc.bindings + "\n"
					stack.Catalog.Components["inventory"] = component
					stack, err := catalog.ApplyStack(stack.Catalog)
					if err != nil {
						t.Fatal(err)
					}
					plan, err := Compile(t.Context(), definition, environment, stack, "test")
					if tc.invalid {
						assertFactoryErrorCode(t, err, e.CodeInvalidCatalog)
						if plan != nil {
							t.Fatal("invalid binding returned a partial Plan")
						}
						return
					}
					if err != nil {
						t.Fatal(err)
					}
					if err := plan.Validate(); err != nil {
						t.Fatal(err)
					}
				})
			}
		})
	}
}
