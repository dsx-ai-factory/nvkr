// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"path/filepath"
	"reflect"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	authored "github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/development"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
)

func admitInputs(definition authored.Definition, environment authored.Environment) error {
	if err := definition.Validate(); err != nil {
		return err
	}
	if _, err := effectiveExportPush(definition.Exports, environment); err != nil {
		return err
	}
	if err := environment.Validate(); err != nil {
		return err
	}
	if environment.Publication != nil && environment.Publication.BootSelection != nil {
		if err := environment.Publication.BootSelection.ValidateOutputs(definition.Outputs); err != nil {
			return err
		}
	}
	if err := admitScannerPlatforms(definition, environment); err != nil {
		return err
	}
	for _, output := range definition.Outputs {
		if output.Derived != nil && environment.Publication == nil {
			return e.New(e.CodeEngineCapability, "derived output %q requires publication before compilation", output.Name)
		}
		if output.Derived != nil && environment.GitHubDevelopment {
			return e.New(e.CodeEngineCapability, "derived output %q requires a publication namespace fixed at compilation; development attempt relocation is unsupported", output.Name)
		}
		for _, target := range nativeOutputSelections(output) {
			if _, _, err := environment.OutputUtility(target.Platform); err != nil {
				return err
			}
		}
		debianPublication := output.Format == authored.OutputDebianPackage && environment.Publication != nil
		if output.Format == authored.OutputDebianPackage && !debianPublication && environment.Signing != nil {
			return e.New(e.CodeEngineCapability, "Debian publication/signing requires final-byte archive evidence joins")
		}

		if output.Format == authored.OutputDebianPackage && definition.SBOMTool != "" {
			if environment.UtilityContainers != nil && output.Platform != environment.UtilityPlatform {
				return e.New(e.CodeEngineCapability, "native Debian inspection requires a matching admitted reader profile")
			}
			if !debianPublication {
				return e.New(e.CodeEngineCapability, "Debian dependency inspection is not supported for local raw package outputs")
			}
			if _, exists := environment.PackageInspectionProfiles[environment.UtilityPlatform]; !exists {
				return e.New(e.CodeEngineCapability, "Debian payload inspection requires an explicit pinned reader/scanner tooling profile")
			}
		}
		if output.Format == authored.OutputDebianPackage && !debianPublication && (len(environment.GitHubRunners) != 0 || environment.GitHubARC != "" || environment.GitHubDevelopment) {
			return e.New(e.CodeEngineCapability, "raw Debian outputs currently require local execution")
		}
		if output.Platform == "darwin/arm64" && (environment.Signing != nil || environment.Publication != nil || len(environment.GitHubRunners) != 0 || environment.GitHubARC != "" || environment.GitHubDevelopment) {
			return e.New(e.CodeEngineCapability, "native Mac executable acquisition currently requires a local environment without signing or publication")
		}
	}
	if publication := environment.Publication; publication != nil {
		if environment.GitHubDevelopment {
			namespace, err := development.ParseNamespace(publication.RepositoryPrefix)
			if err != nil {
				return err
			}
			for _, output := range definition.Outputs {
				for _, leaf := range []string{output.Name, "releases-" + output.Name} {
					if err := namespace.ValidateLeaf(leaf); err != nil {
						return err
					}
				}
			}
		}
		for _, name := range sortedKeys(publication.ImageTags) {
			matches := 0
			for _, output := range definition.Outputs {
				if output.Name == name && output.Format == authored.OutputOCI && len(output.Platforms) > 0 {
					matches++
				}
			}
			if matches != 1 {
				return e.New(e.CodeInvalidCatalog, "publication imageTags output %q requires one explicit aggregate OCI output", name)
			}
		}
	}
	if len(environment.GitHubRunners) > 0 {
		platforms := map[string]bool{environment.UtilityPlatform: true}
		for _, output := range definition.Outputs {
			for _, platform := range output.TargetPlatforms() {
				platforms[platform] = true
			}
		}
		for _, platform := range sortedKeys(platforms) {
			if _, ok := environment.GitHubRunners[platform]; !ok {
				return e.New(e.CodeEngineCapability, "githubRunners has no native route for required platform %s", platform)
			}
		}
	}
	if environment.Signing != nil && environment.Signing.Mode == SigningModeCosign && definition.CosignTool == "" {
		return e.New(e.CodeTrustPolicyMissing, "cosign signing requires Definition.cosignTool")
	}
	return nil
}

