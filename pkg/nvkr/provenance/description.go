// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package provenance

import (
	"cmp"
	"regexp"
	"slices"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/target"
)

const (
	DescriptionSchemaVersion = "nvkr.dev/provenance-description/v1"
	MaxDescriptionBytes      = 20 << 20
)

// Description describes one local Run, never a receipt or permission to run a
// tool. A preview has neither a content subject nor any observations.
type Description struct {
	SchemaVersion  string   `json:"schemaVersion"`
	Attempt        string   `json:"attempt"`
	PlanDigest     string   `json:"planDigest"`
	ContentSubject string   `json:"contentSubject,omitempty"`
	Outputs        []Output `json:"outputs"`
}

// Output describes one native build or an index of native children.
type Output struct {
	Name        string     `json:"name"`
	Format      string     `json:"format"`
	BuildDigest string     `json:"buildDigest"`
	Digest      string     `json:"digest,omitempty"`
	Platform    string     `json:"platform,omitempty"`
	Producers   []Producer `json:"producers,omitempty"`
	Children    []Child    `json:"children,omitempty"`
}

type Child struct {
	Platform    string     `json:"platform"`
	BuildDigest string     `json:"buildDigest"`
	Subject     string     `json:"subject,omitempty"`
	Producers   []Producer `json:"producers"`
}

// Missing source does not imply acquisition. In particular an old index may
// have lost the revision but retained some named stamps.
type Producer struct {
	Component         string            `json:"component"`
	Source            *Revision         `json:"source,omitempty"`
	SourceTag         string            `json:"sourceTag,omitempty"`
	AcquisitionDigest string            `json:"acquisitionDigest,omitempty"`
	VersionStamps     map[string]string `json:"versionStamps,omitempty"`
	ToolchainImage    string            `json:"toolchainImage,omitempty"`
	ToolchainBuild    string            `json:"toolchainBuild,omitempty"`
	ToolDigest        string            `json:"toolDigest,omitempty"`
	Materials         map[string]string `json:"materials,omitempty"` // input name to selected producer in the same native build
	Members           []Member          `json:"members,omitempty"`
	SBOMs             []SBOM            `json:"sboms,omitempty"`
}

type Revision struct {
	Repository string `json:"repository"`
	Commit     string `json:"commit"`
	Tree       string `json:"tree"`
}

type Member struct {
	Name   string `json:"name"`
	Digest string `json:"digest"`
}

type SBOM struct {
	Stage   string `json:"stage"`
	Subject string `json:"subject"`
	Digest  string `json:"digest"`
}

// DecodeDescription accepts only exact, bounded canonical local descriptions.
// Decoding a detached document never opens a Run.
func DecodeDescription(raw []byte) (Description, error) {
	if len(raw) == 0 || len(raw) > MaxDescriptionBytes {
		return Description{}, e.New(e.CodeVerifyFailed, "provenance description has %d bytes; expected 1 to %d", len(raw), MaxDescriptionBytes)
	}
	var d Description
	if err := canonical.UnmarshalExact(raw, &d); err != nil {
		return Description{}, e.Wrap(e.CodeVerifyFailed, err, "decoding provenance description")
	}
	if err := d.validate(); err != nil {
		return Description{}, err
	}
	return d, nil
}

func (d Description) Marshal() ([]byte, error) {
	if err := d.validate(); err != nil {
		return nil, err
	}
	raw, err := canonical.Marshal(d)
	if err != nil {
		return nil, err
	}
	if len(raw) > MaxDescriptionBytes {
		return nil, e.New(e.CodeVerifyFailed, "provenance description has %d bytes; limit is %d", len(raw), MaxDescriptionBytes)
	}
	return raw, nil
}

func (d Description) validate() error {
	complete := d.ContentSubject != ""
	if d.SchemaVersion != DescriptionSchemaVersion || d.Attempt == "" || !canonical.IsDigest(d.PlanDigest) ||
		(complete && !canonical.IsDigest(d.ContentSubject)) || len(d.Outputs) == 0 {
		return e.New(e.CodeVerifyFailed, "invalid provenance description header or empty output set")
	}
	previous := ""
	for _, out := range d.Outputs {
		if out.Name <= previous || out.Format == "" || !canonical.IsDigest(out.BuildDigest) ||
			!observationDigest(out.Digest, complete) {
			return e.New(e.CodeVerifyFailed, "invalid or unordered provenance output %q", out.Name)
		}
		previous = out.Name
		if err := out.validate(complete); err != nil {
			return err
		}
	}
	return nil
}

func observationDigest(value string, complete bool) bool {
	if complete {
		return canonical.IsDigest(value)
	}
	return value == ""
}

