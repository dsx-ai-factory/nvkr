// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/factory"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/progress"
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
			if len(bound.Observed) == len(bound.Expected) {
				forged := *bound
				forged.Status = RunComplete
				assertCode(t, validateInspectedRun(&forged), e.CodeVerifyFailed)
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

type nativeOwnerFixture struct {
	plan  *factory.Plan
	names []string
}

func (owner nativeOwnerFixture) CompletedNativeOutputs(plan *factory.Plan) ([]string, error) {
	if plan != owner.plan {
		return nil, e.New(e.CodeVerifyFailed, "test owner received another Plan")
	}
	return owner.names, nil
}

func (nativeOwnerFixture) NativeSelection() *factory.NativeSelectionDescription {
	return partialSelectionFixture()
}

func TestExecuteNativePartialRecord(t *testing.T) {
	fixture := prepareBinaryObservationFixture(t)
	for _, tc := range []struct {
		name           string
		completed      []string
		original       bool
		damagePayload  bool
		rejectOutputs  bool
		factoryFailure bool
	}{
		{name: "all expected outputs observed", completed: []string{fixture.slot.Name}, original: true},
		{name: "no completed output closure", original: true},
		{name: "non-factory result refused"},
		{name: "observation failure preserves selection", completed: []string{fixture.slot.Name}, original: true, damagePayload: true},
		{name: "completed output failure preserves selection", original: true, rejectOutputs: true},
		{name: "selected operation failure has no selection", original: true, factoryFailure: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			t.Chdir(root)
			run, err := PrepareRun(fixture.plan.Definition, fixture.plan.Environment, fixture.plan, "native-live")
			if err != nil {
				t.Fatal(err)
			}
			prepared := &PreparedRun{plan: fixture.plan, run: run}
			var result localExecutionResult = &factory.LocalRunResult{Qualification: factory.TierLocalExecution}
			if !tc.original {
				result = &fakeDiskExporter{}
			}
			deps := localExecutionDependencies{
				admitLocal: func(context.Context, *factory.Plan, factory.LocalRunOptions) error { return nil },
				runFactory: func(_ context.Context, plan *factory.Plan, options factory.LocalRunOptions) (localExecutionResult, error) {
					if !options.NativeOnly || options.DryRun || plan != fixture.plan {
						t.Fatal("live native execution options or full Plan changed")
					}
					if tc.factoryFailure {
						return nil, e.New(e.CodeBuildFailed, "selected operation failed")
					}
					if err := os.CopyFS(options.Workspace, os.DirFS(fixture.workspace)); err != nil {
						return nil, err
					}
					if tc.damagePayload {
						relative, err := filepath.Rel(fixture.workspace, fixture.payload)
						if err != nil {
							return nil, err
						}
						if err := os.WriteFile(filepath.Join(options.Workspace, relative), []byte("changed native payload"), 0o755); err != nil {
							return nil, err
						}
					}
					return result, nil
				},
				writeRecordState: writeRunRecordState, beginDiskCommit: beginDiskAttemptTransaction,
			}
			if tc.original {
				// Only this private adapter is substituted. Observation, partial
				// binding and immutable record writing use production code.
				deps.nativeOwner = func(got localExecutionResult) (nativeExecutionOwner, error) {
					if got != result {
						t.Fatal("factory result replaced")
					}
					if tc.rejectOutputs {
						return nativeOwnerFixture{nil, tc.completed}, nil
					}
					return nativeOwnerFixture{fixture.plan, tc.completed}, nil
				}
			}
			bound, err := executeLocalWithDependencies(t.Context(), prepared, LocalOptions{NativeOnly: true, AttemptsRoot: ".nvkr/runs"}, deps)
			if _, statErr := os.Stat(filepath.Join(LocalAttemptDirectory(".nvkr/runs", run.Attempt), testInputsFile)); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("native-only attempt left test inputs: %v", statErr)
			}
			if !tc.original {
				assertCode(t, err, e.CodeInternal)
				if bound == nil || bound.Status != RunFailed || bound.NativeSelection != nil {
					t.Fatal("invalid owner did not record failure without selection")
				}
				return
			}
			if tc.damagePayload || tc.rejectOutputs || tc.factoryFailure {
				code := e.CodeVerifyFailed
				selection := partialSelectionFixture()
				if tc.factoryFailure {
					code, selection = e.CodeBuildFailed, nil
				}
				assertCode(t, err, code)
				if bound == nil || bound.Status != RunFailed || !reflect.DeepEqual(bound.NativeSelection, selection) ||
					bound.Failure == nil || bound.Failure.Code != string(code) || !reflect.DeepEqual(bound.Expected, run.Expected) ||
					bound.ContentSubject != "" || len(bound.Observed) != 0 {
					t.Fatalf("failed Run lost failure state or frozen requirements: %+v", bound)
				}
				directory := LocalAttemptDirectory(".nvkr/runs", run.Attempt)
				raw, err := os.ReadFile(filepath.Join(directory, "lifecycle.json"))
				if err != nil {
					t.Fatal(err)
				}
				var recorded Run
				if err := canonical.UnmarshalExact(raw, &recorded); err != nil {
					t.Fatal(err)
				}
				if err := validateInspectedRun(&recorded); err != nil {
					t.Fatal(err)
				}
				if recorded.Failure == nil || recorded.Failure.Code != string(code) {
					t.Fatalf("recorded failure = %+v, want %s", recorded.Failure, code)
				}
				if recorded.Status != RunFailed || !reflect.DeepEqual(recorded.NativeSelection, selection) ||
					!reflect.DeepEqual(recorded.Expected, run.Expected) || recorded.ContentSubject != "" || len(recorded.Observed) != 0 {
					t.Fatalf("failed record lost selection or changed frozen requirements: %+v", recorded)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if bound.Status != RunPartial || bound.ContentSubject != "" || len(bound.Observed) != len(tc.completed) || !reflect.DeepEqual(bound.Expected, run.Expected) || bound.NativeSelection == nil {
				t.Fatalf("live native execution lost partial contract: %+v", bound)
			}
			directory := LocalAttemptDirectory(".nvkr/runs", run.Attempt)
			view, err := InspectRun(t.Context(), filepath.Join(directory, "lifecycle.json"))
			if err != nil || view.Status != RunPartial || !view.RecordAvailable {
				t.Fatalf("partial record inspection: %+v, %v", view, err)
			}
			_, _, err = InspectLocalRunInputs(t.Context(), directory)
			assertCode(t, err, e.CodeGateUnmet)
			_, err = bindReleaseContent(fixture.plan, bound)
			assertCode(t, err, e.CodeGateUnmet)
		})
	}
}

func TestPartialProgressRetainsCleanupError(t *testing.T) {
	monitor := progress.New(progress.Snapshot{Outputs: []progress.Output{{Name: "cli", State: "required"}}})
	run := testRun()
	run.Status = RunPartial
	finishProgress(monitor, run, e.New(e.CodeImmutableViolation, "cleanup failure"), false)
	if got := monitor.Snapshot(); got.Status != RunPartial || !got.RecordAvailable || !got.CleanupIncomplete {
		t.Fatalf("partial cleanup outcome lost: %+v", got)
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
