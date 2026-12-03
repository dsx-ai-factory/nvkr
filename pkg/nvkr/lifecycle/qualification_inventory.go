// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"context"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/factory"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/releaseview"
)

func checkQualificationInventory(ctx context.Context, plan *factory.Plan, publication delivery.PublicationDescription, output delivery.PublicationOutput, held qualificationPublication) error {
	if err := factory.ValidateInventoryProducerBindings(plan, output.Name, output.InventoryProducers); err != nil {
		return err
	}
	if len(output.InventoryProducers) == 0 {
		return nil
	}
	description, err := releaseview.Describe(publication, releaseview.Options{})
	if err != nil {
		return err
	}
	for _, producer := range output.InventoryProducers {
		var selected releaseview.Description
		for i, input := range producer.Binding.Inputs {
			matched := 0
			for _, sibling := range publication.Outputs {
				if sibling.Name != input.Output {
					continue
				}
				if sibling.Kind != input.Kind || sibling.BuildDigest != input.BuildDigest || sibling.Digest != producer.Materials[i].Digest || sibling.Reference != producer.Binding.RepositoryPrefix+"/"+input.Output+"@"+sibling.Digest {
					return e.New(e.CodeVerifyFailed, "inventory producer sibling differs from its exact publication binding")
				}
				matched++
			}
			if matched != 1 {
				return e.New(e.CodeReleaseIncomplete, "inventory producer lacks exact sibling membership")
			}
			for _, sibling := range description.Outputs {
				if sibling.Name == input.Output {
					sibling.Name = input.Name
					selected.Outputs = append(selected.Outputs, sibling)
				}
			}
		}
		inventory, err := releaseview.ArtifactInventory(selected)
		if err != nil {
			return err
		}
		matched := 0
		for _, subject := range output.BuildSubjects {
			if subject.Component != producer.Component {
				continue
			}
			if subject.Digest != pipeline.FileDigest(inventory) {
				return e.New(e.CodeVerifyFailed, "inventory producer file subject differs from authenticated sibling projection")
			}
			matched++
		}
		if matched != 1 {
			return e.New(e.CodeVerifyFailed, "inventory producer lacks its exact file build subject")
		}
		if len(output.Components) == 1 && output.Components[0] == producer.Component {
			if err := held.CompareDerivedInventory(ctx, output.Name, inventory); err != nil {
				return err
			}
		}
	}
	return nil
}
