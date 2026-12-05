// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"context"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/sbom"
)

// Project only observations authenticated by the original internal image owner.
// The graph supplies the logical producer; image bytes never become a pin.
func (owner *LocalRunResult) diskRuntimeToolchains(ctx context.Context, plan *Plan, build BuildPlan) ([]sbom.RuntimeToolchain, error) {
	var runtimes []sbom.RuntimeToolchain
	for _, node := range build.Graph.Nodes {
		if node.Kind != ir.KindBuild || node.ProducedToolchain == nil {
			continue
		}
		tool, ok := plan.runtimeToolForNode(Node{ID: build.Name + "/" + node.ID, Kind: NodeBuild, BuildTarget: build.Name, IRNode: node.ID})
		if !ok {
			return nil, e.New(e.CodePipelineDrift, "disk runtime evidence lacks its selected internal producer")
		}
		image, err := owner.borrowInternalImage(ctx, plan, tool.Name)
		if err != nil {
			return nil, err
		}
		binding, err := image.BindingContext(ctx)
		if err != nil {
			return nil, err
		}
		description, err := diskRuntimeToolchain(node, pipeline.ArtifactResult{RuntimeImage: &binding})
		if err != nil {
			return nil, err
		}
		runtimes = append(runtimes, description...)
	}
	return runtimes, nil
}

// Restored documents must agree with the exact consumer's producer record and
// graph binding. These records remain descriptions until publication admission.
func recordedDiskRuntimeToolchain(plan *Plan, output, component string, observed pipeline.ArtifactResult) ([]sbom.RuntimeToolchain, error) {
	for _, build := range plan.Builds {
		if build.Name != output {
			continue
		}
		for _, node := range build.Graph.Nodes {
			if node.Component == component && (node.Kind == ir.KindBuild || node.Kind == ir.KindPull) {
				return diskRuntimeToolchain(node, observed)
			}
		}
	}
	return nil, e.New(e.CodeProvenanceMissing, "disk runtime evidence lacks its planned producer")
}

func diskRuntimeToolchain(node ir.Node, observed pipeline.ArtifactResult) ([]sbom.RuntimeToolchain, error) {
	if err := pipeline.ValidateRuntimeImageObservation(node, observed); err != nil {
		return nil, err
	}
	if node.ProducedToolchain == nil {
		return nil, nil
	}
	return []sbom.RuntimeToolchain{{Consumer: node.Component, Producer: *node.ProducedToolchain,
		ManifestDigest: observed.RuntimeImage.ManifestDigest, ConfigDigest: observed.RuntimeImage.ConfigDigest}}, nil
}
