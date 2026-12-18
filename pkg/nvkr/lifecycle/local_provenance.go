// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"bytes"
	"maps"
	"slices"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/provenance"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/testinput"
)

// PreviewProvenance describes native selections before a build. It has no
// observations, cannot supply bytes and must not be used to enrich an old Run.
func (prepared *PreparedRun) PreviewProvenance() (provenance.Description, error) {
	if prepared == nil || prepared.run == nil || prepared.plan == nil {
		return provenance.Description{}, e.New(e.CodeUsage, "provenance preview requires a prepared Run")
	}
	outputs, _, err := plannedProducers(prepared.plan, prepared.run)
	if err != nil {
		return provenance.Description{}, err
	}
	d := provenance.Description{SchemaVersion: provenance.DescriptionSchemaVersion, Attempt: prepared.run.Attempt,
		PlanDigest: prepared.run.PlanDigest, Outputs: outputs}
	if _, err := d.Marshal(); err != nil {
		return provenance.Description{}, err
	}
	return d, nil
}

// RecordedPreview describes, before a build, what binding will read from the
// completed Run. A local Run still stores the historical test input record,
// which keeps a toolchain image only for a hermetic OCI build, attributes an
// executable member only where the package holds one, and gives an index's
// children only the facts they all share. This is that record adapted as
// adaptRunProvenance adapts a stored one, with the preview's native children.
// Its members name what the Run will attribute, without the digests only the
// build observes, so it is not a valid description and must not be marshaled.
func (prepared *PreparedRun) RecordedPreview() (provenance.Description, error) {
	if prepared == nil || prepared.run == nil || prepared.plan == nil {
		return provenance.Description{}, e.New(e.CodeUsage, "provenance preview requires a prepared Run")
	}
	outputs, record, err := plannedProducers(prepared.plan, prepared.run)
	if err != nil {
		return provenance.Description{}, err
	}
	return recordedOutputs(provenance.Description{SchemaVersion: provenance.DescriptionSchemaVersion,
		Attempt: prepared.run.Attempt, PlanDigest: prepared.run.PlanDigest}, outputs, record)
}

// recordedOutputs adds the planned record's outputs to d, each index with the
// native children of the same planned output.
func recordedOutputs(d provenance.Description, native []provenance.Output, record testinput.Record) (provenance.Description, error) {
	if len(native) != len(record.Outputs) {
		return provenance.Description{}, e.New(e.CodeInternal, "planned producers and test inputs differ")
	}
	for i, old := range record.Outputs {
		out := recordedOutput(old)
		if native[i].Name != old.Name || native[i].BuildDigest != old.BuildDigest {
			return provenance.Description{}, e.New(e.CodeInternal, "planned producers and test inputs differ for %q", old.Name)
		}
		if old.MultiPlatform {
			for _, child := range native[i].Children {
				out.Children = append(out.Children, provenance.Child{Platform: child.Platform, BuildDigest: child.BuildDigest, Producers: out.Producers})
			}
			out.Producers = nil
		}
		d.Outputs = append(d.Outputs, out)
	}
	return d, nil
}

// recordedOutput is one historical record row as provenance, which is all a
// Run of that format can describe of its producers.
func recordedOutput(old testinput.Output) provenance.Output {
	out := provenance.Output{Name: old.Name, Format: old.Format, Platform: old.Platform, BuildDigest: old.BuildDigest, Digest: old.Digest}
	for _, row := range old.Producers {
		p := provenance.Producer{Component: row.Component, ToolchainImage: row.ToolchainImage, VersionStamps: row.VersionStamps}
		if row.Source != nil {
			p.Source = (*provenance.Revision)(row.Source)
		}
		if row.ExecutableMember {
			p.Members = []provenance.Member{{Name: row.Component, Digest: row.SubjectDigest}}
		}
		out.Producers = append(out.Producers, p)
	}
	return out
}

// Compare every held producer stage with the same resolved facts used to
// recompute the sibling. Packaging describes the package, not its producers.
// Standalone SBOM bindings have no platform key; index bindings always do.
func checkProducerSources(outputs []provenance.Output, evidence []delivery.PublicationEvidence) error {
	if len(evidence) == 0 {
		return nil
	}
	type key struct{ output, platform, component string }
	selected := make(map[key]*provenance.Producer)
	for _, out := range outputs {
		for i := range out.Producers {
			p := &out.Producers[i]
			selected[key{out.Name, "", p.Component}] = p
		}
		for _, child := range out.Children {
			for i := range child.Producers {
				p := &child.Producers[i]
				selected[key{out.Name, child.Platform, p.Component}] = p
			}
		}
	}
	for _, doc := range evidence {
		b := doc.Binding
		if b.Stage == "packaging" {
			continue
		}
		for _, name := range b.Outputs {
			p := selected[key{name, b.Platform, b.Component}]
			if p == nil || !matchesProducerSource(p, doc.Source) {
				return e.New(e.CodeVerifyFailed, "SBOM source differs from producer %q for %q on %q", b.Component, name, b.Platform)
			}
		}
	}
	return nil
}

func matchesProducerSource(p *provenance.Producer, source *delivery.PublicationSource) bool {
	if source == nil || p.Source == nil {
		return source == nil && p.Source == nil
	}
	// Older SBOMs predate nvkr:tag. A missing label supplies no tag; a
	// recorded label must agree even when the revision matches.
	return source.Repo == p.Source.Repository && source.Commit == p.Source.Commit &&
		source.TreeHash == p.Source.Tree && (source.Tag == "" || source.Tag == p.SourceTag)
}

