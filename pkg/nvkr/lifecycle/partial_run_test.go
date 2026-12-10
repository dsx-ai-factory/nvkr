// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/factory"
)

func partialSelectionFixture() *factory.NativeSelectionDescription {
	return &factory.NativeSelectionDescription{Platform: "linux/amd64", Native: 4, Skipped: []factory.NativeOperation{{ID: "other/build-tool", Kind: factory.NodeBuild, Class: factory.OperationForeign, Platform: "linux/arm64", Reason: "requires linux/arm64; host is linux/amd64"}}}
}

func TestPartialRunPreservesRequirementsAndCannotBecomeComplete(t *testing.T) {
	artifact := Artifact{Name: "cli", Kind: OutputExecutable, Digest: "sha256:" + repeat("4", 64), BuildDigest: "sha256:" + repeat("5", 64), Components: []string{"kubectl"}}
	for _, tc := range []struct {
		name     string
		observed []Artifact
		code     e.Code
	}{
		{"no finished output", nil, ""},
		{"all outputs observed", []Artifact{artifact}, ""},
		{"duplicate output", []Artifact{artifact, artifact}, e.CodeReleaseIncomplete},
		{"substituted output", []Artifact{{Name: "other", Kind: OutputExecutable, Digest: artifact.Digest, BuildDigest: artifact.BuildDigest, Components: artifact.Components}}, e.CodeReleaseIncomplete},
	} {
		t.Run(tc.name, func(t *testing.T) {
			original := testRun()
			original.Lane = factory.TierLocalExecution.String()
			selection := partialSelectionFixture()
			bound, err := bindPartialObserved(original, tc.observed, selection)
			if tc.code != "" {
				assertCode(t, err, tc.code)
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if bound.Status != RunPartial || bound.ContentSubject != "" || bound.Failure != nil || !reflect.DeepEqual(bound.Expected, original.Expected) || original.Status != RunPending || len(original.Observed) != 0 {
				t.Fatalf("partial binding changed frozen requirements or claimed complete: %+v", bound)
			}
			if err := validateInspectedRun(bound); err != nil {
				t.Fatal(err)
			}
			selection.Skipped[0].ID = "changed"
			if bound.NativeSelection.Skipped[0].ID == "changed" {
				t.Fatal("partial record aliases selection")
			}
			raw, err := canonical.Marshal(bound)
			if err != nil {
				t.Fatal(err)
			}
			var decoded Run
			if err := canonical.UnmarshalExact(raw, &decoded); err != nil {
				t.Fatal(err)
			}
			if err := validateInspectedRun(&decoded); err != nil {
				t.Fatal(err)
			}
			_, err = bindReleaseContentOutputs(nil, bound)
			assertCode(t, err, e.CodeGateUnmet)
			_, err = bindObserved(bound, tc.observed)
			assertCode(t, err, e.CodeImmutableViolation)
			directory := inspectionDirectory(t)
			if err := writeRunRecord(t.Context(), filepath.Join(directory, "lifecycle.json"), bound); err != nil {
				t.Fatal(err)
			}
			_, _, err = InspectLocalRunInputs(t.Context(), directory)
			assertCode(t, err, e.CodeGateUnmet) // Qualification and validation share this complete-only owner.
		})
	}
}

func TestPartialRunRejectsForgedMetadata(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*Run)
	}{
		{"no selection", func(r *Run) { r.NativeSelection = nil }},
		{"hosted lane", func(r *Run) { r.Lane = LanePipeline }},
		{"content subject", func(r *Run) { r.ContentSubject = "sha256:" + repeat("a", 64) }},
		{"complete claim", func(r *Run) { r.Status = RunComplete }},
		{"invalid host", func(r *Run) { r.NativeSelection.Platform = "darwin/arm64" }},
		{"unknown skip", func(r *Run) { r.NativeSelection.Skipped[0].Class = "unknown" }},
		{"duplicate skip", func(r *Run) {
			r.NativeSelection.Skipped = append(r.NativeSelection.Skipped, r.NativeSelection.Skipped[0])
		}},
		{"substituted observation", func(r *Run) {
			r.Observed = []Artifact{{Name: "foreign", Kind: OutputExecutable, Digest: "sha256:" + repeat("4", 64), BuildDigest: "sha256:" + repeat("5", 64), Components: []string{"kubectl"}}}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := testRun()
			run.Lane = factory.TierLocalExecution.String()
			bound, err := bindPartialObserved(run, nil, partialSelectionFixture())
			if err != nil {
				t.Fatal(err)
			}
			tc.mutate(bound)
			assertCode(t, validateInspectedRun(bound), e.CodeVerifyFailed)
		})
	}
}

func TestNativeObservationWorkDoesNotShrinkFrozenSlots(t *testing.T) {
	run := testRun()
	before := cloneRequired(run.Expected)
	slots := nativeObservationSlots(run.Expected, []string{"cli"})
	if len(slots) != 1 || slots[0].ArtifactID != slots[0].MemberArtifactID || !reflect.DeepEqual(run.Expected, before) {
		t.Fatal("observation changed frozen publication requirements")
	}
	if got := nativeObservationSlots(run.Expected, nil); len(got) != 0 {
		t.Fatal("skipped closure entered observation")
	}
}

func TestNativeObservationChecksPayloadWithoutCompletePublicationRoot(t *testing.T) {
	fixture := prepareBinaryObservationFixture(t)
	publication := fixture.path(t, fixture.artifacts[fixture.slot.ArtifactID].Path)
	if err := os.Rename(publication, publication+".absent"); err != nil {
		t.Fatal(err)
	}
	slots := nativeObservationSlots([]requiredOutput{fixture.slot}, []string{fixture.slot.Name})
	observed, err := observeOutputs(t.Context(), fixture.workspace, slots, fixture.artifacts, fixture.plan, nil)
	if err != nil || len(observed) != 1 || observed[0].Digest != fixture.digest {
		t.Fatalf("partial payload observation = %v, %v", observed, err)
	}
	// Selection changes only which closure is observed. The existing byte and
	// producer-result checks still reject a changed native payload.
	if err := os.WriteFile(fixture.payload, []byte("changed native bytes"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, err = observeOutputs(t.Context(), fixture.workspace, slots, fixture.artifacts, fixture.plan, nil)
	assertCode(t, err, e.CodeVerifyFailed)
}
