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
	return source.Repo == p.Source.Repository && source.Commit == p.Source.Commit &&
		source.TreeHash == p.Source.Tree && source.Tag == p.SourceTag
}

// adaptRunProvenance receives only the checked historical projection. In
// particular it cannot recover missing facts from a Plan or a child's SBOM.
func adaptRunProvenance(version string, recomputed, stored []byte) ([]byte, error) {
	switch version {
	case RunSchemaVersion, CompositeRunSchemaVersion, BootRunSchemaVersion:
	default:
		return nil, e.New(e.CodeVerifyFailed, "unsupported Run schema for legacy provenance")
	}
	if stored != nil && !bytes.Equal(stored, recomputed) {
		return nil, e.New(e.CodePipelineDrift, "stored test inputs differ from the replayed local Run")
	}
	if len(recomputed) > provenance.MaxDescriptionBytes {
		return nil, e.New(e.CodeVerifyFailed, "replayed test inputs exceed 20 MiB")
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
		out := provenance.Output{Name: old.Name, Format: old.Format, Platform: old.Platform,
			BuildDigest: old.BuildDigest, Digest: old.Digest}
		for _, row := range old.Producers {
			p := provenance.Producer{Component: row.Component, ToolchainImage: row.ToolchainImage, VersionStamps: row.VersionStamps}
			if row.Source != nil {
				p.Source = (*provenance.Revision)(row.Source)
			}
			if row.ExecutableMember {
				p.Members = []provenance.Member{{Name: row.Component, Digest: row.SubjectDigest}}
			}
			if old.MultiPlatform {
				out.SharedProducers = append(out.SharedProducers, p)
			} else {
				out.Producers = append(out.Producers, p)
			}
		}
		d.Outputs = append(d.Outputs, out)
	}
	return d.Marshal()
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
	if state.closed || state.capture == nil {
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

// Output requires an exact name and native platform. An older index records
// no platforms in its projection: check membership against the held index,
// but never read producer facts from it.
func (owner *LocalDiagnosticArtifacts) Output(name, platform string) (LocalOutput, error) {
	d, err := owner.Provenance()
	if err != nil {
		return LocalOutput{}, err
	}
	for _, out := range d.Outputs {
		if out.Name != name {
			continue
		}
		if len(out.SharedProducers) != 0 {
			held, err := owner.Description()
			if err != nil {
				return LocalOutput{}, err
			}
			for _, item := range held.Outputs {
				if item.Name == name && item.Digest == out.Digest &&
					(item.ImageIndex != nil && slices.Contains(item.ImageIndex.RequiredPlatforms, platform) ||
						item.ExecutableIndex != nil && slices.Contains(item.ExecutableIndex.Description.RequiredPlatforms, platform)) {
					return LocalOutput{owner.state, out.SharedProducers}, nil
				}
			}
		} else if out.Platform == platform && platform != "" {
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
