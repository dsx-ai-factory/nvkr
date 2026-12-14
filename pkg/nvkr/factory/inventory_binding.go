// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	authored "github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/derivedoutput"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func inventoryComponents(output authored.DefinitionOutput, cat *catalog.Catalog) []string {
	var names []string
	if cat != nil {
		for _, name := range output.Components {
			if cat.Components[name].BuilderType == catalog.BuilderReleaseInventory {
				names = append(names, name)
			}
		}
	}
	return names
}

// inventoryBindings resolves catalog output references against exact required
// output identities. Catalog validation alone cannot authorize cross-output edges.
func inventoryBindings(output authored.DefinitionOutput, definition authored.Definition, environment authored.Environment, cat *catalog.Catalog, compiled []BuildPlan) (map[string]*derivedoutput.ProducerBinding, error) {
	names := inventoryComponents(output, cat)
	if len(names) == 0 {
		return nil, nil
	}
	if environment.Publication == nil || environment.GitHubDevelopment {
		return nil, e.New(e.CodeEngineCapability, "output %q contains inventory and requires a fixed publication namespace", output.Name)
	}
	if output.Format != authored.OutputBundle {
		return nil, e.New(e.CodeInvalidCatalog, "inventory component closure requires bundle-oci output %q", output.Name)
	}
	builds := make(map[string]BuildPlan, len(compiled))
	for _, build := range compiled {
		builds[build.Name] = build
	}
	outputs := make(map[string]authored.DefinitionOutput, len(definition.Outputs))
	for _, selected := range definition.Outputs {
		outputs[selected.Name] = selected
	}
	bindings := make(map[string]*derivedoutput.ProducerBinding, len(names))
	for _, name := range names {
		component := cat.Components[name]
		binding := &derivedoutput.ProducerBinding{Schema: component.Schema, RepositoryPrefix: environment.Publication.RepositoryPrefix}
		formats := make(map[string]string, len(component.Materials))
		for _, key := range sortedKeys(component.Materials) {
			material := component.Materials[key]
			sibling, exists := outputs[material]
			if !exists || sibling.Derived != nil || material == output.Name || (sibling.Format != authored.OutputHelm && sibling.Format != authored.OutputOCI) {
				return nil, e.New(e.CodeInvalidCatalog, "inventory %q material %q requires a named chart/image output, got %q", name, key, material)
			}
			required, err := outputRequirements(sibling, builds)
			if err != nil {
				return nil, err
			}
			binding.Inputs = append(binding.Inputs, derivedoutput.ProducerInput{Name: key, Output: material, Kind: required.Kind, BuildDigest: required.BuildDigest})
			formats[key] = required.Kind
		}
		// Check captured names against resolved outputs before admitting the graph.
		if err := component.ValidateInventoryBindings(formats); err != nil {
			return nil, e.Wrap(e.CodeInvalidCatalog, err, "inventory %q", name)
		}
		if err := binding.Validate(); err != nil {
			return nil, err
		}
		bindings[name] = binding
	}
	return bindings, nil
}
