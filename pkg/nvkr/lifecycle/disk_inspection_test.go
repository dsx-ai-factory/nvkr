// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/factory"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/sbom"
)

func TestLocalInspectionRunsBeforeHeldDiskExportAndClose(t *testing.T) {
	t.Chdir(t.TempDir())
	prepared, exporter := diskLifecycleFixture(t, "inspected-attempt")
	inspector := &sbom.DiskInspectionRuntime{}
	called := false
	run, err := executeLocalWithDependencies(t.Context(), prepared, LocalOptions{
		AttemptsRoot: ".nvkr/runs", DiskInspection: inspector,
	}, localExecutionDependencies{
		admitLocal: func(context.Context, *factory.Plan, factory.LocalRunOptions) error { return nil },
		runFactory: func(context.Context, *factory.Plan, factory.LocalRunOptions) (localExecutionResult, error) {
			return exporter, nil
		},
		writeRecordState: writeRunRecordState, beginDiskCommit: beginDiskAttemptTransaction,
		admitInspection: func(_ context.Context, plan *factory.Plan, runtime *sbom.DiskInspectionRuntime) error {
			if plan != prepared.plan || runtime != inspector {
				t.Fatal("admission received substituted Plan/runtime")
			}
			return nil
		},
		inspectDisks: func(_ context.Context, plan *factory.Plan, result localExecutionResult,
			runtime *sbom.DiskInspectionRuntime,
		) ([]factory.DiskInstalledInventoryDescription, error) {
			called = true
			if plan != prepared.plan || result != exporter || runtime != inspector || exporter.closed || exporter.exports != 0 {
				t.Fatal("inspection did not run with the original open execution before export")
			}
			return []factory.DiskInstalledInventoryDescription{{OutputName: prepared.run.Expected[0].Name,
				Subject: exporter.observation, Packages: []sbom.InstalledDiskPackage{{Name: "fixture", Version: "1", Format: "deb"}}}}, nil
		},
	})
	if err != nil || !called || run == nil || run.Status != RunComplete || !exporter.closed || exporter.exports != 1 {
		t.Fatalf("live ordering: run=%+v err=%v called=%t closed=%t exports=%d", run, err, called, exporter.closed, exporter.exports)
	}
	views := run.InstalledDiskInventories()
	if len(views) != 1 || views[0].Subject.Digest != exporter.observation.Digest {
		t.Fatalf("missing historical view: %+v", views)
	}
	views[0].Packages[0].Name = "changed"
	views[0].Subject.Components[0] = "changed"
	if fresh := run.InstalledDiskInventories(); fresh[0].Packages[0].Name == "changed" || fresh[0].Subject.Components[0] == "changed" {
		t.Fatal("caller changed diagnostic inventory")
	}
	raw, err := canonical.Marshal(run)
	if err != nil || strings.Contains(string(raw), "fixture") || strings.Contains(string(raw), "diskInventories") {
		t.Fatalf("private inspection escaped Run description: %s, %v", raw, err)
	}
	var decoded Run
	if err := canonical.UnmarshalExact(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if len(decoded.InstalledDiskInventories()) != 0 {
		t.Fatal("decoded Run restored a live inventory")
	}
}

func TestLocalInspectionFailureClosesRunWithoutExport(t *testing.T) {
	t.Chdir(t.TempDir())
	prepared, exporter := diskLifecycleFixture(t, "failed-inspection")
	cause := e.New(e.CodeVerifyFailed, "inspection rejected fixture")
	run, err := executeLocalWithDependencies(t.Context(), prepared, LocalOptions{
		AttemptsRoot: ".nvkr/runs", DiskInspection: &sbom.DiskInspectionRuntime{},
	}, localExecutionDependencies{
		admitLocal: func(context.Context, *factory.Plan, factory.LocalRunOptions) error { return nil },
		runFactory: func(context.Context, *factory.Plan, factory.LocalRunOptions) (localExecutionResult, error) {
			return exporter, nil
		},
		writeRecordState: writeRunRecordState, beginDiskCommit: beginDiskAttemptTransaction,
		admitInspection: func(context.Context, *factory.Plan, *sbom.DiskInspectionRuntime) error { return nil },
		inspectDisks: func(context.Context, *factory.Plan, localExecutionResult, *sbom.DiskInspectionRuntime) ([]factory.DiskInstalledInventoryDescription, error) {
			return nil, cause
		},
	})
	if run == nil || run.Status != RunFailed || !errors.Is(err, cause) || !exporter.closed || exporter.exports != 0 {
		t.Fatalf("failed inspection: run=%v err=%v closed=%t exports=%d", run, err, exporter.closed, exporter.exports)
	}
	path, err := LocalDiskOutputPath(filepath.Join(".nvkr/runs", prepared.run.Attempt), prepared.run.Expected[0].Name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed scan retained a delivery file: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(".nvkr/runs", prepared.run.Attempt, "lifecycle.json"))
	if err != nil {
		t.Fatal(err)
	}
	var persisted Run
	if err := canonical.UnmarshalExact(raw, &persisted); err != nil {
		t.Fatal(err)
	}
	if persisted.Status != RunFailed || persisted.Failure == nil || persisted.Failure.Code != string(e.CodeVerifyFailed) {
		t.Fatalf("inspection failure lost its persisted coded outcome: %+v", persisted)
	}
}

// The original exporter still owns its normal Close side effects. This wrapper
// adds a failure after those effects rather than replacing cleanup altogether.
type inspectionCloseFailure struct {
	*fakeDiskExporter
	cause error
}

func (exporter *inspectionCloseFailure) Close() error {
	return errors.Join(exporter.fakeDiskExporter.Close(), exporter.cause)
}

func TestLocalInspectionFailurePreservesCloseFailure(t *testing.T) {
	t.Chdir(t.TempDir())
	prepared, original := diskLifecycleFixture(t, "inspection-and-close-failure")
	scanErr := e.New(e.CodeVerifyFailed, "fixture installed-package scan failure")
	closeErr := errors.New("fixture held Run close failure")
	exporter := &inspectionCloseFailure{fakeDiskExporter: original, cause: closeErr}
	run, err := executeLocalWithDependencies(t.Context(), prepared, LocalOptions{
		AttemptsRoot: ".nvkr/runs", DiskInspection: &sbom.DiskInspectionRuntime{},
	}, localExecutionDependencies{
		admitLocal: func(context.Context, *factory.Plan, factory.LocalRunOptions) error { return nil },
		runFactory: func(context.Context, *factory.Plan, factory.LocalRunOptions) (localExecutionResult, error) {
			return exporter, nil
		},
		writeRecordState: writeRunRecordState, beginDiskCommit: beginDiskAttemptTransaction,
		admitInspection: func(context.Context, *factory.Plan, *sbom.DiskInspectionRuntime) error { return nil },
		inspectDisks: func(context.Context, *factory.Plan, localExecutionResult, *sbom.DiskInspectionRuntime) ([]factory.DiskInstalledInventoryDescription, error) {
			return nil, scanErr
		},
	})
	assertCode(t, err, e.CodeVerifyFailed)
	if !errors.Is(err, scanErr) || !errors.Is(err, closeErr) || run == nil || run.Status != RunFailed ||
		!original.closed || original.exports != 0 || len(run.InstalledDiskInventories()) != 0 {
		t.Fatalf("scan/close failure: run=%+v err=%v closed=%t exports=%d", run, err, original.closed, original.exports)
	}
	raw, readErr := os.ReadFile(filepath.Join(".nvkr/runs", prepared.run.Attempt, "lifecycle.json"))
	if readErr != nil {
		t.Fatal(readErr)
	}
	var persisted Run
	if err := canonical.UnmarshalExact(raw, &persisted); err != nil {
		t.Fatal(err)
	}
	if persisted.Status != RunFailed || persisted.Failure == nil || persisted.Failure.Code != string(e.CodeVerifyFailed) {
		t.Fatalf("scan/close failure lost its persisted coded outcome: %+v", persisted)
	}
	path, pathErr := LocalDiskOutputPath(filepath.Join(".nvkr/runs", prepared.run.Attempt), prepared.run.Expected[0].Name)
	if pathErr != nil {
		t.Fatal(pathErr)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed inspection/close exported a delivery file: %v", err)
	}
}

func TestInspectLocalDisksRejectsUnownedInputs(t *testing.T) {
	for _, mode := range []string{"non-factory result", "nil factory result", "nil Plan", "nil runtime"} {
		t.Run(mode, func(t *testing.T) {
			plan := &factory.Plan{}
			runtime := &sbom.DiskInspectionRuntime{}
			var result localExecutionResult = &factory.LocalRunResult{}
			switch mode {
			case "non-factory result":
				result = &fakeDiskExporter{}
			case "nil factory result":
				result = (*factory.LocalRunResult)(nil)
			case "nil Plan":
				plan = nil
			case "nil runtime":
				runtime = nil
			}
			views, err := inspectLocalDisks(t.Context(), plan, result, runtime)
			assertCode(t, err, e.CodeEngineCapability)
			if views != nil {
				t.Fatalf("unowned input returned installed metadata: %+v", views)
			}
		})
	}
}

func TestInspectLocalDiskOutputLoop(t *testing.T) {
	for _, test := range []struct {
		name string
		fail string
	}{
		{name: "mixed ordered outputs"}, {name: "first disk fails", fail: "first"}, {name: "second disk fails", fail: "second"},
	} {
		t.Run(test.name, func(t *testing.T) {
			outputs := []factory.LifecycleOutputPlan{
				{Name: "binary", Kind: OutputExecutable},
				{Name: "first", Kind: OutputDiskImage},
				{Name: "chart", Kind: OutputHelm},
				{Name: "second", Kind: OutputDiskImage},
			}
			var called []string
			cause := e.New(e.CodeVerifyFailed, "fixture output inspection/validation failed")
			views, err := inspectLocalDiskOutputs(t.Context(), outputs,
				func(_ context.Context, output factory.LifecycleOutputPlan) (factory.DiskInstalledInventoryDescription, error) {
					called = append(called, output.Name)
					if output.Name == test.fail {
						return factory.DiskInstalledInventoryDescription{}, cause
					}
					return factory.DiskInstalledInventoryDescription{OutputName: output.Name}, nil
				})
			wantCalls := "first,second"
			if test.fail == "first" {
				wantCalls = "first"
			}
			if strings.Join(called, ",") != wantCalls {
				t.Fatalf("inspection order=%v, want %s", called, wantCalls)
			}
			if test.fail != "" {
				assertCode(t, err, e.CodeVerifyFailed)
				if !errors.Is(err, cause) || views != nil {
					t.Fatalf("failed output returned partial views: %+v, %v", views, err)
				}
				return
			}
			if err != nil || len(views) != 2 || views[0].OutputName != "first" || views[1].OutputName != "second" {
				t.Fatalf("ordered installed views=%+v, error=%v", views, err)
			}
		})
	}
}

func TestInspectLocalDiskOutputLoopRequiresDisk(t *testing.T) {
	for _, outputs := range [][]factory.LifecycleOutputPlan{nil, {{Name: "binary", Kind: OutputExecutable}}} {
		called := false
		views, err := inspectLocalDiskOutputs(t.Context(), outputs,
			func(context.Context, factory.LifecycleOutputPlan) (factory.DiskInstalledInventoryDescription, error) {
				called = true
				return factory.DiskInstalledInventoryDescription{}, nil
			})
		assertCode(t, err, e.CodeEngineCapability)
		if called || views != nil {
			t.Fatalf("non-disk outputs invoked inspection or returned metadata: called=%t views=%+v", called, views)
		}
	}
}

func TestLocalPostInspectionFailureDiscardsInventories(t *testing.T) {
	for _, failure := range []string{"disk commit", "wrong digest", "wrong size", "wrong output", "duplicate inventory", "empty inventory"} {
		t.Run(failure, func(t *testing.T) {
			t.Chdir(t.TempDir())
			prepared, exporter := diskLifecycleFixture(t, "post-inspection-failure")
			cause := e.New(e.CodeImmutableViolation, "fixture disk commit failure")
			run, err := executeLocalWithDependencies(t.Context(), prepared, LocalOptions{
				AttemptsRoot: ".nvkr/runs", DiskInspection: &sbom.DiskInspectionRuntime{},
			}, localExecutionDependencies{
				admitLocal: func(context.Context, *factory.Plan, factory.LocalRunOptions) error { return nil },
				runFactory: func(context.Context, *factory.Plan, factory.LocalRunOptions) (localExecutionResult, error) {
					return exporter, nil
				},
				writeRecordState: writeRunRecordState,
				beginDiskCommit:  func(string) (*diskAttemptTransaction, error) { return nil, cause },
				admitInspection:  func(context.Context, *factory.Plan, *sbom.DiskInspectionRuntime) error { return nil },
				inspectDisks: func(context.Context, *factory.Plan, localExecutionResult, *sbom.DiskInspectionRuntime) ([]factory.DiskInstalledInventoryDescription, error) {
					inventory := factory.DiskInstalledInventoryDescription{
						OutputName: prepared.run.Expected[0].Name, Subject: exporter.observation,
						Packages: []sbom.InstalledDiskPackage{{Name: "fixture", Version: "1", Format: "deb"}},
					}
					switch failure {
					case "wrong digest":
						inventory.Subject.Digest = "sha256:" + strings.Repeat("e", 64)
					case "wrong size":
						inventory.Subject.Size++
					case "wrong output":
						inventory.OutputName = "sibling-image"
					case "duplicate inventory":
						return []factory.DiskInstalledInventoryDescription{inventory, inventory}, nil
					case "empty inventory":
						return nil, nil
					}
					return []factory.DiskInstalledInventoryDescription{inventory}, nil
				},
			})
			wantCode := e.CodeVerifyFailed
			if failure == "disk commit" {
				wantCode = e.CodeImmutableViolation
				if !errors.Is(err, cause) || exporter.exports != 1 {
					t.Fatalf("did not reach the post-inspection disk commit: %v, exports=%d", err, exporter.exports)
				}
			}
			assertCode(t, err, wantCode)
			if run == nil || run.Status != RunFailed || !exporter.closed || len(run.InstalledDiskInventories()) != 0 || len(run.Observed) != 0 {
				t.Fatalf("failed Run retained an inventory or output: %+v", run)
			}
			raw, readErr := os.ReadFile(filepath.Join(".nvkr/runs", prepared.run.Attempt, "lifecycle.json"))
			if readErr != nil {
				t.Fatal(readErr)
			}
			var persisted Run
			if err := canonical.UnmarshalExact(raw, &persisted); err != nil {
				t.Fatal(err)
			}
			if persisted.Failure == nil || persisted.Failure.Code != string(wantCode) || persisted.Status != RunFailed {
				t.Fatalf("persisted failure does not retain the coded outcome: %+v", persisted)
			}
		})
	}
}

func TestLocalInspectionRejectsMissingAdmissionBeforeAttemptStorage(t *testing.T) {
	for _, mode := range []string{"unadmitted runtime", "no disk output"} {
		t.Run(mode, func(t *testing.T) {
			t.Chdir(t.TempDir())
			var prepared *PreparedRun
			if mode == "no disk output" {
				definition, environment := testDefinition(t), testEnvironment()
				plan, err := Compile(t.Context(), "definition.yaml", definition, "environment.yaml", environment, "test")
				if err != nil {
					t.Fatal(err)
				}
				run, err := PrepareRun(definition, environment, plan, "rejected-inspector")
				if err != nil {
					t.Fatal(err)
				}
				prepared = &PreparedRun{plan: plan, run: run}
			} else {
				prepared, _ = diskLifecycleFixture(t, "rejected-inspector")
			}
			called := false
			run, err := executeLocalWithDependencies(t.Context(), prepared, LocalOptions{
				AttemptsRoot: ".nvkr/runs", DiskInspection: &sbom.DiskInspectionRuntime{},
			}, localExecutionDependencies{
				admitLocal: func(context.Context, *factory.Plan, factory.LocalRunOptions) error { return nil },
				runFactory: func(context.Context, *factory.Plan, factory.LocalRunOptions) (localExecutionResult, error) {
					called = true
					return nil, nil
				},
				writeRecordState: writeRunRecordState, beginDiskCommit: beginDiskAttemptTransaction,
			})
			assertCode(t, err, e.CodeEngineCapability)
			if called || run != nil {
				t.Fatal("unadmitted inspection started a build or returned a Run")
			}
			if mode == "no disk output" && !strings.Contains(err.Error(), "without a disk output") {
				t.Fatalf("non-disk Plan did not reach output admission: %v", err)
			}
			if _, err := os.Stat(".nvkr"); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("unadmitted inspector created attempt storage: %v", err)
			}
		})
	}
}

