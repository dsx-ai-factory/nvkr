// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ir

import (
	"slices"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/target"
)

// ExecutableIndexBuildChild describes one native executable closure. These
// descriptions grant no execution, evidence or named-output reuse authority.
type ExecutableIndexBuildChild struct {
	Platform    string   `json:"platform"`
	BuildDigest string   `json:"buildDigest"`
	Components  []string `json:"components"`
}

type executableIndexBuild struct {
	SchemaVersion     string                      `json:"schemaVersion"`
	RequiredPlatforms []string                    `json:"requiredPlatforms"`
	Children          []ExecutableIndexBuildChild `json:"children"`
}

// ExecutableIndexBuildDigest derives ADR-28's logical identity in nvkr.build.
// It admits an exact, sorted Linux platform set with the same nonempty component
// set in every child. Packaging, annotations and OCI observations are absent.
func ExecutableIndexBuildDigest(requiredPlatforms []string, children []ExecutableIndexBuildChild) (string, error) {
	if err := target.ValidatePlatforms(requiredPlatforms); err != nil {
		return "", err
	}
	if len(children) != len(requiredPlatforms) {
		return "", e.New(e.CodeInvalidCatalog, "executable index children differ from required platforms")
	}
	for i, child := range children {
		if child.Platform != requiredPlatforms[i] || !canonical.IsDigest(child.BuildDigest) || len(child.Components) == 0 {
			return "", e.New(e.CodeInvalidCatalog, "executable index child has invalid platform, Build Digest or components")
		}
		previous := ""
		for _, component := range child.Components {
			if !imageIndexComponent.MatchString(component) || component <= previous {
				return "", e.New(e.CodeInvalidCatalog, "executable index components must be canonical, sorted and unique")
			}
			previous = component
		}
		if !slices.Equal(child.Components, children[0].Components) {
			return "", e.New(e.CodeInvalidCatalog, "executable index children must select the same components")
		}
	}
	return canonical.Digest(canonical.KindBuild, executableIndexBuild{
		SchemaVersion: "nvkr.dev/executable-index-build/v1", RequiredPlatforms: requiredPlatforms, Children: children,
	})
}
