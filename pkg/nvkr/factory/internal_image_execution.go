// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"context"
	"maps"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
)

func (owner *LocalRunResult) retainInternalImage(ctx context.Context, plan *Plan, selected InternalToolPlan, image *pipeline.ProducedImage) error {
	if err := owner.admitInternalExecutable(ctx, plan, selected); err != nil {
		return err
	}
	binding, err := image.BindingContext(ctx)
	if err != nil {
		return err
	}
	if selected.Format != definition.OutputOCI || !plan.usesProducedImage(selected.Name) || binding.BuildDigest != selected.BuildDigest || binding.Component != selected.Component || binding.Platform != selected.Platform {
		return e.New(e.CodeVerifyFailed, "internal image differs from its selected producer")
	}
	owner.diskMu.Lock()
	defer owner.diskMu.Unlock()
	if owner.diskClosed || owner.diskClosing || owner.internalImages[selected.Name] != nil || owner.internalExecutables[selected.Name] != nil || owner.internalRuntimes[selected.Name] != nil {
		return e.New(e.CodeGateUnmet, "internal image owner is closed or already has production")
	}
	if owner.internalImages == nil {
		owner.internalImages = make(map[string]*pipeline.ProducedImage)
	}
	owner.internalImages[selected.Name] = image
	return nil
}

func (owner *LocalRunResult) borrowInternalImage(ctx context.Context, plan *Plan, name string) (*pipeline.ProducedImage, error) {
	if ctx == nil || owner == nil || plan == nil {
		return nil, e.New(e.CodeUsage, "runtime image requires its original Run, context and Plan")
	}
	identity, err := plan.IdentityDigest()
	if err != nil {
		return nil, err
	}
	if identity != owner.PlanDigest {
		return nil, e.New(e.CodeVerifyFailed, "runtime image consumer changes its Plan")
	}
	var selected InternalToolPlan
	for _, tool := range plan.InternalTools {
		if tool.Name == name {
			selected = tool
		}
	}
	if selected.Name == "" || selected.Format != definition.OutputOCI {
		return nil, e.New(e.CodePipelineDrift, "runtime image has no selected OCI producer")
	}
	owner.diskMu.Lock()
	closed, image := owner.diskClosed || owner.diskClosing, owner.internalImages[name]
	evidence := maps.Clone(owner.internalToolEvidence[name])
	owner.diskMu.Unlock()
	if closed || image == nil {
		return nil, e.New(e.CodeGateUnmet, "runtime image has no live production")
	}
	if err := validateInternalImageBorrow(ctx, plan, selected, image, evidence); err != nil {
		return nil, err
	}
	return image, nil
}

// Only the original Run supplies this interface in production. The seam permits
// testing the file/evidence joins without an API that fabricates ProducedImage.
type internalImageBorrowSource interface {
	BindingContext(context.Context) (pipeline.ProducedImageBinding, error)
	AuthenticateResultContext(context.Context, pipeline.ArtifactResult) error
}

func validateInternalImageBorrow(ctx context.Context, plan *Plan, selected InternalToolPlan, image internalImageBorrowSource, evidence map[string]string) error {
	binding, err := image.BindingContext(ctx)
	if err != nil {
		return err
	}
	if binding.BuildDigest != selected.BuildDigest || binding.Component != selected.Component || binding.Platform != selected.Platform {
		return e.New(e.CodeVerifyFailed, "runtime image substitutes its producer")
	}
	_, artifacts := planIndex(plan)
	result, err := observeProducerPayload(ctx, plan, artifacts[selected.ArtifactID], artifacts)
	if err != nil {
		return err
	}
	if result.SHA256 != binding.ArchiveDigest {
		return e.New(e.CodeVerifyFailed, "runtime archive changed after production")
	}
	recorded, err := readProducerResult(ctx, artifacts[selected.ResultArtifactID].Path)
	if err != nil {
		return err
	}
	if err := image.AuthenticateResultContext(ctx, recorded); err != nil {
		return err
	}
	if err := validateCompletedInternalToolEvidence(ctx, plan, selected, evidence); err != nil {
		return err
	}
	return nil
}