func TestLocalInspectionDryRunDoesNotAdmitRuntimeOrIssueInventory(t *testing.T) {
	for _, tt := range []struct {
		name    string
		runtime *sbom.DiskInspectionRuntime
	}{
		{name: "omitted"},
		{name: "supplied", runtime: &sbom.DiskInspectionRuntime{}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			prepared, _ := diskLifecycleFixture(t, "dry-inspection")
			original := prepared.Description()
			listed := false
			run, err := executeLocalWithDependencies(t.Context(), prepared, LocalOptions{
				AttemptsRoot: ".nvkr/runs", DryRun: true, DiskInspection: tt.runtime,
			}, localExecutionDependencies{
				admitLocal: factory.AdmitLocal,
				runFactory: func(_ context.Context, _ *factory.Plan, options factory.LocalRunOptions) (localExecutionResult, error) {
					if !options.DryRun {
						t.Fatal("dry-run invoked an executing factory")
					}
					listed = true
					return nil, nil
				},
				writeRecordState: writeRunRecordState, beginDiskCommit: beginDiskAttemptTransaction,
				admitInspection: func(context.Context, *factory.Plan, *sbom.DiskInspectionRuntime) error {
					t.Fatal("dry-run admitted an inspection runtime")
					return nil
				},
				inspectDisks: func(context.Context, *factory.Plan, localExecutionResult, *sbom.DiskInspectionRuntime) ([]factory.DiskInstalledInventoryDescription, error) {
					t.Fatal("dry-run inspected a disk")
					return nil, nil
				},
			})
			if err != nil || !listed || run == nil {
				t.Fatalf("dry-run listing: run=%v err=%v listed=%t", run, err, listed)
			}
			if run.Status != original.Status || run.Lane != LaneUnqualified ||
				run.PlanDigest != original.PlanDigest || len(run.Observed) != 0 || len(run.InstalledDiskInventories()) != 0 {
				t.Fatalf("dry-run issued execution or inspection evidence: %+v", run)
			}
			if _, err := os.Stat(".nvkr"); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("dry-run created attempt storage: %v", err)
			}
		})
	}
}

