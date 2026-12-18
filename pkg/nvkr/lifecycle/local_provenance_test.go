// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/buildgraph"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/factory"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/provenance"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/sbom"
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
}

func TestLocalProvenanceBounds(t *testing.T) {
	empty := LocalDiagnosticArtifacts{state: &localDiagnosticArtifactState{capture: &localQualificationCapture{}}}
	_, err := empty.Provenance()
	assertCode(t, err, e.CodeGateUnmet)

	_, err = adaptRunProvenance(RunSchemaVersion, make([]byte, provenance.MaxDescriptionBytes+1), nil, nil)
	assertCode(t, err, e.CodeVerifyFailed)
	if !strings.Contains(err.Error(), "replayed test inputs") {
		t.Fatal(err)
	}

	dir, prepared, run := localQualificationInputFixture(t)
	run.Attempt = strings.Repeat("x", provenance.MaxDescriptionBytes)
	_, err = completeTestInputs(prepared.plan, run, map[string][]delivery.BuildSubject{
		"cli": {{Component: "kubectl", Digest: run.Observed[0].Digest}},
	}, nil)
	assertCode(t, err, e.CodeVerifyFailed)
	if !strings.Contains(err.Error(), "local test inputs have") {
		t.Fatal(err)
	}

	path := filepath.Join(dir, testInputsFile)
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(path, provenance.MaxDescriptionBytes+1); err != nil {
		t.Fatal(err)
	}
	root, err := os.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	_, err = readStoredTestInputs(t.Context(), root)
	assertCode(t, err, e.CodePipelineDrift)
}

// This saved projection retained VERSION but not the divergent revisions or
// BUILD stamps. Only the held index supplies the native identities.
func TestLocalProvenanceSavedIndex(t *testing.T) {
	saved, err := os.ReadFile("testdata/shared-index.json")
	if err != nil {
		t.Fatal(err)
	}
	saved = bytes.TrimSuffix(saved, []byte("\n"))
	_, index := indexRunFixture(t)
	index.BuildDigest = "sha256:" + repeat("a", 64)
	held := []delivery.PublicationOutput{{Output: index}}
	other := index
	other.Digest = "sha256:" + repeat("8", 64)
	_, err = adaptRunProvenance(RunSchemaVersion, saved, nil, []delivery.PublicationOutput{{Output: other}})
	assertCode(t, err, e.CodeVerifyFailed)
	for _, version := range []string{RunSchemaVersion, CompositeRunSchemaVersion, BootRunSchemaVersion} {
		t.Run(version, func(t *testing.T) {
			raw, err := adaptRunProvenance(version, saved, saved, held)
			if err != nil {
				t.Fatal(err)
			}
			without, err := adaptRunProvenance(version, saved, nil, held)
			if err != nil || !bytes.Equal(raw, without) {
				t.Fatalf("without sibling: %v", err)
			}
			owner := LocalDiagnosticArtifacts{state: &localDiagnosticArtifactState{
				provenance: string(raw), capture: &localQualificationCapture{},
			}}
			// The held index alone binds each child's identities; every digest
			// differs, so a swap or an index digest in place of a child fails.
			d, err := owner.Provenance()
			if err != nil {
				t.Fatal(err)
			}
			if len(d.Outputs) != 1 || len(d.Outputs[0].Children) != len(index.ImageIndex.Children) {
				t.Fatalf("children: %+v", d.Outputs)
			}
			for i, want := range index.ImageIndex.Children {
				got := d.Outputs[0].Children[i]
				if got.Platform != want.Platform || got.BuildDigest != want.BuildDigest || got.Subject != want.ManifestDigest {
					t.Fatalf("child %d: %+v, held %+v", i, got, want)
				}
			}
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
			_, err = adaptRunProvenance(version, saved, raw, held)
			assertCode(t, err, e.CodePipelineDrift)
		})
	}
	_, err = adaptRunProvenance("nvkr.dev/run/v99", saved, nil, held)
	assertCode(t, err, e.CodeVerifyFailed)
}

