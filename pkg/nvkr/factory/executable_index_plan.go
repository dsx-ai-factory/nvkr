// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"slices"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
)

// ExecutableIndexPlan freezes the native closures before execution. The exact
// artifact, result and SBOM names derive injectively from BuildTarget/component.
type ExecutableIndexPlan struct {
	RequiredPlatforms []string                   `json:"requiredPlatforms"`
	Children          []ExecutableIndexChildPlan `json:"children"`
}

type ExecutableIndexChildPlan struct {
	Platform    string   `json:"platform"`
	BuildTarget string   `json:"buildTarget"`
	BuildDigest string   `json:"buildDigest"`
	Components  []string `json:"components"`
}

func (index *ExecutableIndexPlan) Clone() *ExecutableIndexPlan {
	if index == nil {
		return nil
	}
	clone := &ExecutableIndexPlan{RequiredPlatforms: slices.Clone(index.RequiredPlatforms), Children: slices.Clone(index.Children)}
	for i := range clone.Children {
		clone.Children[i].Components = slices.Clone(index.Children[i].Components)
	}
	return clone
}

func (index *ExecutableIndexPlan) buildDigest() (string, error) {
	if index == nil {
		return "", e.New(e.CodeUnverifiedRef, "executable index requirements are absent")
	}
	children := make([]ir.ExecutableIndexBuildChild, len(index.Children))
	for i, child := range index.Children {
		if !safeGraphID(child.BuildTarget) {
			return "", e.New(e.CodeUnverifiedRef, "executable index has an invalid native target")
		}
		children[i] = ir.ExecutableIndexBuildChild{Platform: child.Platform, BuildDigest: child.BuildDigest, Components: slices.Clone(child.Components)}
	}
	return ir.ExecutableIndexBuildDigest(index.RequiredPlatforms, children)
}

func (index *ExecutableIndexPlan) ValidateFor(outputName, buildDigest string, components []string) error {
	digest, err := index.buildDigest()
	if err != nil {
		return err
	}
	if !canonicalName.MatchString(outputName) || (buildDigest != "" && digest != buildDigest) {
		return e.New(e.CodeUnverifiedRef, "executable index differs from its named output identity")
	}
	for _, child := range index.Children {
		if child.BuildTarget != outputName+"/"+child.Platform || (components != nil && !slices.Equal(components, child.Components)) {
			return e.New(e.CodeUnverifiedRef, "executable child belongs to another output or component set")
		}
	}
	return nil
}
