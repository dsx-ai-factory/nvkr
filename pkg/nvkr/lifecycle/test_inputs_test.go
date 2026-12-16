// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/factory"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/testinput"
)

// An unlinked record failure on the ordinary local path records a failed
// attempt. A linked one returns the writer's error and leaves the complete
// record. A sibling that cannot be rolled back stops before any failed record.
func TestLocalTestInputsOrdinaryRecordFailure(t *testing.T) {
	for _, mode := range []string{"unlinked", "linked", "rollback"} {
		t.Run(mode, func(t *testing.T) {
			root, prepared := capturedLocalFixture(t)
			root, err := filepath.EvalSymlinks(root)
			if err != nil {
				t.Fatal(err)
			}
			t.Chdir(root)
			cause := e.New(e.CodeImmutableViolation, "synthetic record failure")
			var writerErr error
			run, err := executeLocalWithDependencies(t.Context(), prepared, LocalOptions{}, localExecutionDependencies{
				admitLocal: func(context.Context, *factory.Plan, factory.LocalRunOptions) error { return nil },
				runFactory: func(_ context.Context, plan *factory.Plan, opts factory.LocalRunOptions) (localExecutionResult, error) {
					writeCanonicalTestFile(t, filepath.Join(opts.Workspace, ".runner", "plan.json"), plan)
					if err := os.WriteFile(filepath.Join(opts.Workspace, "compile-inputs.json"), []byte(opts.CompileInputs), 0o600); err != nil {
						t.Fatal(err)
					}
					writeLocalCaptureFixture(t, opts.Workspace, prepared, []byte("local test input fixture"))
					return &fakeDiskExporter{}, nil
				},
				writeRecordState: func(ctx context.Context, path string, bound *Run) (bool, error) {
					switch mode {
					case "linked":
						var linked bool
						linked, writerErr = writeRunRecordStateWithSync(ctx, path, bound, func(*os.File) error { return cause })
						return linked, writerErr
					case "rollback":
						// Make the sibling a non-empty directory: its removal fails, but the attempt directory stays writable.
						sibling := filepath.Join(filepath.Dir(path), testInputsFile)
						if err := os.Remove(sibling); err != nil {
							t.Fatal(err)
						}
						if err := os.MkdirAll(filepath.Join(sibling, "x"), 0o700); err != nil {
							t.Fatal(err)
						}
					}
					return false, cause
				},
				beginDiskCommit: beginDiskAttemptTransaction,
			})
			if !errors.Is(err, cause) {
				t.Fatalf("error = %v, want the record failure", err)
			}
			dir := LocalAttemptDirectory("", prepared.Description().Attempt)
			_, statErr := os.Stat(filepath.Join(dir, testInputsFile))
			raw, readErr := os.ReadFile(filepath.Join(dir, "lifecycle.json"))
			if mode == "rollback" {
				assertCode(t, err, e.CodeImmutableViolation)
				var removeErr *os.PathError
				if !errors.As(err, &removeErr) || removeErr.Path != filepath.Join(dir, testInputsFile) || removeErr.Op != "remove" {
					t.Fatalf("rollback error does not carry the sibling removal failure: %v", err)
				}
				if run != nil || !errors.Is(readErr, os.ErrNotExist) || statErr != nil {
					t.Fatalf("rollback failure recorded an attempt: run=%v record=%v inputs=%v err=%v", run, readErr, statErr, err)
				}
				return
			}
			var stored struct {
				Status string `json:"status"`
			}
			if readErr != nil || json.Unmarshal(raw, &stored) != nil {
				t.Fatalf("no attempt record: %q, %v", raw, readErr)
			}
			if mode == "linked" {
				if err != writerErr || run != nil || stored.Status != RunComplete || statErr != nil {
					t.Fatalf("linked failure replaced the complete record: err=%v run=%v status=%q inputs=%v", err, run, stored.Status, statErr)
				}
				return
			}
			if run == nil || run.Status != RunFailed || stored.Status != RunFailed {
				t.Fatalf("unlinked failure left no failed attempt: run=%v status=%q", run, stored.Status)
			}
			if !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("unlinked failure kept test inputs: %v", statErr)
			}
		})
	}
}

