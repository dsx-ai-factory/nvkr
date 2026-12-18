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
// Run's provenance description, with its version.
type selectedInput struct {
	output   provenance.Output
	producer provenance.Producer
	version  string
}

// inputUse says which facts a role must supply: the test origin needs a
// source revision and the execution image a pinned toolchain image.
type inputUse struct {
	v1, testOrigin, image bool
}

// selectInput selects one role's output on a declared platform and its one
// producer of the declared component. Under v1 (ADR-24 §1) the output is a
// standalone executable of an NVKE CLI component, built from source with a
// pinned toolchain image, whose NVKECTL_VERSION or legacy NKECTL_VERSION stamp
// is its version. Under v2 the role's versionStamp names the version, and only
// the facts its use needs are required. Members are checked at binding, after
// observation.
func selectInput(d provenance.Description, platforms []string, input RegistrationInput, use inputUse) (selectedInput, error) {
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
	}
	p := producers[0]
	if use.v1 {
		switch {
		case len(out.Producers) != 1:
			return selectedInput{}, e.New(e.CodeEngineCapability, "output %q is not a standalone executable: it has %d producers", input.Output, len(out.Producers))
		case !slices.Contains(cliComponents, p.Component):
			return selectedInput{}, e.New(e.CodeEngineCapability, "output %q is built from %q, not an NVKE CLI component", input.Output, p.Component)
		}
		use.testOrigin, use.image = true, true
	}
	switch {
	case use.testOrigin && p.Source == nil && (use.v1 || p.AcquisitionDigest != ""):
		// v1 binds one standalone CLI, whose missing revision means it was
		// acquired; a historical record keeps no acquisition fact to say so.
		return selectedInput{}, e.New(e.CodeEngineCapability, "output %q requires a source build of %q", input.Output, p.Component)
	case use.testOrigin && p.Source == nil:
		return selectedInput{}, e.New(e.CodeProvenanceMissing, "output %q has no source revision for %q", input.Output, p.Component)
	case use.image && p.ToolchainImage == "":
		return selectedInput{}, e.New(e.CodeEngineCapability, "output %q requires a pinned toolchain image", input.Output)
	}
	version, err := inputVersion(p, input, use.v1)
	if err != nil {
		return selectedInput{}, err
	}
	return selectedInput{output: out, producer: p, version: version}, nil
}

// inputVersion is the v1 CLI version, or under v2 the value of the role's
// versionStamp, if it names one. An absent or blank named stamp is missing.
func inputVersion(p provenance.Producer, input RegistrationInput, v1 bool) (string, error) {
	if v1 {
		return cliVersion(p)
	}
	if input.VersionStamp == nil {
		return "", nil
	}
	value, err := p.Stamp(*input.VersionStamp)
	if err == nil && strings.TrimSpace(value) == "" {
		err = e.New(e.CodeProvenanceMissing, "blank stamp %q for %q", *input.VersionStamp, p.Component)
	}
	if err != nil {
		return "", keepCode(err, "output %q", input.Output)
	}
	return value, nil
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

// stagedMember returns the name and digest of the member a role stages. v1
// stages the member named by the component. v2 stages the role's named member,
// or the producer's only member when the role names none.
func stagedMember(p provenance.Producer, input RegistrationInput, v1 bool) (string, string, error) {
	name := "" // the producer's only member
	if input.Member != nil {
		name = *input.Member
	}
	if v1 {
		name = p.Component
	}
	member, err := p.Member(name)
	if err != nil {
		return "", "", keepCode(err, "output %q", input.Output)
	}
	return member.Name, member.Digest, nil
}