// Only the checked historical projection supplies producer facts. The held
// outputs supply exact child identities, never child revisions or members.
func adaptRunProvenance(version string, recomputed, stored []byte, held []delivery.PublicationOutput) ([]byte, error) {
	switch version {
	case RunSchemaVersion, CompositeRunSchemaVersion, BootRunSchemaVersion:
	default:
		return nil, e.New(e.CodeVerifyFailed, "unsupported Run schema for legacy provenance")
	}
	if stored != nil && !bytes.Equal(stored, recomputed) {
		return nil, e.New(e.CodePipelineDrift, "stored test inputs differ from the replayed local Run")
	}
	if len(recomputed) > provenance.MaxDescriptionBytes {
		return nil, e.New(e.CodeVerifyFailed, "replayed test inputs have %d bytes; limit is %d", len(recomputed), provenance.MaxDescriptionBytes)
	}
	record, err := testinput.Decode(recomputed)
	if err != nil {
		return nil, err
	}
	if record.Source.ContentSubject == "" {
		return nil, e.New(e.CodeGateUnmet, "provenance requires a completed Run")
	}
	d := provenance.Description{SchemaVersion: provenance.DescriptionSchemaVersion, Attempt: record.Source.Attempt,
		PlanDigest: record.Source.PlanDigest, ContentSubject: record.Source.ContentSubject}
	for _, old := range record.Outputs {
		out := recordedOutput(old)
		if old.MultiPlatform {
			if err := bindLegacyIndex(&out, held); err != nil {
				return nil, err
			}
		}
		d.Outputs = append(d.Outputs, out)
	}
	return d.Marshal()
}

// A legacy index attributes the same intersection to every checked child.
// Never look up a native build by its Build Digest alone.
func bindLegacyIndex(out *provenance.Output, held []delivery.PublicationOutput) error {
	for _, item := range held {
		if item.Name != out.Name {
			continue
		}
		if item.Digest != out.Digest || item.BuildDigest != out.BuildDigest || item.Kind != out.Format {
			return e.New(e.CodeVerifyFailed, "held index differs from %q", out.Name)
		}
		shared := out.Producers
		out.Producers = nil
		switch {
		case item.ImageIndex != nil && item.Kind == OutputOCI:
			for _, child := range item.ImageIndex.Children {
				out.Children = append(out.Children, provenance.Child{Platform: child.Platform, BuildDigest: child.BuildDigest,
					Subject: child.ManifestDigest, Producers: shared})
			}
		case item.ExecutableIndex != nil && item.Kind == OutputExecutable:
			index := item.ExecutableIndex
			for i, child := range index.Description.Children {
				if i >= len(index.Builds) || index.Builds[i].Platform != child.Platform {
					return e.New(e.CodeVerifyFailed, "held executable index %q lacks native build", out.Name)
				}
				out.Children = append(out.Children, provenance.Child{Platform: child.Platform, BuildDigest: index.Builds[i].BuildDigest,
					Subject: child.ManifestDigest, Producers: shared})
			}
		default:
			return e.New(e.CodeVerifyFailed, "missing index binding for %q", out.Name)
		}
		return nil
	}
	return e.New(e.CodeVerifyFailed, "missing held index %q", out.Name)
}

// Provenance returns detached local descriptions, not Release membership or
// permission to use a toolchain. Closing the capture revokes future lookups.
func (owner *LocalDiagnosticArtifacts) Provenance() (provenance.Description, error) {
	if owner == nil || owner.state == nil {
		return provenance.Description{}, e.New(e.CodeGateUnmet, "local artifacts have not been captured")
	}
	state := owner.state
	state.mu.RLock()
	defer state.mu.RUnlock()
	if state.closed || state.capture == nil || state.provenance == "" {
		return provenance.Description{}, e.New(e.CodeGateUnmet, "local artifacts are closed")
	}
	return provenance.DecodeDescription([]byte(state.provenance))
}

// LocalOutput selects producers on the same capture. It does not own a
// separate lifetime or expose the Plan.
type LocalOutput struct {
	state     *localDiagnosticArtifactState
	producers []provenance.Producer
}

// Output requires an exact name and native platform.
func (owner *LocalDiagnosticArtifacts) Output(name, platform string) (LocalOutput, error) {
	d, err := owner.Provenance()
	if err != nil {
		return LocalOutput{}, err
	}
	for _, out := range d.Outputs {
		if out.Name != name {
			continue
		}
		for _, child := range out.Children {
			if child.Platform == platform {
				return LocalOutput{owner.state, child.Producers}, nil
			}
		}
		if out.Platform == platform && platform != "" {
			return LocalOutput{owner.state, out.Producers}, nil
		}
		return LocalOutput{}, e.New(e.CodeEngineCapability, "output %q does not support platform %q", name, platform)
	}
	return LocalOutput{}, e.New(e.CodeProvenanceMissing, "no provenance for output %q", name)
}

func (out LocalOutput) Producer(component string) (provenance.Producer, error) {
	if out.state == nil {
		return provenance.Producer{}, e.New(e.CodeGateUnmet, "no local output selected")
	}
	out.state.mu.RLock()
	defer out.state.mu.RUnlock()
	if out.state.closed || out.state.capture == nil {
		return provenance.Producer{}, e.New(e.CodeGateUnmet, "local artifacts are closed")
	}
	for _, p := range out.producers {
		if p.Component == component {
			if p.Source != nil {
				source := *p.Source
				p.Source = &source
			}
			p.VersionStamps = maps.Clone(p.VersionStamps)
			p.Materials = maps.Clone(p.Materials)
			p.Members = slices.Clone(p.Members)
			p.SBOMs = slices.Clone(p.SBOMs)
			return p, nil
		}
	}
	return provenance.Producer{}, e.New(e.CodeProvenanceMissing, "no provenance for component %q", component)
}
