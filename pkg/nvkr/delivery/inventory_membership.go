// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package delivery

import e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"

func standaloneInventory(binding *OutputBinding) bool {
	return binding != nil && binding.Format == outputFormatBundle && binding.Bundle == nil && len(binding.Components) == 1 && len(binding.InventoryProducers) == 1 && binding.InventoryProducers[0].Component == binding.Components[0]
}

func validateInventoryMembership(outputs map[string]PublishedObject) error {
	for _, object := range outputs {
		for _, producer := range object.Output.InventoryProducers {
			for i, input := range producer.Binding.Inputs {
				sibling, present := outputs[input.Output]
				if !present {
					// Output-local publication is joined against the complete Run at finalization.
					if len(outputs) == 1 {
						continue
					}
					return e.New(e.CodeReleaseIncomplete, "inventory producer lacks an exact sibling in the aggregate publication")
				}
				if sibling.Output == nil || sibling.Output.Derived != nil || sibling.Output.Format != input.Kind || sibling.Output.BuildDigest != input.BuildDigest || sibling.Output.Repository != input.Output || sibling.DescriptorDigest != producer.Materials[i].Digest {
					return e.New(e.CodeVerifyFailed, "inventory producer materials differ from exact sibling publication objects")
				}
			}
		}
	}
	return nil
}
