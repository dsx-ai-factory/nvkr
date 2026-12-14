// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"context"
	"net/url"
	"strings"

	"github.com/dsx-ai-factory/nvkr/internal/transportarchive"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/provenance"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/sourceinput"
)

// The validated fetch description already binds these inputs to its IR digest.
// Keep every transitive source and exact patch visible in signed provenance too.
func sourcePreparationDependencies(preparation *sourceinput.Preparation) []provenance.Dependency {
	var dependencies []provenance.Dependency
	if preparation == nil {
		return dependencies
	}
	for _, child := range preparation.Submodules {
		dependencies = append(dependencies, provenance.SourceDependency(child.Repo, child.Commit, child.TreeHash))
		dependencies = append(dependencies, sourcePreparationDependencies(child.Preparation)...)
	}
	for _, patch := range preparation.Patches {
		dependencies = append(dependencies, provenance.Dependency{URI: "nvkr:source-patch/" + url.PathEscape(patch.Name) + "@" + patch.SHA256,
			Digest: map[string]string{"sha256": strings.TrimPrefix(patch.SHA256, "sha256:")}})
	}
	return dependencies
}

// packSourceOutput selects the source policy from the validated producer, never
// from a carrier-supplied receipt or descriptor. Prepared sources must pass full
// reconstruction before transport includes children. Transport excludes .git;
// consumers still authenticate the receipt and every closure byte independently.
func packSourceOutput(ctx context.Context, plan *Plan, artifact Artifact, archive, root string) error {
	nodes, artifacts := planIndex(plan)
	if selected, exists := artifacts[artifact.ID]; !exists || selected != artifact || artifact.Kind != "source-closure" {
		return e.New(e.CodePipelineDrift, "source carrier differs from its exact planned output")
	}
	producer, exists := nodes[artifact.Producer]
	if !exists || producer.Kind != NodeFetch {
		return e.New(e.CodePipelineDrift, "source carrier has no exact fetch producer")
	}
	_, instruction, err := plan.producerInstruction(producer)
	if err != nil {
		return err
	}
	if instruction.SourcePreparation == nil {
		return transportarchive.PackSource(ctx, archive, root, []string{artifact.Path})
	}
	if _, err := InspectRestoredSource(ctx, plan, producer.ID); err != nil {
		return err
	}
	return transportarchive.Pack(ctx, archive, root, []string{artifact.Path})
}