func TestLocalProvenanceChildSelection(t *testing.T) {
	_, index := indexRunFixture(t)
	out := provenance.Output{Name: index.Name, Format: index.Kind, Digest: index.Digest, BuildDigest: index.BuildDigest}
	for _, child := range index.ImageIndex.Children {
		out.Children = append(out.Children, provenance.Child{Platform: child.Platform, Subject: child.ManifestDigest,
			BuildDigest: child.BuildDigest, Producers: []provenance.Producer{{Component: child.Component,
				VersionStamps: map[string]string{"BUILD": child.Platform}}}})
	}
	d := provenance.Description{SchemaVersion: provenance.DescriptionSchemaVersion, Attempt: "selection",
		PlanDigest: index.BuildDigest, ContentSubject: index.Digest, Outputs: []provenance.Output{out}}
	raw, err := d.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	owner := LocalDiagnosticArtifacts{state: &localDiagnosticArtifactState{provenance: string(raw), capture: &localQualificationCapture{}}}
	for _, platform := range []string{"linux/amd64", "linux/arm64"} {
		selected, err := owner.Output(index.Name, platform)
		if err != nil {
			t.Fatal(err)
		}
		p, err := selected.Producer("controller")
		if err != nil || p.VersionStamps["BUILD"] != platform {
			t.Fatalf("selected wrong child for %s: %+v, %v", platform, p, err)
		}
	}
	_, err = owner.Output(index.Name, "")
	assertCode(t, err, e.CodeEngineCapability)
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
	packaging := delivery.PublicationEvidence{Binding: delivery.EvidenceBinding{Outputs: []string{"cli"}, Stage: "packaging", Component: "package"}}
	if err := checkProducerSources(d.Outputs, []delivery.PublicationEvidence{stage, packaging}); err != nil {
		t.Fatal(err)
	}
	t.Run("index child", func(t *testing.T) {
		other := p
		other.SourceTag = "other"
		index := provenance.Output{Name: "cli", Children: []provenance.Child{
			{Platform: "linux/amd64", Producers: []provenance.Producer{p}},
			{Platform: "linux/arm64", Producers: []provenance.Producer{other}},
		}}
		doc := stage
		doc.Binding.Platform = "linux/amd64"
		if err := checkProducerSources([]provenance.Output{index}, []delivery.PublicationEvidence{doc}); err != nil {
			t.Fatal(err)
		}
		doc.Binding.Platform = "linux/arm64"
		assertCode(t, checkProducerSources([]provenance.Output{index}, []delivery.PublicationEvidence{doc}), e.CodeVerifyFailed)
	})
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

func TestLocalProvenanceCaptureSBOM(t *testing.T) {
	owner, _, dir := localDiagnosticFixture(t)
	var plan factory.Plan
	err := canonical.UnmarshalExact([]byte(owner.state.plan), &plan)
	if err != nil {
		t.Fatal(err)
	}
	var path string
	for _, artifact := range plan.Graph.Artifacts {
		if artifact.ID == "sbom/cli" {
			path, err = lifecycleArtifactPath(artifact.Path, dir)
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	read := func(name string, dst any) {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(path, name))
		if err != nil {
			t.Fatal(err)
		}
		if err := canonical.UnmarshalExact(raw, dst); err != nil {
			t.Fatal(err)
		}
	}
	var original sbom.BOM
	var index sbom.Index
	read("kubectl.cdx.json", &original)
	read("index.json", &index)
	for _, tc := range []struct{ name, property, value string }{
		{"before tag", "nvkr:tag", ""},
		{"different tag", "nvkr:tag", "v1.0.0-other"},
		{"different tree", "nvkr:treeHash", repeat("a", 40)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			doc := original
			props := slices.Clone(doc.Metadata.Component.Properties)
			i := slices.IndexFunc(props, func(p sbom.Property) bool { return p.Name == tc.property })
			if i < 0 {
				t.Fatalf("missing property %q", tc.property)
			}
			if tc.value == "" {
				props = slices.Delete(props, i, i+1)
			} else {
				props[i].Value = tc.value
			}
			doc.Metadata.Component.Properties = props
			digest, err := doc.Digest()
			if err != nil {
				t.Fatal(err)
			}
			index.Entries[0].SBOMDigest = digest
			writeCanonicalTestFile(t, filepath.Join(path, "kubectl.cdx.json"), doc)
			writeCanonicalTestFile(t, filepath.Join(path, "index.json"), index)
			got, err := CaptureLocalDiagnosticArtifacts(t.Context(), dir)
			if got != nil {
				defer got.Close()
			}
			if tc.value != "" {
				assertCode(t, err, e.CodeVerifyFailed)
				if !strings.Contains(err.Error(), "SBOM source differs from producer") {
					t.Fatal(err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			d, err := got.Provenance()
			if err != nil || d.Outputs[0].Producers[0].SourceTag != "" {
				t.Fatalf("legacy tag was not absent: %+v, %v", d, err)
			}
		})
	}
}

// Write both native results and their evidence, then package the same bytes
// through delivery so capture checks the actual index, not a fabricated owner.
func localProvenanceIndexFixture(t *testing.T) (string, *PreparedRun, *Run) {
	t.Helper()
	root, single := capturedLocalFixture(t)
	def := single.plan.Definition.Clone()
	def.Outputs[0].Platform = ""
	def.Outputs[0].Platforms = []string{"linux/amd64", "linux/arm64"}
	writeCanonicalTestFile(t, filepath.Join(root, "definition.json"), def)
	prepared, err := PrepareCapturedFiles(t.Context(), root, "definition.json", "environment.json", "test", "captured")
	if err != nil {
		t.Fatal(err)
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)
	dir := ".nvkr/runs/captured"
	plan := prepared.plan
	writeCanonicalTestFile(t, filepath.Join(dir, ".runner", "plan.json"), plan)
	if err := os.WriteFile(filepath.Join(dir, "compile-inputs.json"), []byte(prepared.inputs), 0o600); err != nil {
		t.Fatal(err)
	}
	artifacts := map[string]factory.Artifact{}
	for _, a := range plan.Graph.Artifacts {
		a.Path, err = lifecycleArtifactPath(a.Path, dir)
		if err != nil {
			t.Fatal(err)
		}
		artifacts[a.ID] = a
	}
	c := plan.Builds[0].ResolvedComponents[0]
	request := delivery.ExecutableIndexRequest{RequiredPlatforms: def.Outputs[0].Platforms,
		Identity: delivery.ExecutableIndexIdentity{Purpose: "cli", SourcePolicy: delivery.ExecutableSourceIncluded,
			Sources: []delivery.ExecutableSourceIdentity{{Repository: c.Repo, Tag: c.Tag, Commit: c.Commit, SourceDateEpoch: c.SourceDate}}}}
	for _, build := range plan.Builds {
		src := artifacts["artifact/"+build.Name+"/kubectl"]
		if err := os.MkdirAll(filepath.Dir(src.Path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(src.Path, []byte(build.Platform), 0o755); err != nil {
			t.Fatal(err)
		}
		result := fixtureProducerResult(t, plan, src, src.Path)
		writeCanonicalTestFile(t, artifacts["result/"+build.Name+"/kubectl"].Path, result)
		docs, index, err := sbom.PerArtifact(&buildgraph.Resolved{Platform: build.Platform, Components: build.ResolvedComponents},
			build.BuildDigest, map[string]string{"kubectl": result.SHA256})
		if err != nil {
			t.Fatal(err)
		}
		evidence := artifacts["sbom/"+build.Name].Path
		writeCanonicalTestFile(t, filepath.Join(evidence, "index.json"), index)
		writeCanonicalTestFile(t, filepath.Join(evidence, "kubectl.cdx.json"), docs["kubectl"])
		request.Children = append(request.Children, delivery.ExecutableIndexChildInput{Platform: build.Platform, Executables: []string{"kubectl"},
			Files: []delivery.BinaryFileInput{{Name: "kubectl", Path: src.Path, InstallPath: "/usr/local/bin/kubectl", Mode: 0o755}}})
	}
	index, err := delivery.BuildExecutableIndex(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	defer index.Close()
	pending := prepared.Description()
	pending.Lane = factory.TierLocalExecution.String()
	slot := pending.Expected[0]
	layout := artifacts[slot.MemberArtifactID].Path
	if err := os.MkdirAll(filepath.Dir(layout), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := index.WriteLayout(t.Context(), layout); err != nil {
		t.Fatal(err)
	}
	observed, err := observeOutput(t.Context(), slot, artifacts, plan, nil, dir)
	if err != nil {
		t.Fatal(err)
	}
	run, err := bindObserved(&pending, []Artifact{observed})
	if err != nil {
		t.Fatal(err)
	}
	run, err = bindReleaseContent(plan, run)
	if err != nil {
		t.Fatal(err)
	}
	writeCanonicalTestFile(t, filepath.Join(dir, "lifecycle.json"), run)
	return dir, prepared, run
}

func TestLocalProvenanceCaptureIndex(t *testing.T) {
	dir, prepared, run := localProvenanceIndexFixture(t)
	// Construct the stored projection independently of PlanProducers. The
	// toolchain images differ by architecture and were never shared.
	c := prepared.plan.Builds[0].ResolvedComponents[0]
	observed := run.Observed[0]
	record := testinput.Record{SchemaVersion: testinput.SchemaVersion,
		Source: testinput.Source{Kind: testinput.SourceRun, Attempt: run.Attempt, PlanDigest: run.PlanDigest, ContentSubject: run.ContentSubject},
		Outputs: []testinput.Output{{Name: "cli", Format: OutputExecutable, MultiPlatform: true, BuildDigest: observed.BuildDigest,
			Digest: observed.Digest, Producers: []testinput.Producer{{Component: "kubectl", VersionStamps: c.VersionStamp,
				Source: &testinput.Revision{Repository: c.Repo, Commit: c.Commit, Tree: c.TreeHash}}}}}}
	for _, mode := range []string{"recomputed", "stored", "shared member"} {
		t.Run(mode, func(t *testing.T) {
			if mode == "shared member" {
				p := &record.Outputs[0].Producers[0]
				p.ExecutableMember, p.SubjectDigest = true, observed.ExecutableIndex.Builds[0].BuildSubjects[0].Digest
				raw, err := canonical.Marshal(record)
				if err != nil {
					t.Fatal(err)
				}
				_, err = adaptRunProvenance(run.SchemaVersion, raw, nil, []delivery.PublicationOutput{{Output: observed}})
				assertCode(t, err, e.CodeVerifyFailed)
				return
			}
			if mode == "stored" {
				writeCanonicalTestFile(t, filepath.Join(dir, testInputsFile), record)
			}
			owner, err := CaptureLocalDiagnosticArtifacts(t.Context(), dir)
			if err != nil {
				t.Fatal(err)
			}
			defer owner.Close()
			d, err := owner.Provenance()
			if err != nil || len(d.Outputs[0].Children) != 2 {
				t.Fatalf("index description: %+v, %v", d, err)
			}
			for i, child := range observed.ExecutableIndex.Description.Children {
				got := d.Outputs[0].Children[i]
				if got.Subject != child.ManifestDigest || got.BuildDigest != observed.ExecutableIndex.Builds[i].BuildDigest {
					t.Fatalf("wrong native identity: %+v", got)
				}
				out, err := owner.Output("cli", child.Platform)
				if err != nil {
					t.Fatal(err)
				}
				p, err := out.Producer("kubectl")
				if err != nil || p.Source == nil || p.Source.Commit != c.Commit || p.SourceTag != "" || p.ToolchainImage != "" {
					t.Fatalf("unexpected producer: %+v, %v", p, err)
				}
				_, err = p.Member("kubectl")
				assertCode(t, err, e.CodeProvenanceMissing)
			}
		})
	}
}

// Build-first reads RecordedPreview and binding reads the completed Run's
// Provenance; they must describe the same producers, so that build-first
// refuses exactly what binding would. Only observations differ.
func TestRecordedPreviewMatchesTheCompletedRun(t *testing.T) {
	dir, prepared, _ := localProvenanceIndexFixture(t)
	planned, err := prepared.RecordedPreview()
	if err != nil {
		t.Fatal(err)
	}
	owner, err := CaptureLocalDiagnosticArtifacts(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close()
	completed, err := owner.Provenance()
	if err != nil {
		t.Fatal(err)
	}
	unobserved := func(d provenance.Description) provenance.Description {
		d.ContentSubject = ""
		for i := range d.Outputs {
			out := &d.Outputs[i]
			out.Digest = ""
			for j := range out.Children {
				out.Children[j].Subject = ""
			}
		}
		return d
	}
	if !reflect.DeepEqual(unobserved(planned), unobserved(completed)) {
		t.Fatalf("recorded preview differs from the completed Run:\n%+v\n%+v", planned, completed)
	}
	if len(planned.Outputs) != 1 || len(planned.Outputs[0].Children) != 2 {
		t.Fatalf("expected an index with two children: %+v", planned)
	}
}
