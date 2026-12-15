// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"strings"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/testinput"
)

// ArtifactTestComponent is the producer component whose test inputs validation
// admits. Selection below also accepts explicit CLI recipe variants.
const ArtifactTestComponent = "nvkectl"

// CLIArtifactTestInputs is the validator catalog's temporary
// pre-ADR-36 view. Remove with SelectCLIArtifactTestInputs when binding migrates.
type CLIArtifactTestInputs = struct {
	Output          string `json:"output"`
	BuildDigest     string `json:"buildDigest"`
	Platform        string `json:"platform"`
	Repo            string `json:"repo"`
	Commit          string `json:"commit"`
	TreeHash        string `json:"treeHash"`
	ToolchainImage  string `json:"toolchainImage"`
	ExpectedVersion string `json:"expectedVersion"`
}

// SelectCLIArtifactTestInputs keeps the existing catalog's admission rules
// separate from the descriptive projection until it consumes testinput directly.
func SelectCLIArtifactTestInputs(plan *Plan, output, component string) (*CLIArtifactTestInputs, error) {
	if plan == nil || output == "" || component == "" {
		return nil, e.New(e.CodeUsage, "CLI test input selection requires a Plan, an explicit output and a component")
	}
	record, err := TestInputs(plan)
	if err != nil {
		return nil, err
	}
	var selected testinput.Output
	for _, out := range record.Outputs {
		if out.Name == output {
			selected = out
			break
		}
	}
	if len(selected.Producers) != 1 || selected.MultiPlatform {
		return nil, e.New(e.CodeUsage, "no matching standalone CLI output")
	}
	producer := selected.Producers[0]
	switch producer.Component {
	case ArtifactTestComponent, "nvkectl-module-tags", "nvkectl-local-site", "nvkectl-native-site":
	default:
		return nil, e.New(e.CodeUsage, "no matching standalone CLI output")
	}
	if selected.Platform != "linux/amd64" && selected.Platform != "linux/arm64" {
		return nil, e.New(e.CodeEngineCapability, "CLI artifact tests require Linux AMD64 or ARM64")
	}
	if selected.Format != definition.OutputExecutable {
		return nil, e.New(e.CodeEngineCapability, "CLI artifact tests require an executable output")
	}
	version := ""
	for _, key := range []string{"NVKECTL_VERSION", "NKECTL_VERSION"} {
		value, present := producer.VersionStamps[key]
		if !present {
			continue
		}
		if strings.TrimSpace(value) == "" || (version != "" && version != value) {
			return nil, e.New(e.CodeInvalidCatalog, "CLI version stamps are empty or conflicting")
		}
		version = value
	}
	if version == "" {
		return nil, e.New(e.CodeInvalidCatalog, "CLI version stamp is required")
	}
	if !producer.ExecutableMember || producer.Source == nil || !producer.ToolchainLocal {
		return nil, e.New(e.CodeEngineCapability, "CLI artifact tests require a source-built executable and local container toolchain")
	}
	if producer.Component != component {
		return nil, e.New(e.CodeEngineCapability, "output %q is built from %q, not %q", output, producer.Component, component)
	}
	return &CLIArtifactTestInputs{
		Output: selected.Name, BuildDigest: selected.BuildDigest, Platform: selected.Platform,
		Repo: producer.Source.Repository, Commit: producer.Source.Commit, TreeHash: producer.Source.Tree,
		ToolchainImage: producer.ToolchainImage, ExpectedVersion: version,
	}, nil
}
