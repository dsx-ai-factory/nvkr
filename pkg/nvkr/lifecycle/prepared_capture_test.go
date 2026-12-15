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
)

func capturedLocalFixture(t *testing.T) (string, *PreparedRun) {
	t.Helper()
	root := t.TempDir()
	definition, environment := testDefinition(t), testEnvironment()
	if err := os.CopyFS(filepath.Join(root, "catalog"), os.DirFS(definition.Catalog.Base)); err != nil {
		t.Fatal(err)
	}
	definition.Catalog.Base = "catalog"
	environment.Publication = nil
	writeCanonicalTestFile(t, filepath.Join(root, "definition.json"), definition)
	writeCanonicalTestFile(t, filepath.Join(root, "environment.json"), environment)
	prepared, err := PrepareCapturedFiles(t.Context(), root, "definition.json", "environment.json", "test", "captured")
	if err != nil {
		t.Fatal(err)
	}
	return root, prepared
}

func TestPrepareCapturedFilesReplaysOriginalInputs(t *testing.T) {
	root, prepared := capturedLocalFixture(t)
	// A later workspace edit must not change the captured build inputs.
	if err := os.WriteFile(filepath.Join(root, "catalog", "registry.yaml"), []byte("invalid edited catalog"), 0o600); err != nil {
		t.Fatal(err)
	}
	var snapshot factory.InputSnapshot
	if err := canonical.UnmarshalExact([]byte(prepared.inputs), &snapshot); err != nil {
		t.Fatal(err)
	}
	replayed, err := factory.CompileSnapshot(t.Context(), snapshot, "test")
	if err != nil {
		t.Fatal(err)
	}
	digest, err := replayed.Digest()
	if err != nil || digest != prepared.Description().PlanDigest {
		t.Fatalf("captured inputs did not reproduce original Plan: %s, %v", digest, err)
	}
	if _, err := PrepareCapturedFiles(t.Context(), root, "definition.json", "environment.json", "test", "other"); err == nil {
		t.Fatal("fresh preparation ignored the invalid current catalog")
	}
}

func TestExecuteLocalHandsCapturedInputsToFactory(t *testing.T) {
	for _, mode := range []string{"build failure", "dry run", "admission failure"} {
		t.Run(mode, func(t *testing.T) {
			root, prepared := capturedLocalFixture(t)
			attempts := filepath.Join(root, "attempts")
			path := filepath.Join(attempts, "captured", "compile-inputs.json")
			calls := 0
			cause := e.New(e.CodeBuildFailed, "fixture producer failed")
			_, err := executeLocalWithDependencies(t.Context(), prepared, LocalOptions{AttemptsRoot: attempts, DryRun: mode == "dry run"}, localExecutionDependencies{
				admitLocal: func(context.Context, *factory.Plan, factory.LocalRunOptions) error {
					if mode == "admission failure" {
						return e.New(e.CodeEngineCapability, "fixture capability unavailable")
					}
					return nil
				},
				runFactory: func(_ context.Context, _ *factory.Plan, options factory.LocalRunOptions) (localExecutionResult, error) {
					calls++
					if options.CompileInputs != prepared.inputs {
						t.Fatal("factory did not receive the original captured inputs")
					}
					if mode == "dry run" {
						return nil, nil
					}
					if _, statErr := os.Stat(path); !os.IsNotExist(statErr) {
						t.Fatalf("lifecycle populated the unowned factory workspace: %v", statErr)
					}
					return nil, cause
				},
				writeRecordState: writeRunRecordState,
				beginDiskCommit:  beginDiskAttemptTransaction,
			})
			switch mode {
			case "build failure":
				if !errors.Is(err, cause) || calls != 1 {
					t.Fatalf("lost producer failure: calls=%d err=%v", calls, err)
				}
			case "dry run":
				if err != nil || calls != 1 {
					t.Fatalf("dry run failed: calls=%d err=%v", calls, err)
				}
			case "admission failure":
				assertCode(t, err, e.CodeEngineCapability)
				if calls != 0 {
					t.Fatal("unavailable capability started producer")
				}
			}
			if mode != "build failure" {
				if _, statErr := os.Stat(attempts); !os.IsNotExist(statErr) {
					t.Fatalf("non-execution created attempt storage: %v", statErr)
				}
			}
		})
	}
}