// Legacy acquisition names bind one platform each. Detect conflicts from the
// authored selections before loading catalogs, while retaining distinct names.
func admitScannerPlatforms(definition authored.Definition, environment authored.Environment) error {
	if environment.UtilityContainers != nil {
		return nil
	}
	platforms := map[string]string{}
	if definition.SBOMTool != "" {
		platforms[definition.SBOMTool] = environment.UtilityPlatform
	}
	for _, tool := range definition.InternalTools {
		scanner := tool.SBOMTool
		if scanner == "" {
			scanner = definition.SBOMTool
		}
		if scanner == "" {
			continue
		}
		if previous, exists := platforms[scanner]; exists && previous != tool.Platform {
			return e.New(e.CodeEngineCapability, "scanner %q selects multiple platforms; per-platform utility containers are required", scanner)
		}
		platforms[scanner] = tool.Platform
	}
	return nil
}

// Run-wide tools use the Definition catalog; explicit internal scanners use
// their producer catalog. Each acquisition binds one exact execution-platform pin.
func selectedTools(definition authored.Definition, environment authored.Environment, source *catalog.Catalog, builds []BuildPlan,
) (map[string]catalog.ToolPin, error) {
	if source == nil {
		return nil, e.New(e.CodeInvalidCatalog, "tool selection requires a resolved catalog")
	}
	tools := map[string]catalog.ToolPin{}
	selectTool := func(name string, selected *catalog.Catalog, platform string) error {
		pin, err := selected.SelectTool(name, platform)
		if err != nil {
			return err
		}
		key := utilityToolName(environment, name, platform)
		if previous, exists := tools[key]; exists && !reflect.DeepEqual(previous, pin) {
			return e.New(e.CodeUnpinnedSource, "selected catalog tool %q has conflicting pins", key)
		}
		tools[key] = pin
		return nil
	}
	if definition.SBOMTool != "" {
		platforms := map[string]bool{}
		hasNonDiskOutput := false
		for _, output := range definition.Outputs {
			if output.Format != authored.OutputDiskImage {
				hasNonDiskOutput = true
				break
			}
		}
		if environment.UtilityContainers == nil && (environment.GitLab == nil || hasNonDiskOutput) {
			platforms[environment.UtilityPlatform] = true
		}
		for _, output := range definition.Outputs {
			if (environment.UtilityContainers != nil || environment.GitLab != nil) && output.Format == authored.OutputDiskImage {
				continue
			}
			for _, target := range nativeOutputSelections(output) {
				_, platform, err := environment.OutputUtility(target.Platform)
				if err != nil {
					return nil, err
				}
				platforms[platform] = true
			}
		}
		for _, platform := range sortedKeys(platforms) {
			if err := selectTool(definition.SBOMTool, source, platform); err != nil {
				return nil, err
			}
		}
	}
	if environment.Signing != nil && environment.Signing.Mode == SigningModeCosign {
		if err := selectTool(definition.CosignTool, source, environment.UtilityPlatform); err != nil {
			return nil, err
		}
	}
	for _, internal := range definition.InternalTools {
		scanner := internal.SBOMTool
		selected := source
		if scanner == "" {
			scanner = definition.SBOMTool
		} else {
			selected = nil
			for _, build := range builds {
				if build.Name == internalToolSelection(internal).Name {
					selected = build.CatalogSnapshot
					break
				}
			}
			if selected == nil {
				return nil, e.New(e.CodePipelineDrift, "internal tool %q lacks its selected scanner catalog", internal.Name)
			}
		}
		if scanner != "" {
			if err := selectTool(scanner, selected, internal.Platform); err != nil {
				return nil, err
			}
		}
	}
	return tools, nil
}

func compileToolOperation(name string, pin catalog.ToolPin, runsOn string) (Node, Artifact) {
	id := "tool/" + name
	node := Node{ID: id, Kind: NodeAcquire, RunsOn: runsOn,
		Network: ir.NetworkDefault, URL: pin.URL, Digest: pin.ArchiveDigest,
		Executable: pin.ExecutablePath, ExecutableDigest: pin.ExecutableDigest, ToolFormat: pin.Format,
		Outputs: []string{id}}
	artifact := Artifact{ID: id, Name: name, Kind: "pipeline-tool",
		MediaType: "application/vnd.nvkr.pipeline-tool.v1", Producer: id,
		Path: filepath.ToSlash(filepath.Join(".nvkr", "factory", "tools", name, pin.ExecutablePath))}
	return node, artifact
}
