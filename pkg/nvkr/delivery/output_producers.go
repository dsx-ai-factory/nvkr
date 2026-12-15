// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package delivery

import (
	"cmp"
	"slices"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/safetext"
)

// OutputProducersAPIVersion versions the OutputProducers record.
const OutputProducersAPIVersion = "nvkr.dev/output-producers/v1"

// OutputProducers records how each build of each output was produced from
// each of its components: the facts a consumer such as a validator binding
// may derive from an output's producer without reading a build Plan. Factory
// derives it from a Plan. It authenticates neither an output's bytes nor its
// membership in a Run or release; the holder of those bytes does.
type OutputProducers struct {
	APIVersion string           `json:"apiVersion"`
	Producers  []OutputProducer `json:"producers"`
}

// OutputProducer describes one component of one build of an output.
type OutputProducer struct {
	Output      string `json:"output"`
	Component   string `json:"component"`
	Format      string `json:"format"`
	Platform    string `json:"platform"`
	BuildDigest string `json:"buildDigest"`
	// Source is the exact source a source-built component was built from, and
	// is absent otherwise.
	Source *ProducerSource `json:"source,omitempty"`
	// Toolchain is the pinned container toolchain of the component's one
	// hermetic build, and is absent when it has none.
	Toolchain *ProducerToolchain `json:"toolchain,omitempty"`
	// VersionStamps are the component's rendered build stamps by name.
	VersionStamps map[string]string `json:"versionStamps,omitempty"`
	// ExecutableMember reports, for an executable output, that its bundle
	// packages exactly one member named for the component with an executable
	// mode.
	ExecutableMember bool `json:"executableMember,omitempty"`
}

// ProducerSource is the exact source of a source-built component.
type ProducerSource struct {
	Repository string `json:"repository"`
	Commit     string `json:"commit"`
	Tree       string `json:"tree"`
}

// ProducerToolchain is a component's pinned build toolchain image. Local
// reports whether the producing environment admits it for local use, and
// LocalRefusal gives the access rule's reason when it does not; the record
// describes and never refuses, so only a consumer that launches the image
// requires admission. An absent Local reads as not admitted.
type ProducerToolchain struct {
	Image        string `json:"image"`
	Local        bool   `json:"local,omitempty"`
	LocalRefusal string `json:"localRefusal,omitempty"`
}

// Validate requires a well-formed record: its version, the identifying fields
// of every entry as bounded safe text, and each output, component and build at
// most once. It does not judge whether any fact is acceptable for a use.
func (r OutputProducers) Validate() error {
	if r.APIVersion != OutputProducersAPIVersion {
		return e.New(e.CodeVerifyFailed, "output producer record requires apiVersion %s", OutputProducersAPIVersion)
	}
	seen := make(map[[3]string]bool, len(r.Producers))
	for _, p := range r.Producers {
		for _, value := range []string{p.Output, p.Component, p.Format, p.Platform} {
			if !safetext.Valid(value, 4096, false) {
				return e.New(e.CodeVerifyFailed, "output producer record has an invalid output, component, format or platform")
			}
		}
		if !canonical.IsDigest(p.BuildDigest) {
			return e.New(e.CodeVerifyFailed, "output producer %q component %q has an invalid build digest", p.Output, p.Component)
		}
		if p.Source != nil && (p.Source.Repository == "" || p.Source.Commit == "") {
			return e.New(e.CodeVerifyFailed, "output producer %q component %q has an incomplete source", p.Output, p.Component)
		}
		if p.Toolchain != nil && (p.Toolchain.Image == "" || p.Toolchain.Local == (p.Toolchain.LocalRefusal != "")) {
			return e.New(e.CodeVerifyFailed, "output producer %q component %q has an empty toolchain or a local admission without exactly one of admitted and its refusal", p.Output, p.Component)
		}
		key := [3]string{p.Output, p.Component, p.BuildDigest}
		if seen[key] {
			return e.New(e.CodeVerifyFailed, "output producer %q component %q is recorded twice for one build", p.Output, p.Component)
		}
		seen[key] = true
	}
	return nil
}

// Lookup returns the entries for one output and component, one per build, in
// record order.
func (r OutputProducers) Lookup(output, component string) []OutputProducer {
	var found []OutputProducer
	for _, p := range r.Producers {
		if p.Output == output && p.Component == component {
			found = append(found, p.clone())
		}
	}
	return found
}

// Sort orders entries by output, component and build digest, the canonical order.
func (r *OutputProducers) Sort() {
	slices.SortFunc(r.Producers, func(a, b OutputProducer) int {
		return cmp.Or(cmp.Compare(a.Output, b.Output), cmp.Compare(a.Component, b.Component), cmp.Compare(a.BuildDigest, b.BuildDigest))
	})
}

// clone returns an entry that shares no maps or pointers with the record.
func (p OutputProducer) clone() OutputProducer {
	if p.Source != nil {
		source := *p.Source
		p.Source = &source
	}
	if p.Toolchain != nil {
		toolchain := *p.Toolchain
		p.Toolchain = &toolchain
	}
	if p.VersionStamps != nil {
		stamps := make(map[string]string, len(p.VersionStamps))
		for k, v := range p.VersionStamps {
			stamps[k] = v
		}
		p.VersionStamps = stamps
	}
	return p
}
