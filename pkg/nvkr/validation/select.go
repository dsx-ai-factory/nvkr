// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package validation

import (
	"slices"
	"strings"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/provenance"
)

// v1Component is the one component a v1 registration declares (ADR-24 §1).
const v1Component = "nvkectl"

// cliComponents are the NVKE CLI producers a v1 registration may bind.
var cliComponents = []string{"nvkectl", "nvkectl-local-site", "nvkectl-module-tags", "nvkectl-native-site"}

// selectedInput is one role's output and producer in a planned or completed
// Run's provenance description, with the version the v1 rules derive.
type selectedInput struct {
	output   provenance.Output
	producer provenance.Producer
	version  string
}

// selectInput applies the v1 registration rules (ADR-24 §1) to one role: one
// standalone single-platform executable output on a declared platform, with
// one producer of the declared NVKE CLI component, built from source with a
// pinned toolchain image, whose NVKECTL_VERSION or legacy NKECTL_VERSION stamp
// is its version. Members are checked at binding, after observation.
func selectInput(d provenance.Description, platforms []string, input RegistrationInput) (selectedInput, error) {
	var outputs []provenance.Output
	for _, out := range d.Outputs {
		if out.Name == input.Output {
			outputs = append(outputs, out)
		}
	}
	switch {
	case len(outputs) == 0:
		return selectedInput{}, e.New(e.CodeProvenanceMissing, "no provenance for output %q", input.Output)
	case len(outputs) > 1:
		return selectedInput{}, e.New(e.CodeAmbiguous, "provenance describes output %q more than once", input.Output)
	}
	out := outputs[0]
	switch {
	case out.Format != input.Format:
		return selectedInput{}, e.New(e.CodeEngineCapability, "output %q is %q, not %q", input.Output, out.Format, input.Format)
	case len(out.Children) != 0 || out.Platform == "":
		return selectedInput{}, e.New(e.CodeEngineCapability, "output %q is a multi-platform index; bind a Run that builds it for one platform", input.Output)
	case !slices.Contains(platforms, out.Platform):
		return selectedInput{}, e.New(e.CodeEngineCapability, "output %q platform %q is not a declared platform", input.Output, out.Platform)
	}
	var producers []provenance.Producer
	for _, p := range out.Producers {
		if p.Component == input.Component {
			producers = append(producers, p)
		}
	}
	switch {
	case len(producers) == 0:
		return selectedInput{}, e.New(e.CodeProvenanceMissing, "output %q has no provenance for component %q", input.Output, input.Component)
	case len(producers) > 1:
		return selectedInput{}, e.New(e.CodeAmbiguous, "output %q describes component %q more than once", input.Output, input.Component)
	case len(out.Producers) != 1:
		return selectedInput{}, e.New(e.CodeEngineCapability, "output %q is not a standalone executable: it has %d producers", input.Output, len(out.Producers))
	}
	p := producers[0]
	switch {
	case !slices.Contains(cliComponents, p.Component):
		return selectedInput{}, e.New(e.CodeEngineCapability, "output %q is built from %q, not an NVKE CLI component", input.Output, p.Component)
	case p.Source == nil && p.AcquisitionDigest != "":
		return selectedInput{}, e.New(e.CodeEngineCapability, "output %q requires a source build", input.Output)
	case p.Source == nil:
		return selectedInput{}, e.New(e.CodeProvenanceMissing, "output %q has no source revision for %q", input.Output, p.Component)
	case p.ToolchainImage == "":
		return selectedInput{}, e.New(e.CodeEngineCapability, "output %q requires a pinned toolchain image", input.Output)
	}
	version, err := cliVersion(p)
	if err != nil {
		return selectedInput{}, err
	}
	return selectedInput{output: out, producer: p, version: version}, nil
}

// cliVersion is NVKECTL_VERSION or its legacy alias NKECTL_VERSION. Both may be
// present only with equal values; an empty value or neither is refused.
func cliVersion(p provenance.Producer) (string, error) {
	version := ""
	for _, key := range []string{"NVKECTL_VERSION", "NKECTL_VERSION"} {
		value, present := p.VersionStamps[key]
		if !present {
			continue
		}
		if strings.TrimSpace(value) == "" || (version != "" && version != value) {
			return "", e.New(e.CodeInvalidCatalog, "CLI version stamps of %q are empty or conflicting", p.Component)
		}
		version = value
	}
	if version == "" {
		return "", e.New(e.CodeInvalidCatalog, "CLI version stamp of %q is required", p.Component)
	}
	return version, nil
}

// executableMember returns the digest of the member a v1 role stages: the one
// its producer attributes under the component's name.
func executableMember(p provenance.Producer, output string) (string, error) {
	for _, member := range p.Members {
		if member.Name == p.Component {
			return member.Digest, nil
		}
	}
	return "", e.New(e.CodeProvenanceMissing, "output %q has no attributed member %q", output, p.Component)
}
