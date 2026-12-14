// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestDiskCompletionReportingPreservesOwnerResult(t *testing.T) {
	for _, mode := range []string{"committed then canceled", "failure then canceled", "owning timeout"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var primary error
			wantStatus, wantResult := 0, "completed"
			switch mode {
			case "failure then canceled":
				primary = e.New(e.CodeVerifyFailed, "exact owning failure")
				wantStatus, wantResult = 22, "failed"
			case "owning timeout":
				primary = e.Wrap(e.CodeTimeout, context.DeadlineExceeded, "exact owning deadline")
				wantStatus, wantResult = 31, "failed"
			}
			var stdout, stderr bytes.Buffer
			options := GitHubStepOptions{Stdout: &stdout, Stderr: &stderr, SummaryPath: filepath.Join(t.TempDir(), "summary.md")}
			err := reportGitHubDiskCompletion(ctx, options, "Complete disk", func(operationCtx context.Context) error {
				if operationCtx != ctx {
					t.Fatal("completion did not receive its original context")
				}
				cancel()
				return primary
			})
			if err != primary || GitHubStepExitCode(err) != wantStatus {
				t.Fatalf("reporter replaced the owning result: got %v, want %v", err, primary)
			}
			if mode == "owning timeout" && !errors.Is(err, context.DeadlineExceeded) {
				t.Fatal("owning timeout cause lost")
			}
			summary, readErr := os.ReadFile(options.SummaryPath)
			if readErr != nil {
				t.Fatal(readErr)
			}
			if !strings.Contains(string(summary), fmt.Sprintf("| %s | %d |", wantResult, wantStatus)) || !strings.Contains(string(summary), "Complete disk") {
				t.Fatalf("summary differs from owning result: %s", summary)
			}
			if primary == nil {
				if !strings.Contains(stdout.String(), "Completed: Complete disk") || stderr.Len() != 0 {
					t.Fatalf("committed operation mislabeled: stdout=%s stderr=%s", &stdout, &stderr)
				}
			} else if strings.Contains(stdout.String(), "Completed:") || !strings.Contains(stderr.String(), fmt.Sprintf("at Complete disk (exit %d,", wantStatus)) {
				t.Fatalf("owning failure diagnostics lost: stdout=%s stderr=%s", &stdout, &stderr)
			}
		})
	}
}

func TestGitHubDiskDiagnosticsAndDeadlineSemantics(t *testing.T) {
	for _, platform := range []string{"linux/amd64", "linux/arm64"} {
		plan := arcTestPlan(t, platform)
		bundle, err := RenderGitHub(t.Context(), plan)
		if err != nil {
			t.Fatal(err)
		}
		stages, _, err := githubStages(plan)
		if err != nil {
			t.Fatal(err)
		}
		var stage githubStage
		for _, candidate := range stages {
			if candidate.DiskOutput != "" {
				stage = candidate
			}
		}
		for _, mutation := range []string{"valid", "missing", "duplicate", "always upload", "substituted readiness output", "workspace path", "substituted route output", "long retention", "ambient credentials", "unbounded upload", "changed upload duration", "late upload", "outer equals inner"} {
			t.Run(platform+"/"+mutation, func(t *testing.T) {
				steps := decodeGitHubWorkflow(t, expandedGitHubWorkflow(t, bundle)).Jobs[stage.ID].Steps
				index := slices.IndexFunc(steps, func(s githubStep) bool { return s.Name == "Upload failed Packer diagnostics" })
				if index < 0 {
					t.Fatal("no diagnostic upload")
				}
				switch mutation {
				case "missing":
					steps = slices.Delete(steps, index, index+1)
				case "duplicate":
					steps = append(steps, steps[index])
				case "always upload":
					steps[index].If = "${{ always() }}"
				case "substituted readiness output":
					steps[index].If = "${{ failure() && steps.other.outputs.packer_diagnostics != '' }}"
				case "workspace path":
					steps[index].With["path"] = "."
				case "substituted route output":
					steps[index].With["path"] = "${{ steps.other.outputs.packer_diagnostics }}"
				case "long retention":
					steps[index].With["retention-days"] = "90"
				case "ambient credentials":
					steps[index].Env = map[string]string{"TOKEN": "${{ secrets.TOKEN }}"}
				case "unbounded upload":
					steps[index].TimeoutMinutes = 0
				case "changed upload duration":
					steps[index].TimeoutMinutes = githubDiskDiagnosticUploadMinutes + 1
				case "late upload":
					steps[index-1], steps[index] = steps[index], steps[index-1]
				case "outer equals inner":
					steps[index-1].TimeoutMinutes = int(stage.diskExecutionBudget / time.Minute)
				}
				err := validateGitHubStageExecution(plan, stage, steps)
				if mutation == "valid" {
					if err != nil {
						t.Fatal(err)
					}
				} else {
					assertFactoryErrorCode(t, err, e.CodeEngineCapability)
				}
			})
		}
	}
}
