// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"context"
	"sort"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/derivedoutput"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
)

func bindInventoryPackageEdges(plan Plan, nodes map[string]Node, artifacts map[string]Artifact) error {
	for _, build := range plan.Builds {
		for _, instruction := range build.Graph.Nodes {
			if instruction.Inventory == nil {
				continue
			}
			node := nodes[build.Name+"/"+instruction.ID]
			if node.Kind != NodeBuild {
				return e.New(e.CodePipelineDrift, "inventory lacks its exact build operation")
			}
			for _, input := range instruction.Inventory.Inputs {
				id := "package/" + input.Output
				artifact, exists := artifacts[id]
				if !exists || artifact.Name != input.Output || artifact.Kind != lifecyclePackageKind(input.Kind) {
					return e.New(e.CodePipelineDrift, "inventory lacks named package %q", input.Output)
				}
				node.Inputs = append(node.Inputs, id)
			}
			// Package observers also reopen producer records and native evidence.
			node.Inputs = append(node.Inputs, packageProducerResults(node.Inputs, nodes, artifacts)...)
			node.Inputs = append(node.Inputs, publicationSBOMInputs(node.Inputs, nodes, artifacts)...)
			node.Inputs = append(node.Inputs, observationInputs(node.Inputs, artifacts)...)
			node.Inputs = uniqueSorted(node.Inputs)
			nodes[node.ID] = node
		}
	}
	return nil
}

// Every process reopening an inventory carries its exact authentication closure.
// Context inputs are transport/evidence, never additional delivered members.
func bindInventoryContexts(plan *Plan) {
	nodes, _ := planIndex(plan)
	contexts := map[string][]string{}
	for _, build := range plan.Builds {
		for _, instruction := range build.Graph.Nodes {
			if instruction.Inventory == nil {
				continue
			}
			node := nodes[build.Name+"/"+instruction.ID]
			for _, output := range node.Outputs {
				contexts[output] = node.Inputs
			}
		}
	}
	for i := range plan.Graph.Nodes {
		node := &plan.Graph.Nodes[i]
		var additional []string
		for _, input := range node.Inputs {
			for _, dependency := range contexts[input] {
				if !containsString(node.Inputs, dependency) {
					additional = append(additional, dependency)
				}
			}
		}
		node.InventoryInputs = uniqueSorted(additional)
		if len(node.InventoryInputs) == 0 {
			node.InventoryInputs = nil
			continue
		}
		node.Inputs = uniqueSorted(append(node.Inputs, node.InventoryInputs...))
	}
}

// projectInventoryProducer reuses ordinary package authentication. The legacy
// binding adapter is internal; no authored derived declaration is introduced.
func projectInventoryProducer(ctx context.Context, plan *Plan, binding *derivedoutput.ProducerBinding, artifacts map[string]Artifact) ([]byte, string, error) {
	if binding == nil {
		return nil, "", e.New(e.CodePipelineDrift, "inventory producer lacks its binding")
	}
	if err := binding.Validate(); err != nil {
		return nil, "", err
	}
	selected := &derivedoutput.Binding{Encoding: binding.Schema, RepositoryPrefix: binding.RepositoryPrefix}
	aliases := make(map[string]string, len(binding.Inputs))
	for _, input := range binding.Inputs {
		selected.Inputs = append(selected.Inputs, derivedoutput.Input{Name: input.Output, Kind: input.Kind, BuildDigest: input.BuildDigest})
		aliases[input.Output] = input.Name
	}
	sort.Slice(selected.Inputs, func(i, j int) bool { return selected.Inputs[i].Name < selected.Inputs[j].Name })
	materials, err := observeDerivedMaterials(ctx, plan, selected, artifacts)
	if err != nil {
		return nil, "", err
	}
	raw, err := projectPackagedInventoryAs(ctx, plan, selected, artifacts, aliases)
	if err != nil {
		return nil, "", err
	}
	digest, err := canonical.Digest(canonical.KindBuildMaterialManifest, struct {
		Binding   *derivedoutput.ProducerBinding `json:"binding"`
		Materials []derivedoutput.Material       `json:"materials"`
	}{binding, materials})
	return raw, digest, err
}

func executeInventoryProducer(ctx context.Context, plan *Plan, node Node, instruction ir.Node) error {
	_, artifacts := planIndex(plan)
	raw, digest, err := projectInventoryProducer(ctx, plan, instruction.Inventory, artifacts)
	if err != nil {
		return err
	}
	payload := artifacts["artifact/"+node.BuildTarget+"/"+instruction.Component]
	record := artifacts["result/"+node.BuildTarget+"/"+instruction.Component]
	if payload.Path == "" || record.Path == "" {
		return e.New(e.CodePipelineDrift, "inventory producer lacks exact result slots")
	}
	result := pipeline.ArtifactResult{Component: instruction.Component, OutputType: ir.OutputFile,
		BuilderType: ir.BuilderReleaseInventory, EngineClass: ir.BuilderReleaseInventory,
		Qualification: pipeline.ArtifactUnqualified, Path: instruction.ArtifactPath,
		SHA256: pipeline.FileDigest(raw), Size: int64(len(raw)), InputDigest: digest}
	encoded, err := canonical.Marshal(result)
	if err != nil {
		return err
	}
	if err := writeFactoryFile(ctx, payload.Path, raw, 0o644); err != nil {
		return err
	}
	return writeFactoryFile(ctx, record.Path, encoded, 0o644)
}

func observeInventoryProducer(ctx context.Context, plan *Plan, instruction ir.Node, result pipeline.ArtifactResult, artifacts map[string]Artifact) error {
	raw, digest, err := projectInventoryProducer(ctx, plan, instruction.Inventory, artifacts)
	if err != nil {
		return err
	}
	if result.SHA256 != pipeline.FileDigest(raw) || result.Size != int64(len(raw)) || result.InputDigest != digest || result.EngineClass != ir.BuilderReleaseInventory || result.Qualification != pipeline.ArtifactUnqualified || result.MaterialManifestDigest != "" || result.ProfileDigest != "" || result.ExecutionBinding != "" || result.AICRValidation != nil {
		return e.New(e.CodeVerifyFailed, "inventory producer result differs from exact authenticated sibling packages")
	}
	return nil
}
