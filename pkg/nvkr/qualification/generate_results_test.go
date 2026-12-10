// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package qualification

import (
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/factory"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/lifecycle"
)

func resultsTarget() *definition.QualificationResults {
	return &definition.QualificationResults{GitHubEnvironment: "nvkr-results", BucketRef: "github:NVKR_RESULTS_BUCKET",
		WorkloadIdentityProviderRef: "github:NVKR_RESULTS_IDENTITY_PROVIDER", ServiceAccountRef: "github:NVKR_RESULTS_SERVICE_ACCOUNT"}
}

func resultsGenerationFixture(t *testing.T) (*factory.Plan, lifecycle.QualificationPolicy) {
	t.Helper()
	plan, policy := generationFixture(t)
	plan.Environment.QualificationResults = resultsTarget()
	var err error
	plan.EnvironmentDigest, err = plan.Environment.Digest()
	if err != nil {
		t.Fatal(err)
	}
	return plan, policy
}

func TestQualificationResultsPublishJobContract(t *testing.T) {
	plan, policy := resultsGenerationFixture(t)
	bundle, err := RenderWorkflows(t.Context(), plan, policy, "qualification.yaml")
	if err != nil {
		t.Fatal(err)
	}
	raw := bundle.files[policy.QualificationWorkflow]
	top := decodeQualificationWorkflow(t, raw)
	job, ok := top.Jobs["publish-results"]
	if !ok {
		t.Fatal("missing publish-results job")
	}
	if len(top.Jobs) != 3 || !reflect.DeepEqual(job.Needs, []string{"qualify"}) ||
		!reflect.DeepEqual(job.Permissions, map[string]string{"contents": "read", "id-token": "write"}) ||
		job.RunsOn != "ubuntu-24.04" || job.Timeout != 30 || len(job.Env) != 0 || len(job.Secrets) != 0 {
		t.Fatalf("unexpected publisher policy: %+v", job)
	}
	// Exact snapshots cover both the event admission and the absence of job-level
	// continue-on-error, registry credentials and accidental qualifier bootstrap.
	var got strings.Builder
	start := strings.Index(string(raw), "  publish-results:\n")
	got.Write(raw[start:])
	golden := "testdata/results-publish-job.golden"
	if os.Getenv("UPDATE_GOLDEN") == "1" {
		if err := os.WriteFile(golden, []byte(got.String()), 0644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if got.String() != string(want) {
		t.Fatalf("publish job differs from %s", golden)
	}
	for _, bad := range []string{"NVKR_REGISTRY", "NVKR_PIN_SOURCE", "NVKR_CI_STORAGE", "./cmd/nvkr\n", "cosign", "continue-on-error", "head_sha", "secrets: inherit"} {
		if strings.Contains(got.String(), bad) {
			t.Fatalf("publisher crossed credential or bootstrap boundary: %s", bad)
		}
	}
	steps := job.Steps
	indices := map[string]int{}
	for i, step := range steps {
		indices[step.Name] = i
	}
	if !(indices["Select outcomes before requesting store credentials"] < indices["Retain the built outcome before publishing"] &&
		indices["Retain the built outcome before publishing"] < indices["Authenticate the results store with short-lived OIDC"] &&
		indices["Authenticate the results store with short-lived OIDC"] < indices["Publish the selected outcome records"]) {
		t.Fatal("selection/retention/auth/publication order changed")
	}
	for _, missing := range []string{"", "NVKR_RESULTS_BUCKET", "NVKR_RESULTS_IDENTITY_PROVIDER", "NVKR_RESULTS_SERVICE_ACCOUNT"} {
		t.Run("runtime configuration "+missing, func(t *testing.T) {
			var guard string
			for _, step := range job.Steps {
				if step.Name == "Admit results store configuration" {
					guard = step.Run
				}
			}
			if guard == "" {
				t.Fatal("missing runtime configuration admission")
			}
			cmd := exec.CommandContext(t.Context(), "bash", "-c", guard)
			cmd.Env = append(os.Environ(), "NVKR_RESULTS_BUCKET=synthetic-bucket", "NVKR_RESULTS_IDENTITY_PROVIDER=synthetic-provider", "NVKR_RESULTS_SERVICE_ACCOUNT=synthetic-account")
			if missing != "" {
				cmd.Env = append(cmd.Env, missing+"=")
			}
			output, err := cmd.CombinedOutput()
			if missing == "" {
				if err != nil {
					t.Fatalf("valid runtime configuration: %v", err)
				}
				return
			}
			exit, ok := err.(*exec.ExitError)
			if !ok || exit.ExitCode() != 2 || !strings.Contains(string(output), "[NVKR-E-USAGE]") || !strings.Contains(string(output), "Qualification verdict unaffected.") || strings.Contains(string(output), "synthetic-") {
				t.Fatalf("unsafe configuration refusal: %v: %s", err, output)
			}
		})
	}
	t.Run("register only the cleanup locator", func(t *testing.T) {
		var registration qualificationWorkflowStep
		for _, step := range job.Steps {
			if step.Name == "Register the credential file for post-job cleanup" {
				registration = step
			}
		}
		if registration.If != "${{ always() && steps.results-auth.outputs.credentials_file_path != '' }}" || registration.Run == "" {
			t.Fatal("cleanup registration does not cover an auth failure after file creation")
		}
		root := t.TempDir()
		output := filepath.Join(root, "env")
		credentials := filepath.Join(root, "synthetic-credential.json")
		cmd := exec.CommandContext(t.Context(), "bash", "-c", registration.Run)
		cmd.Env = append(os.Environ(), "GITHUB_ENV="+output, "CREDENTIALS_FILE="+credentials)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("cleanup registration: %v: %s", err, out)
		}
		raw, err := os.ReadFile(output)
		if err != nil {
			t.Fatal(err)
		}
		if string(raw) != "GOOGLE_GHA_CREDS_PATH="+credentials+"\n" {
			t.Fatalf("unexpected exported environment: %s", raw)
		}
	})
	// Execute the real generated report shell, including a missing outcome. Its
	// attempt must survive re-running only failed jobs, independently of publish.
	for _, exists := range []bool{false, true} {
		t.Run(map[bool]string{false: "not written", true: "written"}[exists], func(t *testing.T) {
			root := t.TempDir()
			if exists {
				name := filepath.Join(root, ".nvkr/qualification-outcome/outcome-7.json")
				if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(name, []byte("synthetic outcome"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			var report string
			for _, step := range top.Jobs["qualify"].Steps {
				if step.ID == "outcome" {
					report = step.Run
				}
			}
			output := filepath.Join(root, "outputs")
			cmd := exec.CommandContext(t.Context(), "bash", "-c", report)
			cmd.Dir = root
			cmd.Env = append(os.Environ(), "GITHUB_RUN_ATTEMPT=7", "GITHUB_OUTPUT="+output)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("report: %v: %s", err, out)
			}
			data, err := os.ReadFile(output)
			if err != nil {
				t.Fatal(err)
			}
			if string(data) != "attempt=7\nwritten="+map[bool]string{false: "false", true: "true"}[exists]+"\n" {
				t.Fatalf("wrong attempt report: %s", data)
			}
		})
	}
}

func TestQualificationResultsPublishAdmission(t *testing.T) {
	original, originalPolicy := resultsGenerationFixture(t)
	for _, tc := range []struct {
		name string
		edit func(*factory.Plan, *lifecycle.QualificationPolicy)
		code e.Code
	}{
		{"enabled", func(*factory.Plan, *lifecycle.QualificationPolicy) {}, ""},
		{"outside definition groups", func(p *factory.Plan, _ *lifecycle.QualificationPolicy) { p.DefinitionPath = "examples/example.yaml" }, e.CodeEngineCapability},
		{"no group", func(p *factory.Plan, _ *lifecycle.QualificationPolicy) {
			p.DefinitionPath = "inputs/definitions/example.yaml"
		}, e.CodeEngineCapability},
		{"invalid group", func(p *factory.Plan, _ *lifecycle.QualificationPolicy) {
			p.DefinitionPath = "inputs/definitions/Invalid/example.yaml"
		}, e.CodeUsage},
		{"development", func(p *factory.Plan, _ *lifecycle.QualificationPolicy) { p.Environment.GitHubDevelopment = true }, e.CodeEngineCapability},
		{"missing auth", func(p *factory.Plan, _ *lifecycle.QualificationPolicy) { delete(p.Actions, "results-auth") }, e.CodeUnpinnedSource},
		{"unpinned auth", func(p *factory.Plan, _ *lifecycle.QualificationPolicy) {
			a := p.Actions["results-auth"]
			a.SHA = "v3"
			p.Actions["results-auth"] = a
		}, e.CodeUnpinnedSource},
		{"foreign auth", func(p *factory.Plan, _ *lifecycle.QualificationPolicy) {
			a := p.Actions["results-auth"]
			a.Repo = "example/auth"
			p.Actions["results-auth"] = a
		}, e.CodeEngineCapability},
		{"unsupported auth major", func(p *factory.Plan, _ *lifecycle.QualificationPolicy) {
			a := p.Actions["results-auth"]
			a.Version = "v4.0.0"
			p.Actions["results-auth"] = a
		}, e.CodeEngineCapability},
	} {
		t.Run(tc.name, func(t *testing.T) {
			copyPlan := *original
			copyPlan.Environment = original.Environment.Clone()
			copyPlan.Actions = maps.Clone(original.Actions)
			plan, policy := &copyPlan, originalPolicy
			tc.edit(plan, &policy)
			bundle, err := RenderWorkflows(t.Context(), plan, policy, "qualification.yaml")
			if tc.code == "" {
				if err != nil || bundle == nil {
					t.Fatalf("render: %v", err)
				}
				return
			}
			requireCode(t, err, tc.code)
			if bundle != nil {
				t.Fatal("refused capability returned partial workflows")
			}
		})
	}
}
