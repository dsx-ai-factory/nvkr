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
// admits. Remove when validation consumes test inputs (ADR-36 follow-up 1).
const ArtifactTestComponent = "nvkectl"

// CLIArtifactTestInputs temporarily preserves the validator catalog's field
// names. Remove this alias and its selector when validation consumes test
// inputs (ADR-36 follow-up 1).
type CLIArtifactTestInputs = struct {
	Output          string
	BuildDigest     string
	Platform        string
	Repo            string
	Commit          string
	TreeHash        string
	ToolchainImage  string
	ExpectedVersion string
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
	switch {
	case !producer.ExecutableMember:
		return nil, e.New(e.CodeEngineCapability, "CLI output %q lacks an executable member", output)
	case producer.Source == nil:
		return nil, e.New(e.CodeEngineCapability, "CLI output %q requires a source build", output)
	case !producer.ToolchainLocal:
		return nil, e.New(e.CodeEngineCapability, "CLI output %q requires a toolchain image admitted for local use", output)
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
