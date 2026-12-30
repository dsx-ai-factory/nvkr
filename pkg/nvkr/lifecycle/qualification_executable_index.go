// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"context"
	"io"
	"slices"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/sign"
)

// ValidateExecutableIndex checks descriptive aggregate and native membership.
// It authenticates neither signatures nor artifact-check authority.
func (output ArtifactCheckOutput) ValidateExecutableIndex() error {
	binding := output.ExecutableIndex
	if binding == nil || output.Kind != OutputExecutable || output.Platform != "" || len(output.BuildSubjects) != 0 || output.ImageIndex != nil || output.Derived != nil || output.DiskEvidence != "" {
		return e.New(e.CodeVerifyFailed, "executable index checks require exact aggregate membership")
	}
	if err := binding.Validate(); err != nil {
		return err
	}
	if err := (sign.Subject{Ref: output.Reference, Digest: output.Subject}).Validate(); err != nil {
		return err
	}
	components := make([]string, len(binding.Builds[0].BuildSubjects))
	for i, subject := range binding.Builds[0].BuildSubjects {
		components[i] = subject.Component
	}
	return (delivery.Output{Name: output.Name, Kind: output.Kind, Digest: output.Subject, BuildDigest: output.BuildDigest, Components: components, ExecutableIndex: binding}).Validate()
}

// Native projections are descriptions of a checked aggregate, never independent
// receipts. Callers retain the aggregate receipt for the whole operation.
func nativeExecutableChecks(output ArtifactCheckOutput) ([]ArtifactCheckOutput, error) {
	if output.ExecutableIndex == nil {
		return []ArtifactCheckOutput{output}, nil
	}
	if err := output.ValidateExecutableIndex(); err != nil {
		return nil, err
	}
	refs, err := delivery.ExecutableIndexChildReferences(output.Reference, output.ExecutableIndex)
	if err != nil {
		return nil, err
	}
	children := make([]ArtifactCheckOutput, len(refs))
	for i, build := range output.ExecutableIndex.Builds {
		child := output
		child.ExecutableIndex = nil
		child.Reference, child.Subject = refs[i], output.ExecutableIndex.Description.Children[i].ManifestDigest
		child.BuildDigest, child.Platform = build.BuildDigest, build.Platform
		child.BuildSubjects = slices.Clone(build.BuildSubjects)
		children[i] = child
	}
	return children, nil
}

func nativeExecutableCheck(output ArtifactCheckOutput, platform string) (ArtifactCheckOutput, error) {
	children, err := nativeExecutableChecks(output)
	if err != nil {
		return ArtifactCheckOutput{}, err
	}
	for _, child := range children {
		if child.Platform == platform {
			return child, nil
		}
	}
	return ArtifactCheckOutput{}, e.New(e.CodeVerifyFailed, "executable output does not match the selected platform")
}

type executablePlatformBundles interface {
	ExecutablePlatformBundle(string, string) (delivery.BinaryBundle, error)
}
type executablePlatformSource interface {
	executablePlatformBundles
	WriteExecutablePlatformMember(context.Context, string, string, string, io.Writer) (int64, error)
}

type nativeExecutableSource struct {
	source   executablePlatformSource
	platform string
}

func (source nativeExecutableSource) ExecutableBundle(output string) (delivery.BinaryBundle, error) {
	return source.source.ExecutablePlatformBundle(output, source.platform)
}
func (source nativeExecutableSource) WriteExecutableMember(ctx context.Context, output, member string, destination io.Writer) (int64, error) {
	return source.source.WriteExecutablePlatformMember(ctx, output, source.platform, member, destination)
}
