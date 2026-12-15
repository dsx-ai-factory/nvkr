// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package definition

import (
	"maps"
	"slices"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/execution"
)

// Clone transfers ownership of every mutable authored value to its new owner.
func (input Definition) Clone() Definition {
	input.Exports = cloneExports(input.Exports)
	input.Catalog.Overlays = append([]string(nil), input.Catalog.Overlays...)
	input.Catalogs = slices.Clone(input.Catalogs)
	for i := range input.Catalogs {
		input.Catalogs[i].Overlays = slices.Clone(input.Catalogs[i].Overlays)
	}
	input.InternalTools = slices.Clone(input.InternalTools)
	for i := range input.InternalTools {
		tool := &input.InternalTools[i]
		tool.Components = slices.Clone(tool.Components)
		if tool.Catalog != nil {
			value := *tool.Catalog
			value.Overlays = slices.Clone(value.Overlays)
			tool.Catalog = &value
		}
	}
	input.Outputs = append([]DefinitionOutput(nil), input.Outputs...)
	for i := range input.Outputs {
		out := &input.Outputs[i]
		out.RuntimeTools = maps.Clone(out.RuntimeTools)
		out.Derived = out.Derived.Clone()
		out.Components = append([]string(nil), out.Components...)
		out.Platforms = slices.Clone(out.Platforms)
		if out.Catalog != nil {
			value := *out.Catalog
			value.Overlays = append([]string(nil), value.Overlays...)
			out.Catalog = &value
		}
		if out.APT != nil {
			value := *out.APT
			out.APT = &value
		}
		if out.Imager != nil {
			value := *out.Imager
			out.Imager = &value
		}
		if out.Helm != nil {
			value := *out.Helm
			value.Images = maps.Clone(value.Images)
			out.Helm = &value
		}
	}
	return input
}

// Clone transfers ownership without changing the authored environment's identity.
func (input Environment) Clone() Environment {
	input.Runtime.BuildKitProfiles = slices.Clone(input.Runtime.BuildKitProfiles)
	if input.Tekton != nil {
		value := *input.Tekton
		value.Smoke = value.Smoke.Clone()
		input.Tekton = &value
	}
	if input.GitLab != nil {
		value := *input.GitLab
		value.AdditionalRefs = slices.Clone(value.AdditionalRefs)
		value.PipelineSources = slices.Clone(value.PipelineSources)
		value.Runners = maps.Clone(value.Runners)
		for platform, runner := range value.Runners {
			runner.Tags = slices.Clone(runner.Tags)
			if runner.Disk != nil {
				disk := *runner.Disk
				disk.Tags = slices.Clone(disk.Tags)
				runner.Disk = &disk
			}
			value.Runners[platform] = runner
		}
		input.GitLab = &value
	}
	if input.LocalPublication != nil {
		value := *input.LocalPublication
		input.LocalPublication = &value
	}
	input.GitHubRuntimeSources = slices.Clone(input.GitHubRuntimeSources)
	if input.ToolchainAccess != nil {
		value := *input.ToolchainAccess
		value.PrivateRoots = slices.Clone(value.PrivateRoots)
		value.PublicRoots = slices.Clone(value.PublicRoots)
		if value.Reader != nil {
			reader := *value.Reader
			value.Reader = &reader
		}
		input.ToolchainAccess = &value
	}
	if input.GitHubRuntimeSource != nil {
		value := *input.GitHubRuntimeSource
		input.GitHubRuntimeSource = &value
	}
	if input.QualificationResults != nil {
		value := *input.QualificationResults
		input.QualificationResults = &value
	}
	input.UtilityContainers = maps.Clone(input.UtilityContainers)
	input.GitHubRunners = maps.Clone(input.GitHubRunners)
	input.GitHubDispatchBranches = append([]string(nil), input.GitHubDispatchBranches...)
	input.ExecutionClasses = execution.CloneClasses(input.ExecutionClasses)
	input.PackageInspectionProfiles = maps.Clone(input.PackageInspectionProfiles)
	input.DiskEvidenceOverrides = maps.Clone(input.DiskEvidenceOverrides)
	if input.SourceAccess != nil {
		original := input.SourceAccess
		input.SourceAccess = make(map[string]SourceAccess, len(original))
		for key, value := range original {
			input.SourceAccess[key] = value
		}
	}
	if input.Publication != nil {
		value := *input.Publication
		value.Transports = slices.Clone(value.Transports)
		value.ImageTags = maps.Clone(value.ImageTags)
		if value.BootSelection != nil {
			selection := value.BootSelection.Clone()
			value.BootSelection = &selection
		}
		value.ObjectStores = slices.Clone(value.ObjectStores)
		for index := range value.ObjectStores {
			if value.ObjectStores[index].Serving != nil {
				serving := *value.ObjectStores[index].Serving
				value.ObjectStores[index].Serving = &serving
			}
			if value.ObjectStores[index].S3 != nil {
				copyS3 := *value.ObjectStores[index].S3
				value.ObjectStores[index].S3 = &copyS3
			}
		}
		input.Publication = &value
	}
	if input.Signing != nil {
		value := *input.Signing
		input.Signing = &value
	}
	input.Runtime.NativeToolchains = maps.Clone(input.Runtime.NativeToolchains)
	input.Runtime.ImageLocations = maps.Clone(input.Runtime.ImageLocations)
	input.Runtime.Services = append([]string(nil), input.Runtime.Services...)
	input.Runtime.Setup = append([]string(nil), input.Runtime.Setup...)
	if input.Runtime.Variables != nil {
		original := input.Runtime.Variables
		input.Runtime.Variables = make(map[string]string, len(original))
		for key, value := range original {
			input.Runtime.Variables[key] = value
		}
	}
	return input
}

func cloneExports(exports []Export) []Export {
	result := slices.Clone(exports)
	for i := range result {
		if result[i].Push != nil {
			value := *result[i].Push
			result[i].Push = &value
		}
	}
	return result
}
