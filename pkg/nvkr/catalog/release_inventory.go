// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package catalog

import (
	"reflect"
	"regexp"
	"slices"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/derivedoutput"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

var inventoryMaterialName = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9._-]*[a-z0-9])?$`)

func resolveReleaseInventory(name string, raw rawComponent) (Component, error) {
	allowed := rawComponent{BuilderType: raw.BuilderType, Schema: raw.Schema, Platforms: raw.Platforms,
		OutputType: raw.OutputType, ArtifactPath: raw.ArtifactPath, Materials: raw.Materials, Bindings: raw.Bindings}
	if !reflect.DeepEqual(raw, allowed) {
		return Component{}, e.New(e.CodeInvalidCatalog, "release-inventory component %q may declare only schema, platforms, outputType, artifactPath, materials and bindings", name)
	}
	c := Component{BuilderType: raw.BuilderType, Schema: raw.Schema, Platforms: slices.Clone(raw.Platforms),
		OutputType: raw.OutputType, ArtifactPath: raw.ArtifactPath, Materials: cloneStringMap(raw.Materials), Bindings: raw.Bindings}
	return c, validateReleaseInventory(name, c)
}

func validateReleaseInventory(name string, c Component) error {
	allowed := Component{BuilderType: BuilderReleaseInventory, Schema: c.Schema, Platforms: c.Platforms,
		OutputType: c.OutputType, ArtifactPath: c.ArtifactPath, Materials: c.Materials,
		Bindings: c.Bindings, BindingsContent: c.BindingsContent}
	if !reflect.DeepEqual(c, allowed) {
		return e.New(e.CodeInvalidCatalog, "release-inventory component %q contains foreign producer settings", name)
	}
	if err := validateBindingsDeclaration(c.BuilderType, c.Bindings); err != nil {
		return e.Wrap(e.CodeInvalidCatalog, err, "component %q", name)
	}
	if c.Schema != derivedoutput.InventoryV1 || c.OutputType != PinnedToolOutputFile || c.ArtifactPath != "inventory.yaml" {
		return e.New(e.CodeInvalidCatalog, "release-inventory component %q requires schema aicr-inventory-v1 and file inventory.yaml", name)
	}
	if len(c.Platforms) == 0 || len(c.Platforms) > 2 {
		return e.New(e.CodeInvalidCatalog, "release-inventory component %q requires native Linux platforms", name)
	}
	for i, platform := range c.Platforms {
		if (platform != "linux/amd64" && platform != "linux/arm64") || i > 0 && platform <= c.Platforms[i-1] {
			return e.New(e.CodeInvalidCatalog, "release-inventory component %q requires sorted unique native Linux platforms", name)
		}
	}
	if len(c.Materials) == 0 || len(c.Materials) > 10000 {
		return e.New(e.CodeInvalidCatalog, "release-inventory component %q requires bounded explicit output materials", name)
	}
	seen := make(map[string]bool, len(c.Materials))
	for _, binding := range sortedStringKeys(c.Materials) {
		output := c.Materials[binding]
		if len(binding) > 128 || len(output) > 128 || !inventoryMaterialName.MatchString(binding) || !inventoryMaterialName.MatchString(output) || seen[output] {
			return e.New(e.CodeInvalidCatalog, "release-inventory component %q has invalid or duplicate output material %q", name, binding)
		}
		seen[output] = true
	}
	return nil
}
