// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package catalog

import (
	"reflect"
	"slices"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestPinnedToolNativePlatformSelection(t *testing.T) {
	source, pin := platformToolFixture()
	raw := rawComponent{BuilderType: BuilderPinnedTool, Tool: "aicr", Platforms: slices.Clone(source.Platforms),
		ToolchainTool: "runtime", OutputType: PinnedToolOutputFile, ArtifactPath: "recipe.yaml",
		ToolArgs: []string{"recipe", "--output", "{{.Output}}/recipe.yaml"}}
	component, err := resolveComponent("recipe", raw, map[string]Source{"aicr": {Tool: &source}}, &PinLock{Pins: map[string]Pin{"aicr": pin}})
	if err != nil {
		t.Fatal(err)
	}
	if err := validatePinnedTool("recipe", component); err != nil {
		t.Fatal(err)
	}
	for _, platform := range []string{"linux/amd64", "linux/arm64", "darwin/arm64"} {
		t.Run(platform, func(t *testing.T) {
			selected, err := component.ForPlatform(platform)
			if platform == "darwin/arm64" {
				assertCatalogContractCode(t, err, e.CodeEngineCapability)
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			want, err := selectToolPin(pin, platform)
			if err != nil {
				t.Fatal(err)
			}
			if selected.Tool != "aicr" || selected.ToolchainTool != "runtime" || selected.ToolExecutable == nil ||
				!reflect.DeepEqual(*selected.ToolExecutable, want) || selected.ToolExecutables != nil || !slices.Equal(selected.Platforms, []string{platform}) {
				t.Fatalf("native selection lost producer settings or exact pin: %+v", selected)
			}
			if err := validatePinnedTool("recipe", selected); err != nil {
				t.Fatal(err)
			}
			selected.ToolExecutable.ExecutableDigest = "mutated"
			if !reflect.DeepEqual(component.ToolExecutables, pin.Tools) {
				t.Fatal("selection mutated the shared catalog pins")
			}
		})
	}
	for _, tc := range []struct {
		name   string
		mutate func(*Component)
		code   e.Code
	}{
		{"missing pin", func(c *Component) { c.ToolExecutables = c.ToolExecutables[:1] }, e.CodeEngineCapability},
		{"duplicate platform", func(c *Component) { c.ToolExecutables[1] = c.ToolExecutables[0] }, e.CodeEngineCapability},
		{"wrong platform", func(c *Component) { c.Platforms[0] = "darwin/amd64" }, e.CodeEngineCapability},
		{"competing forms", func(c *Component) { c.ToolExecutable = &c.ToolExecutables[0] }, e.CodeInvalidCatalog},
		{"empty pin", func(c *Component) { c.ToolExecutables[0].ExecutableDigest = "" }, e.CodeUnpinnedSource},
	} {
		t.Run(tc.name, func(t *testing.T) {
			changed := component
			changed.ToolExecutables = cloneToolPins(component.ToolExecutables)
			changed.Platforms = slices.Clone(component.Platforms)
			tc.mutate(&changed)
			assertCatalogContractCode(t, validatePinnedTool("recipe", changed), tc.code)
			_, err := changed.ForPlatform("linux/arm64")
			assertCatalogContractCode(t, err, tc.code)
		})
	}
}

func TestManagementDescriptionListsNativeToolPins(t *testing.T) {
	cat, err := LoadContext(t.Context(), Dir("../../../inputs/catalogs/management-clusters"))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"seed-provisioned", "seed-provisioned-recipe", "site-capnico", "site-capnico-recipe"} {
		t.Run(name, func(t *testing.T) {
			description, err := cat.Describe(name)
			if err != nil {
				t.Fatal(err)
			}
			if description.Tool != nil || len(description.Tools) != 2 {
				t.Fatalf("expected both native tool pins: %+v", description.Tools)
			}
			for i, tool := range description.Tools {
				pin := cat.Components[name].ToolExecutables[i]
				if tool.Source != "management-aicr" || tool.DescribedExecutable != describeExecutable(pin) {
					t.Fatalf("description lost exact native pin: %+v", tool)
				}
			}
			description.Tools[0].ExecutableDigest = "changed"
			if cat.Components[name].ToolExecutables[0].ExecutableDigest == "changed" {
				t.Fatal("description aliases catalog pins")
			}
		})
	}
}
