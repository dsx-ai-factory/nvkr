// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package catalog

import (
	"errors"
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestReleaseInventoryAdmission(t *testing.T) {
	for _, platform := range []string{"linux/amd64", "linux/arm64"} {
		for _, tc := range []struct {
			name string
			edit func(*rawComponent)
		}{
			{"valid", nil},
			{"unknown schema", func(c *rawComponent) { c.Schema = "unknown" }},
			{"source", func(c *rawComponent) { c.Source = "source" }},
			{"tool", func(c *rawComponent) { c.Tool = "tool" }},
			{"command", func(c *rawComponent) { c.BuildCommand = []string{"true"} }},
			{"toolchain", func(c *rawComponent) { c.ToolchainImage = "registry.invalid/tool:latest" }},
			{"network", func(c *rawComponent) { c.BuildNetwork = "default" }},
			{"foreign output", func(c *rawComponent) { c.OutputType = "oci-layout" }},
			{"foreign path", func(c *rawComponent) { c.ArtifactPath = "elsewhere.yaml" }},
			{"unsupported platform", func(c *rawComponent) { c.Platforms = []string{"darwin/arm64"} }},
			{"missing outputs", func(c *rawComponent) { c.Materials = nil }},
			{"duplicate output", func(c *rawComponent) { c.Materials["other"] = "chart-output" }},
			{"invalid name", func(c *rawComponent) { c.Materials["../chart"] = "other" }},
		} {
			t.Run(platform+"/"+tc.name, func(t *testing.T) {
				raw := rawComponent{BuilderType: BuilderReleaseInventory, Schema: "aicr-inventory-v1",
					Platforms: []string{platform}, OutputType: "file", ArtifactPath: "inventory.yaml",
					Materials: map[string]string{"chart": "chart-output", "image": "image-output"}}
				if tc.edit != nil {
					tc.edit(&raw)
				}
				component, err := resolveComponent("inventory", raw, nil, nil)
				if tc.edit != nil {
					var coded *e.Error
					if !errors.As(err, &coded) || coded.Code != e.CodeInvalidCatalog {
						t.Fatalf("got %v", err)
					}
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				cat := &Catalog{Components: map[string]Component{"inventory": component}}
				if err := cat.Validate(); err != nil {
					t.Fatal(err)
				}
				description, err := cat.Describe("inventory")
				if err != nil || description.Mode != BuilderReleaseInventory {
					t.Fatalf("inventory description mode = %q, %v", description.Mode, err)
				}
				found, err := cat.Discover(platform, "file")
				if err != nil || len(found) != 1 || found[0].ProducerMode != description.Mode {
					t.Fatalf("inventory discovery disagrees with description: %v, %v", found, err)
				}
				raw.Materials["chart"] = "changed"
				if component.Materials["chart"] != "chart-output" {
					t.Fatal("resolved materials alias authored declaration")
				}
				component.Tool = "foreign"
				if err := validateComponent("inventory", component); err == nil {
					t.Fatal("resolved input bypasses admission")
				}
			})
		}
	}
}

func TestInventorySchemaRejectsOrdinaryProducer(t *testing.T) {
	for _, schema := range []string{"aicr-inventory-v1", "unknown"} {
		t.Run(schema, func(t *testing.T) {
			raw := rawComponent{Schema: schema}
			_, err := resolveComponent("ordinary", raw, nil, nil)
			var coded *e.Error
			if !errors.As(err, &coded) || coded.Code != e.CodeInvalidCatalog || !strings.Contains(err.Error(), "schema requires builderType release-inventory") {
				t.Errorf("resolve: %v", err)
			}
			err = validateComponent("ordinary", Component{Schema: schema})
			if !errors.As(err, &coded) || coded.Code != e.CodeInvalidCatalog || !strings.Contains(err.Error(), "schema requires builderType release-inventory") {
				t.Errorf("validate: %v", err)
			}
		})
	}
}
