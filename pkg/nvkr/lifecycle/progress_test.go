// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/factory"
)

func TestLocalProgressReconcilesOwningReturnedRun(t *testing.T) {
	for _, mode := range []string{"success", "dry-run", "factory failure", "observation failure", "canceled", "cleanup failure", "record failure"} {
		t.Run(mode, func(t *testing.T) {
			t.Chdir(t.TempDir())
			prepared, exporter := diskLifecycleFixture(t, "progress")
			monitor, err := NewProgress(prepared)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			deps := localExecutionDependencies{admitLocal: func(context.Context, *factory.Plan, factory.LocalRunOptions) error { return nil },
				runFactory: func(_ context.Context, _ *factory.Plan, options factory.LocalRunOptions) (localExecutionResult, error) {
					if mode == "factory failure" {
						return nil, e.New(e.CodeBuildFailed, "private provider text")
					}
					if mode == "canceled" {
						cancel()
						return nil, e.Wrap(e.CodeTimeout, ctx.Err(), "private canceled text")
					}
					if options.DryRun {
						return nil, nil
					}
					if mode == "observation failure" {
						exporter.err = e.New(e.CodeVerifyFailed, "private observation text")
					}
					return exporter, nil
				}, writeRecordState: writeRunRecordState, beginDiskCommit: beginDiskAttemptTransaction}
			if mode == "cleanup failure" {
				deps.beginDiskCommit = func(workspace string) (*diskAttemptTransaction, error) {
					transaction, err := beginDiskAttemptTransaction(workspace)
					if err != nil {
						return nil, err
					}
					transaction.unlink = func(int, string, int) error { return errors.New("private marker failure") }
					return transaction, nil
				}
			}
			if mode == "record failure" {
				deps.writeRecordState = func(context.Context, string, *Run) (bool, error) {
					return false, e.New(e.CodeImmutableViolation, "private record failure")
				}
			}
			run, err := executeLocalWithDependencies(ctx, prepared, LocalOptions{AttemptsRoot: ".nvkr/runs", DryRun: mode == "dry-run", Progress: monitor}, deps)
			got := monitor.Snapshot()
			if got.Attempt != "progress" || len(got.Outputs) != len(prepared.run.Expected) {
				t.Fatal("progress changed frozen requirements")
			}
			if run == nil {
				if got.Status != "unavailable" || got.RecordAvailable {
					t.Fatalf("nil return manufactured Run: %+v", got)
				}
			} else {
				if got.Status != run.Status || got.Lane != run.Lane || got.RecordAvailable != (mode != "dry-run") {
					t.Fatalf("returned Run differs from snapshot: Run=%+v snapshot=%+v", run, got)
				}
				observed := 0
				for _, output := range got.Outputs {
					if output.State == "observed" {
						observed++
					}
				}
				if observed != len(run.Observed) {
					t.Fatalf("partial telemetry survived final result: observed=%d want=%d", observed, len(run.Observed))
				}
			}
			if (err != nil) != (got.FailureCode != "") {
				t.Fatalf("error code lost: %v snapshot=%+v", err, got)
			}
			if err != nil {
				var coded *e.Error
				if !errors.As(err, &coded) || got.FailureCode != string(coded.Code) {
					t.Fatalf("owner code differs from final progress: %v snapshot=%+v", err, got)
				}
			}
			if got.CleanupIncomplete != (mode == "cleanup failure") {
				t.Fatalf("cleanup status lost: %+v", got)
			}
			if mode == "dry-run" {
				if got.Status != RunPending || got.Mode != "dry-run" {
					t.Fatal("dry-run became completed execution")
				}
				for _, operation := range got.Operations {
					if operation.State == "running" || operation.State == "completed" {
						t.Fatal("dry-run claimed live work")
					}
				}
			}
			for _, activity := range got.Activity {
				if activity.Text == "private provider text" {
					t.Fatal("raw provider text leaked")
				}
			}
		})
	}
}

func TestPreparedProgressConcurrentCopies(t *testing.T) {
	t.Chdir(t.TempDir())
	prepared, _ := diskLifecycleFixture(t, "concurrent")
	copyPrepared := *prepared
	var group sync.WaitGroup
	for range 8 {
		group.Go(func() {
			monitor, err := NewProgress(&copyPrepared)
			if err != nil {
				t.Error(err)
				return
			}
			monitor.Start("local")
			monitor.Finish("complete", LaneUnqualified, nil, "", true, false)
			monitor.SetPhase("late")
			if monitor.Snapshot().Phase == "late" {
				t.Error("late update changed terminal monitor")
			}
		})
	}
	group.Go(func() {
		_, err := executeLocalWithDependencies(t.Context(), prepared, LocalOptions{AttemptsRoot: ".nvkr/runs", DryRun: true}, localExecutionDependencies{
			admitLocal: func(context.Context, *factory.Plan, factory.LocalRunOptions) error { return nil },
			runFactory: func(context.Context, *factory.Plan, factory.LocalRunOptions) (localExecutionResult, error) {
				return nil, nil
			},
			writeRecordState: writeRunRecordState, beginDiskCommit: beginDiskAttemptTransaction,
		})
		if err != nil {
			t.Error(err)
		}
	})
	group.Wait()
}