func TestLocalTestInputsCompletionAndReplay(t *testing.T) {
	root, prepared := capturedLocalFixture(t)
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)
	ctx := t.Context()
	payload := []byte("local test input fixture")
	var observed Artifact
	run, err := executeLocalWithDependencies(ctx, prepared, LocalOptions{}, localExecutionDependencies{
		admitLocal: func(context.Context, *factory.Plan, factory.LocalRunOptions) error { return nil },
		runFactory: func(_ context.Context, plan *factory.Plan, opts factory.LocalRunOptions) (localExecutionResult, error) {
			writeCanonicalTestFile(t, filepath.Join(opts.Workspace, ".runner", "plan.json"), plan)
			if err := os.WriteFile(filepath.Join(opts.Workspace, "compile-inputs.json"), []byte(opts.CompileInputs), 0o600); err != nil {
				t.Fatal(err)
			}
			observed = writeLocalCaptureFixture(t, opts.Workspace, prepared, payload)
			return &fakeDiskExporter{}, nil
		},
		writeRecordState: writeRunRecordState, beginDiskCommit: beginDiskAttemptTransaction,
	})
	if err != nil {
		t.Fatal(err)
	}
	dir := LocalAttemptDirectory("", run.Attempt)
	// The existing Run projection remains byte-identical, with no test fields.
	pending := prepared.Description()
	pending.Lane = factory.TierLocalExecution.String()
	want, err := bindObserved(&pending, []Artifact{observed})
	if err != nil {
		t.Fatal(err)
	}
	want, err = bindReleaseContent(prepared.plan, want)
	if err != nil {
		t.Fatal(err)
	}
	wantRun, err := canonical.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "lifecycle.json")); err != nil || !bytes.Equal(got, wantRun) {
		t.Fatalf("Run bytes changed: %v", err)
	}
	path := filepath.Join(dir, testInputsFile)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	record, err := testinput.Decode(raw)
	if err != nil || record.Source.Attempt != run.Attempt || record.Source.PlanDigest != run.PlanDigest ||
		record.Source.ContentSubject != run.ContentSubject || record.Outputs[0].Digest != observed.Digest {
		t.Fatalf("test input identity: %+v, %v", record, err)
	}
	provider := LocalTestInputProvider{}
	for _, mode := range []string{"stored", "legacy"} {
		t.Run(mode, func(t *testing.T) {
			if mode == "legacy" {
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
			}
			in, err := provider.Open(ctx, dir)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = in.Close() })
			copy, err := in.Record()
			if err != nil {
				t.Fatal(err)
			}
			copy.Outputs[0].Producers[0].Component = "other"
			got, err := in.Record()
			if err != nil {
				t.Fatal(err)
			}
			if encoded, err := canonical.Marshal(got); err != nil || !bytes.Equal(encoded, raw) {
				t.Fatalf("record changed: %v", err)
			}
			var buf bytes.Buffer
			if err := in.Hold(ctx, func(ctx context.Context) error {
				digest, err := in.WriteExecutable(ctx, "cli", "kubectl", 1024, &buf)
				if err != nil {
					return err
				}
				if !bytes.Equal(buf.Bytes(), payload) || digest != got.Outputs[0].Producers[0].SubjectDigest {
					t.Error("stream does not match the record's subject")
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			_, err = in.WriteExecutable(ctx, "sibling", "kubectl", 1024, &buf)
			assertCode(t, err, e.CodeEngineCapability)
			_, _, err = in.WriteImageArchive(ctx, "image", "linux/amd64", "unused", "unused")
			assertCode(t, err, e.CodeEngineCapability)
			// Only a single-platform OCI image output is written as an archive.
			archive := filepath.Join(t.TempDir(), "image.tar")
			_, _, err = in.WriteImageArchive(ctx, "cli", "linux/amd64", "nvkr.invalid/cli:v1", archive)
			assertCode(t, err, e.CodeEngineCapability)
			if _, statErr := os.Lstat(archive); !os.IsNotExist(statErr) {
				t.Fatal("refused image archive exposed output")
			}
			_, _, err = in.WriteImageArchive(ctx, "", "linux/amd64", "nvkr.invalid/cli:v1", archive)
			assertCode(t, err, e.CodeUsage)
			if err := in.Close(); err != nil {
				t.Fatal(err)
			}
			_, err = in.Record()
			assertCode(t, err, e.CodeGateUnmet)
			if mode == "legacy" {
				if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("opening a legacy Run wrote a record")
				}
			}
		})
	}
	for _, tc := range []struct {
		name string
		raw  []byte
	}{
		{"empty", nil}, {"extra newline", append(bytes.Clone(raw), '\n')},
		{"substituted", bytes.Replace(raw, []byte(`"kubectl"`), []byte(`"other"`), 1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(path, tc.raw, 0o600); err != nil {
				t.Fatal(err)
			}
			in, err := provider.Open(ctx, dir)
			assertCode(t, err, e.CodePipelineDrift)
			if in != nil {
				t.Fatal("drift returned a handle")
			}
		})
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("missing", path); err != nil {
		t.Fatal(err)
	}
	_, err = provider.Open(ctx, dir)
	assertCode(t, err, e.CodePipelineDrift)
}

