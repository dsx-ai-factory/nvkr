// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"slices"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
)

func gitlabSourceSeeds(plan *Plan) (map[string]Node, error) {
	ordered, _, err := sourceSchedulingProjection(plan)
	if err != nil {
		return nil, err
	}
	return sourceSeeds(plan, ordered, func(node Node) (string, error) {
		return gitlabNodePlatform(plan, node)
	}, func(instruction ir.Node) bool {
		access, exists := plan.Environment.SourceAccess[instruction.Repo]
		return !exists || access.CredentialRef == ""
	})
}

func gitlabSourceSeed(plan *Plan, nodeID string) (*pipeline.SourceSeed, error) {
	seeds, err := gitlabSourceSeeds(plan)
	if err != nil {
		return nil, err
	}
	seed, shared := seeds[nodeID]
	if !shared {
		return nil, nil
	}
	_, instruction, err := plan.producerInstruction(seed)
	if err != nil {
		return nil, err
	}
	root, err := sourceRootForNode(plan, seed, instruction)
	if err != nil {
		return nil, err
	}
	platform, err := gitlabNodePlatform(plan, seed)
	if err != nil {
		return nil, err
	}
	return &pipeline.SourceSeed{Instruction: instruction, Root: root, Platform: platform, FailureCode: e.CodeVerifyFailed}, nil
}

func gitlabSeedOwner(seeds map[string]Node, nodeID string) bool {
	for _, seed := range seeds {
		if seed.ID == nodeID {
			return true
		}
	}
	return false
}

func gitlabEffectiveInputs(node Node, seeds map[string]Node) []string {
	inputs := slices.Clone(node.Inputs)
	if seed, shared := seeds[node.ID]; shared {
		return uniqueSorted(append(inputs, seed.Outputs...))
	}
	return inputs
}

func gitlabSeedInputSet(node Node, seeds map[string]Node) map[string]bool {
	inputs := map[string]bool{}
	if seed, shared := seeds[node.ID]; shared {
		for _, output := range seed.Outputs {
			inputs[output] = true
		}
	}
	return inputs
}