func TestPreparedProgressAdmissionPrecedence(t *testing.T) {
	prepared, _ := diskLifecycleFixture(t, "valid")
	plan := prepared.plan
	plan.SchemaVersion = "invalid"
	var source *factory.ProgressSource
	_, err := prepareRun(plan.Definition, plan.Environment, plan, "INVALID ATTEMPT", &source)
	var coded *e.Error
	if !errors.As(err, &coded) || coded.Code != e.CodeUsage || source != nil {
		t.Fatalf("attempt precedence: source=%v error=%v", source, err)
	}
	other := plan.Definition
	other.Metadata.Name = "different-definition"
	_, err = prepareRun(other, plan.Environment, plan, "valid", &source)
	if !errors.As(err, &coded) || coded.Code != e.CodeUnverifiedRef || source != nil {
		t.Fatalf("input binding precedence: source=%v error=%v", source, err)
	}
	_, err = prepareRun(plan.Definition, plan.Environment, plan, "valid", &source)
	if !errors.As(err, &coded) || coded.Code != e.CodeInvalidCatalog || source != nil {
		t.Fatalf("schema admission: source=%v error=%v", source, err)
	}
}

func TestCompileProgressCompositeEnvironmentPrecedesMissingMember(t *testing.T) {
	repo, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	composite, err := os.ReadFile(filepath.Join(repo, "inputs/definitions/nvke/nvke.composite.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	environment, err := os.ReadFile(filepath.Join(repo, "inputs/environments/github-development.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	environment = []byte(strings.Replace(string(environment), "apiVersion: nvkr.dev/environment/v1", "apiVersion: invalid.example/environment/v1", 1))
	t.Chdir(t.TempDir())
	if err := os.WriteFile("composite.yaml", composite, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("environment.yaml", environment, 0o600); err != nil {
		t.Fatal(err)
	}
	_, rawErr := CompileFiles(t.Context(), "composite.yaml", "environment.yaml", "test")
	monitor, progressErr := CompileProgressFiles(t.Context(), "composite.yaml", "environment.yaml", "test")
	var rawCode, progressCode *e.Error
	if monitor != nil || !errors.As(rawErr, &rawCode) || !errors.As(progressErr, &progressCode) || rawCode.Code != progressCode.Code || rawErr.Error() != progressErr.Error() {
		t.Fatalf("admission changed: raw=%v progress=%v monitor=%v", rawErr, progressErr, monitor)
	}
	if rawCode.Code != e.CodeInvalidCatalog || !strings.Contains(rawErr.Error(), "environment has unsupported apiVersion") {
		t.Fatalf("wrong environment rejection: %v", rawErr)
	}
}

func TestPreparedProgressLaneAndSourceAdmission(t *testing.T) {
	prepared, _ := diskLifecycleFixture(t, "lane")
	monitor, err := NewProgress(prepared)
	if err != nil {
		t.Fatal(err)
	}
	if got := monitor.Snapshot().Lane; got != prepared.run.Lane {
		t.Fatalf("monitor lane %q want prepared Run lane %q", got, prepared.run.Lane)
	}
	hand := &PreparedRun{plan: prepared.plan, run: prepared.run}
	monitor, err = NewProgress(hand)
	var coded *e.Error
	if monitor != nil || !errors.As(err, &coded) || coded.Code != e.CodeUsage || err.Error() != "[NVKR-E-USAGE] progress requires a prepared Run" {
		t.Fatalf("zero-source PreparedRun: monitor=%v err=%v", monitor, err)
	}
}

func TestPreparedProgressAllocationBudget(t *testing.T) {
	prepared, _ := diskLifecycleFixture(t, "budget")
	allocs := testing.AllocsPerRun(3, func() {
		if _, err := NewProgress(prepared); err != nil {
			t.Fatal(err)
		}
	})
	// Detached projection measured about 57 allocations here (about 60 under the race
	// detector); a restored raw opening used about 7,250. The ceiling is a multiple
	// of the measurement and still far below that control.
	t.Logf("prepared monitor allocations: %.0f", allocs)
	if allocs > 500 {
		t.Fatalf("prepared monitor used %.0f allocations, limit 500", allocs)
	}
}

func TestLocalProgressUnknownBindingDoesNotAffectExecution(t *testing.T) {
	t.Chdir(t.TempDir())
	prepared, exporter := diskLifecycleFixture(t, "actual")
	monitor, err := factory.NewProgress(prepared.plan, "other")
	if err != nil {
		t.Fatal(err)
	}
	run, err := executeLocalWithDependencies(t.Context(), prepared, LocalOptions{AttemptsRoot: ".nvkr/runs", Progress: monitor}, localExecutionDependencies{
		admitLocal: func(context.Context, *factory.Plan, factory.LocalRunOptions) error { return nil }, runFactory: func(context.Context, *factory.Plan, factory.LocalRunOptions) (localExecutionResult, error) {
			return exporter, nil
		},
		writeRecordState: writeRunRecordState, beginDiskCommit: beginDiskAttemptTransaction,
	})
	if err != nil || run.Status != RunComplete {
		t.Fatalf("optional telemetry changed admission: %v", err)
	}
	got := monitor.Snapshot()
	if !got.StartedAt.IsZero() || len(got.Activity) != 0 || got.Status != "pending" {
		t.Fatal("unknown binding accepted telemetry")
	}
	if _, err := NewProgress(nil); err == nil {
		t.Fatal("nil prepared accepted")
	}
}