// A publishing per-output local Run finalizes from its reference release, which
// has no installed inventories, so a requested inspection is refused before work.
func TestPerOutputLocalPublicationRefusesDiskInspection(t *testing.T) {
	t.Chdir(t.TempDir())
	prepared, _ := diskLifecycleFixture(t, "per-output-inspection")
	plan := *prepared.plan
	plan.Environment = plan.Environment.Clone()
	plan.Environment.Publication = &definition.Publication{Mode: "per-output-v1"}
	prepared.plan = &plan
	_, err := executeLocalWithDependencies(t.Context(), prepared, LocalOptions{
		AttemptsRoot: ".nvkr/runs", Publish: true, DiskInspection: &sbom.DiskInspectionRuntime{},
	}, localExecutionDependencies{
		admitLocal: func(context.Context, *factory.Plan, factory.LocalRunOptions) error { return nil },
		runFactory: func(context.Context, *factory.Plan, factory.LocalRunOptions) (localExecutionResult, error) {
			t.Fatal("refused inspection reached the factory")
			return nil, nil
		},
		writeRecordState: writeRunRecordState, beginDiskCommit: beginDiskAttemptTransaction,
		admitInspection: func(context.Context, *factory.Plan, *sbom.DiskInspectionRuntime) error { return nil },
	})
	var coded *e.Error
	if !errors.As(err, &coded) || coded.Code != e.CodeEngineCapability {
		t.Fatalf("per-output local publication accepted a disk inspection: %v", err)
	}
	if _, statErr := os.Stat(".nvkr/runs"); !os.IsNotExist(statErr) {
		t.Fatal("refused inspection reserved attempt storage", statErr)
	}
}