// The prepared Plan describes the producer of any named output: nvkectl and
// the controller image alike, each from its own component.
func TestPreparedRunTestInputProducer(t *testing.T) {
	prepared, err := PrepareCapturedFiles(t.Context(), "../../..", "docs/examples/nvke-tutorial/definition-amd64.yaml",
		"docs/examples/nvke-tutorial/environment-local-amd64.yaml", "test", "cli-inputs")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ output, component, format, stamp string }{
		{"nvkectl", "nvkectl", "executable", "NVKECTL_VERSION"},
		{"nvke-controller", "nvke-controller", "oci", "BUILD_VERSION"},
	} {
		t.Run(tc.output, func(t *testing.T) {
			producer, err := prepared.TestInputProducer(tc.output, tc.component)
			if err != nil {
				t.Fatal(err)
			}
			want, err := factory.SelectTestInputProducer(prepared.plan, tc.output, tc.component)
			if err != nil || !reflect.DeepEqual(producer, want) {
				t.Fatalf("prepared producer differs from the Plan's: %+v, %v", producer, err)
			}
			if producer.Output != tc.output || producer.Component != tc.component || producer.Format != tc.format || producer.Platform != "linux/amd64" ||
				!producer.FromSource || len(producer.Commit) != 40 || producer.Repo == "" || producer.VersionStamps[tc.stamp] == "" || producer.BuildDigest == "" {
				t.Fatalf("unexpected producer: %+v", producer)
			}
		})
	}
	for _, tc := range []struct {
		name              string
		prepared          *PreparedRun
		output, component string
		code              e.Code
	}{
		{"unknown-output", prepared, "missing", "nvkectl", e.CodeUsage},
		{"other-component", prepared, "nvkectl", "nvke-controller", e.CodeEngineCapability},
		{"implicit-output", prepared, "", "nvkectl", e.CodeUsage},
		{"implicit-component", prepared, "nvkectl", "", e.CodeUsage},
		{"nil", nil, "nvkectl", "nvkectl", e.CodeUsage},
		{"zero", &PreparedRun{}, "nvkectl", "nvkectl", e.CodeUsage},
	} {
		t.Run(tc.name, func(t *testing.T) {
			producer, err := tc.prepared.TestInputProducer(tc.output, tc.component)
			var coded *e.Error
			if !errors.As(err, &coded) || coded.Code != tc.code || producer != nil {
				t.Fatalf("expected %v, got %+v, %v", tc.code, producer, err)
			}
		})
	}
}

func TestPreparedRunAdmitsLocalDiagnosticCapture(t *testing.T) {
	prepared, err := PrepareCapturedFiles(t.Context(), "../../..", "docs/examples/nvke-tutorial/definition-amd64.yaml",
		"docs/examples/nvke-tutorial/environment-local-amd64.yaml", "test", "capture-admission")
	if err != nil {
		t.Fatal(err)
	}
	if err := prepared.AdmitLocalDiagnosticCapture(); err != nil {
		t.Fatal(err)
	}
	// Capture refuses composite Runs, so a composite Plan is refused before building.
	composite := &PreparedRun{plan: &factory.Plan{Composition: &factory.CompositionRecord{}}}
	for _, tc := range []struct {
		name     string
		prepared *PreparedRun
		code     e.Code
	}{
		{"composite", composite, e.CodeEngineCapability},
		{"nil", nil, e.CodeUsage},
		{"zero", &PreparedRun{}, e.CodeUsage},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var coded *e.Error
			if err := tc.prepared.AdmitLocalDiagnosticCapture(); !errors.As(err, &coded) || coded.Code != tc.code {
				t.Fatalf("expected %v, got %v", tc.code, err)
			}
		})
	}
}

func TestLocalAttemptDirectory(t *testing.T) {
	if got := LocalAttemptDirectory("", "a1"); got != ".nvkr/runs/a1" {
		t.Fatal(got)
	}
	if got := LocalAttemptDirectory("custom/root", "a1"); got != "custom/root/a1" {
		t.Fatal(got)
	}
}
