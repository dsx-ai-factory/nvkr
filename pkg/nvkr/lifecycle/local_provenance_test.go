// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/provenance"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/testinput"
)

func TestLocalProvenanceCapture(t *testing.T) {
	owner, _, dir := localDiagnosticFixture(t)
	path := filepath.Join(dir, testInputsFile)
	d, err := owner.Provenance()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("replay backfilled test inputs: %v", err)
	}
	legacy := []byte(owner.state.testInputs)
	record, err := testinput.Decode(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if d.Attempt != record.Source.Attempt || d.PlanDigest != record.Source.PlanDigest || d.ContentSubject != record.Source.ContentSubject ||
		len(d.Outputs) != 1 || d.Outputs[0].Digest != record.Outputs[0].Digest {
		t.Fatalf("lost Run bindings: %+v", d)
	}
	want, err := d.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	d.Outputs[0].Producers[0].Source.Commit = "edited"
	out, err := owner.Output("cli", "linux/amd64")
	if err != nil {
		t.Fatal(err)
	}
	p, err := out.Producer("kubectl")
	if err != nil {
		t.Fatal(err)
	}
	source, err := p.Revision()
	if err != nil || source.Commit != record.Outputs[0].Producers[0].Source.Commit || p.SourceTag != "" {
		t.Fatalf("legacy source changed: %+v, %v", p, err)
	}
	member, err := p.Member("kubectl")
	if err != nil || member.Digest != record.Outputs[0].Producers[0].SubjectDigest {
		t.Fatalf("member: %+v, %v", member, err)
	}
	p.Members[0].Digest = "edited"
	p.Source.Commit = "edited"
	again, err := out.Producer("kubectl")
	if err != nil || again.Members[0] != member || *again.Source != source {
		t.Fatalf("producer aliases captured facts: %+v, %v", again, err)
	}
	_, err = out.Producer("other")
	assertCode(t, err, e.CodeProvenanceMissing)
	_, err = owner.Output("cli", "linux/arm64")
	assertCode(t, err, e.CodeEngineCapability)
	_, err = owner.Output("other", "linux/amd64")
	assertCode(t, err, e.CodeProvenanceMissing)
	if err := owner.Close(); err != nil {
		t.Fatal(err)
	}
	_, err = out.Producer("kubectl")
	assertCode(t, err, e.CodeGateUnmet)
	_, err = owner.Provenance()
	assertCode(t, err, e.CodeGateUnmet)

	if err := os.WriteFile(path, legacy, 0o600); err != nil {
		t.Fatal(err)
	}
	reopened, err := CaptureLocalDiagnosticArtifacts(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if !bytes.Equal([]byte(reopened.state.provenance), want) {
		t.Fatal("stored and recomputed records gave different provenance")
	}
	if err := os.Truncate(path, provenance.MaxDescriptionBytes+1); err != nil {
		t.Fatal(err)
	}
	_, err = CaptureLocalDiagnosticArtifacts(t.Context(), dir)
	assertCode(t, err, e.CodePipelineDrift)
}

// TestTestInputsSavedIndex in factory pins the intersection of two children
// with different revisions and BUILD stamps. No compiler or Plan is available
// to this adapter. Only the held index supplies the platform membership check.
func TestLocalProvenanceSavedIndex(t *testing.T) {
	saved, err := os.ReadFile("testdata/shared-index.json")
	if err != nil {
		t.Fatal(err)
	}
	saved = bytes.TrimSuffix(saved, []byte("\n"))
	_, index := indexRunFixture(t)
	held, err := canonical.Marshal(LocalDiagnosticDescription{Outputs: []delivery.PublicationOutput{{Output: index}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, version := range []string{RunSchemaVersion, CompositeRunSchemaVersion, BootRunSchemaVersion} {
		t.Run(version, func(t *testing.T) {
			raw, err := adaptRunProvenance(version, saved, bytes.Clone(saved))
			if err != nil {
				t.Fatal(err)
			}
			without, err := adaptRunProvenance(version, saved, nil)
			if err != nil || !bytes.Equal(raw, without) {
				t.Fatalf("without sibling: %v", err)
			}
			owner := LocalDiagnosticArtifacts{state: &localDiagnosticArtifactState{
				raw: string(held), provenance: string(raw), capture: &localQualificationCapture{},
			}}
			for _, platform := range []string{"linux/amd64", "linux/arm64"} {
				out, err := owner.Output("nvke-controller", platform)
				if err != nil {
					t.Fatal(err)
				}
				p, err := out.Producer("controller")
				if err != nil {
					t.Fatal(err)
				}
				if got, err := p.Stamp("VERSION"); err != nil || got != "1" {
					t.Fatalf("shared stamp: %q, %v", got, err)
				}
				_, err = p.Stamp("BUILD")
				assertCode(t, err, e.CodeProvenanceMissing)
				_, err = p.Revision()
				assertCode(t, err, e.CodeProvenanceMissing)
				_, err = p.Member("controller")
				assertCode(t, err, e.CodeProvenanceMissing)
			}
			_, err = owner.Output("nvke-controller", "darwin/arm64")
			assertCode(t, err, e.CodeEngineCapability)
			_, err = adaptRunProvenance(version, saved, raw)
			assertCode(t, err, e.CodePipelineDrift)
		})
	}
	_, err = adaptRunProvenance("nvkr.dev/run/v99", saved, nil)
	assertCode(t, err, e.CodeVerifyFailed)
}

func TestLocalProvenancePreviewAndEvidence(t *testing.T) {
	_, prepared := capturedLocalFixture(t)
	d, err := prepared.PreviewProvenance()
	if err != nil {
		t.Fatal(err)
	}
	p := d.Outputs[0].Producers[0]
	if d.ContentSubject != "" || d.Outputs[0].Digest != "" || len(p.Members) != 0 || p.SourceTag == "" || p.Source == nil {
		t.Fatalf("preview: %+v", d)
	}
	source := delivery.PublicationSource{Repo: p.Source.Repository, Commit: p.Source.Commit, TreeHash: p.Source.Tree, Tag: p.SourceTag}
	stage := delivery.PublicationEvidence{Binding: delivery.EvidenceBinding{Outputs: []string{"cli"}, Stage: "build-output", Component: p.Component}, Source: &source}
	if err := checkProducerSources(d.Outputs, []delivery.PublicationEvidence{stage}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		edit func(*delivery.PublicationEvidence)
	}{
		{"tag", func(doc *delivery.PublicationEvidence) { doc.Source.Tag = "another-tag" }},
		{"revision", func(doc *delivery.PublicationEvidence) { doc.Source.Commit = "other" }},
		{"origin", func(doc *delivery.PublicationEvidence) { doc.Source = nil }},
		{"output", func(doc *delivery.PublicationEvidence) { doc.Binding.Outputs = []string{"other"} }},
		{"platform", func(doc *delivery.PublicationEvidence) { doc.Binding.Platform = "linux/arm64" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			other := stage
			copy := source
			other.Source, other.Binding.Stage = &copy, "source-build"
			tc.edit(&other)
			assertCode(t, checkProducerSources(d.Outputs, []delivery.PublicationEvidence{stage, other}), e.CodeVerifyFailed)
		})
	}
}