func TestLocalTestInputStreamAdmission(t *testing.T) {
	owner, _, _ := localDiagnosticFixture(t)
	in := localTestInputs{owner: owner}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	for _, tc := range []struct {
		name  string
		ctx   context.Context
		limit int64
		w     io.Writer
		code  e.Code
	}{
		{"nil context", nil, 1, io.Discard, e.CodeUsage},
		{"nil destination", t.Context(), 1, nil, e.CodeUsage},
		{"invalid limit", t.Context(), 0, io.Discard, e.CodeUsage},
		{"canceled", canceled, 1, io.Discard, e.CodeTimeout},
	} {
		t.Run(tc.name, func(t *testing.T) {
			digest, err := in.WriteExecutable(tc.ctx, "missing", "missing", tc.limit, tc.w)
			assertCode(t, err, tc.code)
			if digest != "" {
				t.Fatal("refused stream returned a digest")
			}
		})
	}
}

func TestLocalTestInputsNeverReplace(t *testing.T) {
	owner, _, dir := localDiagnosticFixture(t)
	description, err := owner.Description()
	if err != nil {
		t.Fatal(err)
	}
	inputs, err := loadLocalQualificationInputs(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	deps := localExecutionDependencies{writeRecordState: writeRunRecordState}
	subjects := map[string][]delivery.BuildSubject{"cli": description.Outputs[0].BuildSubjects}
	for _, existing := range []string{testInputsFile, "lifecycle.json"} {
		t.Run(existing, func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(root, existing)
			if err := os.WriteFile(path, []byte("existing"), 0o600); err != nil {
				t.Fatal(err)
			}
			linked, err := deps.writeLocalRecords(t.Context(), filepath.Join(root, "lifecycle.json"), inputs.plan, &inputs.run, subjects, nil)
			assertCode(t, err, e.CodeImmutableViolation)
			if raw, err := os.ReadFile(path); err != nil || string(raw) != "existing" || linked {
				t.Fatalf("existing record changed: %q, %v", raw, err)
			}
			if entries, err := os.ReadDir(root); err != nil || len(entries) != 1 {
				t.Fatalf("failed commit left extra files: %v, %v", entries, err)
			}
		})
	}
}

type testInputRelease struct {
	fakeDiskExporter
	outputs  []delivery.Output
	subjects map[string][]delivery.BuildSubject
}

func (r *testInputRelease) ReferenceReleaseWithSubjects(context.Context) ([]delivery.Output, []factory.BootInventoryLocator, map[string][]delivery.BuildSubject, error) {
	return r.outputs, nil, r.subjects, nil
}