func (out Output) validate(complete bool) error {
	if len(out.Children) == 0 {
		validate := target.ValidatePlatform
		switch out.Format {
		case "executable":
			validate = target.ValidateExecutablePlatform
		case "oci", "helm-oci", "apt-repository", "disk-image", "debian-package", "bundle-oci":
		default:
			return e.New(e.CodeVerifyFailed, "unknown provenance format %q", out.Format)
		}
		if err := validate(out.Platform); err != nil {
			return e.Wrap(e.CodeVerifyFailed, err, "invalid native provenance platform")
		}
		if out.Format == "bundle-oci" && len(out.Producers) == 0 {
			return nil // Derived bundles have no ordinary producers.
		}
		return validateProducers(out.Producers, complete)
	}
	if out.Platform != "" || len(out.Producers) != 0 || (out.Format != "oci" && out.Format != "executable") {
		return e.New(e.CodeVerifyFailed, "mixed native and index provenance for %q", out.Name)
	}
	previous := ""
	for i, child := range out.Children {
		if child.Platform <= previous || target.ValidatePlatform(child.Platform) != nil ||
			!canonical.IsDigest(child.BuildDigest) || !observationDigest(child.Subject, complete) {
			return e.New(e.CodeVerifyFailed, "invalid or unordered child for %q", out.Name)
		}
		// Each native child of an index has its own manifest.
		if complete && slices.ContainsFunc(out.Children[:i], func(c Child) bool { return c.Subject == child.Subject }) {
			return e.New(e.CodeVerifyFailed, "children of %q repeat subject %s", out.Name, child.Subject)
		}
		previous = child.Platform
		if err := validateProducers(child.Producers, complete); err != nil {
			return err
		}
		// Every index child builds the same components; only their facts may differ.
		if !slices.EqualFunc(child.Producers, out.Children[0].Producers, func(a, b Producer) bool { return a.Component == b.Component }) {
			return e.New(e.CodeVerifyFailed, "children of %q select different components", out.Name)
		}
	}
	return nil
}

var (
	gitObjectID = regexp.MustCompile(`^[0-9a-f]{40}$`)
	// A toolchain image is a digest-pinned reference or, for native Go and
	// Darwin Packer, a bare local semantic digest (catalog.Component.ToolchainImage).
	pinnedToolchainImage = regexp.MustCompile(`^(?:[^@\s]+@)?sha256:[0-9a-f]{64}$`)
)

func validateProducers(producers []Producer, complete bool) error {
	if len(producers) == 0 {
		return e.New(e.CodeVerifyFailed, "missing provenance producers")
	}
	previous := ""
	for _, p := range producers {
		if p.Component <= previous || p.SourceTag != "" && p.Source == nil ||
			p.AcquisitionDigest != "" && (p.Source != nil || !canonical.IsDigest(p.AcquisitionDigest)) ||
			p.ToolchainBuild != "" && (p.ToolchainImage != "" || !canonical.IsDigest(p.ToolchainBuild)) ||
			p.ToolchainImage != "" && !pinnedToolchainImage.MatchString(p.ToolchainImage) {
			return e.New(e.CodeVerifyFailed, "invalid or unordered producer %q", p.Component)
		}
		previous = p.Component
		if s := p.Source; s != nil && (s.Repository == "" || !gitObjectID.MatchString(s.Commit) || !gitObjectID.MatchString(s.Tree)) {
			return e.New(e.CodeVerifyFailed, "incomplete source revision for %q", p.Component)
		}
		if _, ok := p.VersionStamps[""]; ok {
			return e.New(e.CodeVerifyFailed, "unnamed stamp for %q", p.Component)
		}
		if p.ToolDigest != "" && !canonical.IsDigest(p.ToolDigest) {
			return e.New(e.CodeVerifyFailed, "invalid tool digest for %q", p.Component)
		}
		if !complete && (len(p.Members) != 0 || len(p.SBOMs) != 0) {
			return e.New(e.CodeVerifyFailed, "misplaced provenance facts for %q", p.Component)
		}
		name := ""
		for _, m := range p.Members {
			if m.Name <= name || !canonical.IsDigest(m.Digest) {
				return e.New(e.CodeVerifyFailed, "invalid or unordered member for %q", p.Component)
			}
			name = m.Name
		}
		stage := ""
		// The packaging stage describes the package, never one producer.
		for _, doc := range p.SBOMs {
			if doc.Stage <= stage || doc.Stage == "packaging" || !canonical.IsDigest(doc.Digest) || !canonical.IsDigest(doc.Subject) {
				return e.New(e.CodeVerifyFailed, "invalid or unordered SBOM reference for %q", p.Component)
			}
			stage = doc.Stage
		}
	}
	for _, p := range producers {
		for input, component := range p.Materials {
			if input == "" || component == p.Component || !hasProducer(producers, component) {
				return e.New(e.CodeVerifyFailed, "invalid material binding for %q", p.Component)
			}
		}
	}
	return nil
}

func hasProducer(producers []Producer, component string) bool {
	_, found := slices.BinarySearchFunc(producers, component, func(p Producer, name string) int {
		return cmp.Compare(p.Component, name)
	})
	return found
}

func (p Producer) Revision() (Revision, error) {
	if p.Source == nil {
		return Revision{}, e.New(e.CodeProvenanceMissing, "no source revision for %q", p.Component)
	}
	return *p.Source, nil
}

func (p Producer) Stamp(name string) (string, error) {
	value, ok := p.VersionStamps[name]
	if !ok {
		return "", e.New(e.CodeProvenanceMissing, "no stamp %q for %q", name, p.Component)
	}
	return value, nil
}

// Member accepts an omitted name only when there is exactly one member.
func (p Producer) Member(name string) (Member, error) {
	if name == "" && len(p.Members) > 1 {
		return Member{}, e.New(e.CodeAmbiguous, "multiple members for %q", p.Component)
	}
	for _, m := range p.Members {
		if name == "" || m.Name == name {
			return m, nil
		}
	}
	return Member{}, e.New(e.CodeProvenanceMissing, "no member %q for %q", name, p.Component)
}
