// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sbom

import (
	"slices"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

// WithSourceSubject retains the existing source-bound per-artifact subject
// without replacing inspected dependency/file evidence. Both exact subjects and
// Build bindings must already agree; declarations cannot add inspected content.
func WithSourceSubject(document, source *BOM) (*BOM, error) {
	if err := document.Validate(); err != nil {
		return nil, err
	}
	if err := source.Validate(); err != nil {
		return nil, err
	}
	documentBuild, documentArtifact, err := metadataBindings(document.Metadata.Props)
	if err != nil {
		return nil, err
	}
	sourceBuild, sourceArtifact, err := metadataBindings(source.Metadata.Props)
	if err != nil {
		return nil, err
	}
	if documentBuild != sourceBuild || documentArtifact != sourceArtifact || len(source.Metadata.Component.Hashes) != 1 || !slices.Equal(document.Metadata.Component.Hashes, source.Metadata.Component.Hashes) {
		return nil, e.New(e.CodeVerifyFailed, "source declaration differs from inspected component subject")
	}
	result := cloneBOM(document)
	reference := result.Metadata.Component.BOMRef
	inspectedType := result.Metadata.Component.Type
	result.Metadata.Component = cloneComponent(source.Metadata.Component)
	result.Metadata.Component.BOMRef = reference
	// Source declarations supply recipe metadata, not a replacement for the
	// content operation's subject vocabulary (in particular its disk OS type).
	result.Metadata.Component.Type = inspectedType
	if err := result.Validate(); err != nil {
		return nil, err
	}
	return result, nil
}
