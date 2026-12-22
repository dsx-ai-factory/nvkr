// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
)

// sourceSeeds selects same-Run source owners; a nil eligible function admits
// every fetch that does not require source preparation or a produced toolchain.
func sourceSeeds(plan *Plan, ordered []Node, platformFor func(Node) (string, error), eligible func(ir.Node) bool) (map[string]Node, error) {
	type pin = pipeline.SourceSeedKey
	type closure struct {
		pin
		vendor   string
		platform string
	}
	repositories := map[pin]Node{}
	closures := map[closure]Node{}
	seeds := map[string]Node{}
	for _, node := range ordered {
		if node.Kind != NodeFetch || !irProjectedNode(node) {
			continue
		}
		_, instruction, err := plan.producerInstruction(node)
		if err != nil {
			return nil, err
		}
		// A produced vendor belongs to its original disk job and runtime
		// capability; it cannot seed or consume another job's source closure.
		if instruction.ProducedToolchain != nil || instruction.SourcePreparation != nil || eligible != nil && !eligible(instruction) {
			continue
		}
		vendor, err := ir.VendorSpecIdentity(instruction.VendorCmd, instruction.VendorImage)
		if err != nil {
			return nil, err
		}
		key := pipeline.SourceSeedKeyFor(instruction)
		platform, err := platformFor(node)
		if err != nil {
			return nil, err
		}
		if platform != "linux/amd64" && platform != "linux/arm64" {
			return nil, e.New(e.CodeEngineCapability, "shared source requires an admitted native source platform")
		}
		prepared := closure{key, vendor, platform}
		if seed, exists := closures[prepared]; exists {
			seeds[node.ID] = seed
			continue
		}
		closures[prepared] = node
		if seed, exists := repositories[key]; exists {
			seeds[node.ID] = seed
		} else {
			repositories[key] = node
		}
	}
	return seeds, nil
}