// Per-output local publication obtains subjects from the reference release,
// not from the ordinary workspace observation loop. This exercises only the
// lifecycle join, not a registry or the release authentication protocol.
func TestLocalTestInputsReferenceFinalization(t *testing.T) {
	_, prepared, complete := localQualificationInputFixture(t)
	pending := prepared.Description()
	pending.Lane = factory.TierLocalExecution.String()
	digest := "sha256:" + repeat("b", 64)
	release := &testInputRelease{outputs: complete.Observed, subjects: map[string][]delivery.BuildSubject{
		"cli": {{Component: "kubectl", Digest: digest}},
	}}
	dir := t.TempDir()
	_, err := finalizeLocalReferenceRelease(t.Context(), filepath.Join(dir, "lifecycle.json"), &pending,
		prepared.plan, release, nil, localExecutionDependencies{writeRecordState: writeRunRecordState})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, testInputsFile))
	if err != nil {
		t.Fatal(err)
	}
	wantInputs := raw
	got, err := testinput.Decode(raw)
	if err != nil || got.Outputs[0].Producers[0].SubjectDigest != digest {
		t.Fatalf("reference release subject lost: %+v, %v", got, err)
	}

	// A join failure before either record is linked still records the attempt.
	release.subjects = nil
	dir = t.TempDir()
	failed, err := finalizeLocalReferenceRelease(t.Context(), filepath.Join(dir, "lifecycle.json"), &pending,
		prepared.plan, release, nil, localExecutionDependencies{writeRecordState: writeRunRecordState})
	assertCode(t, err, e.CodeVerifyFailed)
	var stored struct {
		Status string `json:"status"`
	}
	raw, readErr := os.ReadFile(filepath.Join(dir, "lifecycle.json"))
	if readErr != nil || json.Unmarshal(raw, &stored) != nil || stored.Status != RunFailed || failed == nil || failed.Status != RunFailed {
		t.Fatalf("join failure left no failed attempt: %q, %v", raw, readErr)
	}
	if _, statErr := os.Stat(filepath.Join(dir, testInputsFile)); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("join failure wrote test inputs: %v", statErr)
	}

	// A linked record whose sync then fails keeps the complete record.
	release.subjects = map[string][]delivery.BuildSubject{"cli": {{Component: "kubectl", Digest: digest}}}
	dir = t.TempDir()
	cause := e.New(e.CodeImmutableViolation, "synthetic record sync failure")
	var writerErr error
	failed, err = finalizeLocalReferenceRelease(t.Context(), filepath.Join(dir, "lifecycle.json"), &pending,
		prepared.plan, release, nil, localExecutionDependencies{writeRecordState: func(ctx context.Context, path string, bound *Run) (bool, error) {
			var linked bool
			linked, writerErr = writeRunRecordStateWithSync(ctx, path, bound, func(*os.File) error { return cause })
			return linked, writerErr
		}})
	stored.Status = ""
	raw, readErr = os.ReadFile(filepath.Join(dir, "lifecycle.json"))
	if err != writerErr || !errors.Is(err, cause) || failed != nil || readErr != nil || json.Unmarshal(raw, &stored) != nil || stored.Status != RunComplete {
		t.Fatalf("linked failure: run=%v err=%v status=%q read=%v", failed, err, stored.Status, readErr)
	}
	if inputs, err := os.ReadFile(filepath.Join(dir, testInputsFile)); err != nil || !bytes.Equal(inputs, wantInputs) {
		t.Fatalf("linked failure changed test inputs: %v", err)
	}
}

func TestLocalTestInputsJoin(t *testing.T) {
	owner, _, dir := localDiagnosticFixture(t)
	description, err := owner.Description()
	if err != nil {
		t.Fatal(err)
	}
	inputs, err := loadLocalQualificationInputs(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		edit func(*delivery.PublicationOutput)
	}{
		{"sibling", func(out *delivery.PublicationOutput) { out.Name = "other" }},
		{"component", func(out *delivery.PublicationOutput) { out.Components = []string{"other"} }},
		{"build", func(out *delivery.PublicationOutput) { out.BuildDigest = out.Digest }},
		{"format", func(out *delivery.PublicationOutput) { out.Kind = OutputOCI }},
		{"platform", func(out *delivery.PublicationOutput) { out.Arch = "arm64" }},
		{"missing subject", func(out *delivery.PublicationOutput) { out.BuildSubjects = nil }},
		{"duplicate subject", func(out *delivery.PublicationOutput) {
			out.BuildSubjects = append(out.BuildSubjects, out.BuildSubjects[0])
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := description.Outputs[0]
			tc.edit(&out)
			raw, err := replayTestInputs(inputs, []delivery.PublicationOutput{out}, nil)
			assertCode(t, err, e.CodeVerifyFailed)
			if raw != nil {
				t.Fatal("failed join emitted bytes")
			}
		})
	}
}

func TestLocalTestInputBuildAdmission(t *testing.T) {
	root, prepared := capturedLocalFixture(t)
	t.Chdir(root)
	request := testinput.BuildRequest{Definition: "definition.json", Environment: "environment.json",
		Attempt: "captured", GeneratorVersion: "test"}
	refusal := e.New(e.CodeEngineCapability, "fixture refuses before execution")
	in, err := (LocalTestInputProvider{}).Build(t.Context(), request, func(planned testinput.Record) error {
		if planned.Source.Attempt != request.Attempt || planned.Source.PlanDigest != prepared.run.PlanDigest ||
			planned.Source.ContentSubject != "" || planned.Outputs[0].Digest != "" || planned.Outputs[0].Producers[0].SubjectDigest != "" {
			t.Fatalf("unexpected planned record: %+v", planned)
		}
		return refusal
	})
	if !errors.Is(err, refusal) || in != nil {
		t.Fatalf("admission failed to stop the build: %v", err)
	}
	if _, err := os.Stat(defaultAttemptsRoot); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("admission created attempt storage")
	}
}
