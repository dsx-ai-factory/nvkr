// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package validation

import (
	"maps"
	"slices"
	"strings"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/lifecycle"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/provenance"
	"github.com/google/go-containerregistry/pkg/name"
)

// v1Component is the one component a v1 registration declares (ADR-24 §1).
const v1Component = "nvkectl"

// cliComponents are the NVKE CLI producers a v1 registration may bind.
var cliComponents = []string{"nvkectl", "nvkectl-local-site", "nvkectl-module-tags", "nvkectl-native-site"}

// selectedInput is one role's output and producer in a planned or completed
// Run's provenance description, for the suite's one platform: the output's
// own native build, or an image index's child for that platform.
type selectedInput struct {
	output      provenance.Output
	buildDigest string // the selected native build
	subject     string // the native build's digest: an image's manifest
	producer    provenance.Producer
	version     string
}

// inputUse says which facts a role must supply: the test origin needs a
// source revision and the execution image a pinned toolchain image.
type inputUse struct {
	v1, testOrigin, image bool
}

// selectInputs selects every input role of a suite on the one platform the
// suite's declared platforms and every role's output share. A suite runs in
// one container, so its inputs share a platform; an image index offers one
// child for each platform it is built for.
func selectInputs(d provenance.Description, suite PreparedSuite) (string, map[string]selectedInput, error) {
	roles := slices.Sorted(maps.Keys(suite.Inputs))
	outputs := make(map[string]provenance.Output, len(roles))
	candidates := make(map[string][]string, len(roles))
	for _, role := range roles {
		out, err := findOutput(d, suite.Inputs[role])
		if err != nil {
			return "", nil, keepCode(err, "suite %q input %q", suite.ID, role)
		}
		if candidates[role], err = outputPlatforms(out); err != nil {
			return "", nil, keepCode(err, "suite %q input %q", suite.ID, role)
		}
		outputs[role] = out
	}
	platform, err := suitePlatform(suite.ID, suite.Requires.Platforms, candidates)
	if err != nil {
		return "", nil, err
	}
	selected := make(map[string]selectedInput, len(roles))
	for _, role := range roles {
		chosen, err := selectProducer(outputs[role], platform, suite.Inputs[role], suite.use(role))
		if err != nil {
			return "", nil, keepCode(err, "suite %q input %q", suite.ID, role)
		}
		selected[role] = chosen
	}
	return platform, selected, nil
}

// findOutput requires exactly one described output named by the input, of its format.
func findOutput(d provenance.Description, input RegistrationInput) (provenance.Output, error) {
	var outputs []provenance.Output
	for _, out := range d.Outputs {
		if out.Name == input.Output {
			outputs = append(outputs, out)
		}
	}
	switch {
	case len(outputs) == 0:
		return provenance.Output{}, e.New(e.CodeProvenanceMissing, "no provenance for output %q", input.Output)
	case len(outputs) > 1:
		return provenance.Output{}, e.New(e.CodeAmbiguous, "provenance describes output %q more than once", input.Output)
	case outputs[0].Format != input.Format:
		return provenance.Output{}, e.New(e.CodeEngineCapability, "output %q is %q, not %q", input.Output, outputs[0].Format, input.Format)
	}
	return outputs[0], nil
}

// outputPlatforms returns the platforms an output supplies: its own, or one for
// each child of an image index. Binding selects no child of an executable index.
func outputPlatforms(out provenance.Output) ([]string, error) {
	if len(out.Children) == 0 && out.Platform != "" {
		return []string{out.Platform}, nil
	}
	if out.Format != lifecycle.OutputOCI || len(out.Children) == 0 {
		return nil, e.New(e.CodeEngineCapability, "output %q is a multi-platform index; bind a Run that builds it for one platform", out.Name)
	}
	platforms := make([]string, 0, len(out.Children))
	for _, child := range out.Children {
		platforms = append(platforms, child.Platform)
	}
	return platforms, nil
}

// suitePlatform returns the one platform the declared platforms and every
// role's candidates share.
func suitePlatform(suite string, declared []string, candidates map[string][]string) (string, error) {
	shared := slices.Clone(declared)
	for _, role := range slices.Sorted(maps.Keys(candidates)) {
		built := slices.Sorted(slices.Values(candidates[role]))
		shared = slices.DeleteFunc(shared, func(platform string) bool { return !slices.Contains(built, platform) })
		if len(shared) == 0 {
			return "", e.New(e.CodeEngineCapability, "suite %q input %q is built for %s, so its inputs share no declared platform",
				suite, role, strings.Join(built, ", "))
		}
	}
	if len(shared) != 1 {
		return "", e.New(e.CodeEngineCapability, "suite %q inputs are all built for %s, so they do not choose one platform",
			suite, strings.Join(shared, " and "))
	}
	return shared[0], nil
}

// selectProducer selects the output's native build for platform and its one
// producer of the declared component. Under v1 (ADR-24 §1) the output is a
// standalone executable of an NVKE CLI component, built from source with a
// pinned toolchain image, whose NVKECTL_VERSION or legacy NKECTL_VERSION stamp
// is its version. Under v2 the role's versionStamp names the version, and only
// the facts its use needs are required. Members are checked at binding.
func selectProducer(out provenance.Output, platform string, input RegistrationInput, use inputUse) (selectedInput, error) {
	chosen := selectedInput{output: out, buildDigest: out.BuildDigest, subject: out.Digest}
	natives := out.Producers
	if len(out.Children) != 0 {
		children := 0
		for _, child := range out.Children {
			if child.Platform == platform {
				children++
				natives, chosen.buildDigest, chosen.subject = child.Producers, child.BuildDigest, child.Subject
			}
		}
		if children != 1 {
			return selectedInput{}, e.New(e.CodeAmbiguous, "image index %q describes %d %s children", input.Output, children, platform)
		}
	}
	var producers []provenance.Producer
	for _, p := range natives {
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
		case len(natives) != 1:
			return selectedInput{}, e.New(e.CodeEngineCapability, "output %q is not a standalone executable: it has %d producers", input.Output, len(natives))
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
	// The staged archive names an image by its version tag.
	if out.Format == lifecycle.OutputOCI {
		if _, err := name.NewTag(imageArchiveName(input.Output, version), name.StrictValidation); err != nil {
			return selectedInput{}, e.New(e.CodeEngineCapability, "output %q %s stamp %q is not a valid image tag", input.Output, *input.VersionStamp, version)
		}
	}
	chosen.producer, chosen.version = p, version
	return chosen, nil
}

// imageArchiveName is the tag an image input's archive names it with. The
// .invalid domain never resolves, so a node that imports the archive cannot
// pull another image under this name.
func imageArchiveName(output, version string) string {
	return "nvkr.invalid/" + output + ":" + version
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
