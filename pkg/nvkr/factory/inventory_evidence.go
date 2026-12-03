// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"context"
	"reflect"
	"sort"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/derivedoutput"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

// InventoryProducerBindings returns detached compiler descriptions for one exact
// output. Callers must authenticate runtime subjects independently.
func InventoryProducerBindings(plan *Plan, output string) []derivedoutput.ProducerEvidence {
	var result []derivedoutput.ProducerEvidence
	if plan == nil {
		return nil
	}
	for _, build := range plan.Builds {
		if build.Name != output || build.Graph == nil {
			continue
		}
		for _, node := range build.Graph.Nodes {
			if node.Inventory != nil {
				result = append(result, derivedoutput.ProducerEvidence{Component: node.Component, Binding: node.Inventory.Clone()})
			}
		}
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Component < result[j].Component })
	return result
}

func observeInventoryEvidence(ctx context.Context, plan *Plan, output string, artifacts map[string]Artifact) ([]derivedoutput.ProducerEvidence, error) {
	producers := InventoryProducerBindings(plan, output)
	for i := range producers {
		producer := &producers[i]
		for _, input := range producer.Binding.Inputs {
			// Reuse the package owner for every exact requirement, including indexes.
			selected := &derivedoutput.Binding{Encoding: producer.Binding.Schema, RepositoryPrefix: producer.Binding.RepositoryPrefix, Inputs: []derivedoutput.Input{{Name: input.Output, Kind: input.Kind, BuildDigest: input.BuildDigest}}}
			materials, err := observeDerivedMaterials(ctx, plan, selected, artifacts)
			if err != nil {
				return nil, err
			}
			producer.Materials = append(producer.Materials, materials...)
		}
	}
	return producers, nil
}

// ValidateInventoryProducerBindings compares signed descriptions to the original
// compiled Run. Equal digests do not authorize a different named material.
func ValidateInventoryProducerBindings(plan *Plan, output string, actual []derivedoutput.ProducerEvidence) error {
	expected := InventoryProducerBindings(plan, output)
	if len(expected) != len(actual) {
		return e.New(e.CodeVerifyFailed, "publication omits or adds an inventory producer")
	}
	for i := range expected {
		if expected[i].Component != actual[i].Component || !reflect.DeepEqual(expected[i].Binding, actual[i].Binding) {
			return e.New(e.CodeVerifyFailed, "publication substitutes an inventory producer binding")
		}
	}
	var components []string
	for _, producer := range expected {
		components = append(components, producer.Component)
	}
	return derivedoutput.ValidateProducerEvidence(actual, components)
}
