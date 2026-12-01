// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/lifecycle"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/testresults"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/validationplan"
	"github.com/urfave/cli/v2"
)

const planTestReference = "registry.example.test/nvkr/releases@sha256:" +
	"1111111111111111111111111111111111111111111111111111111111111111"

func planCLI(plan validationPlanner, writer io.Writer) *cli.App {
	return planCLIWithLocal(plan, generateLocalValidationPlan, writer)
}

func planCLIWithLocal(plan validationPlanner, local localValidationPlanner, writer io.Writer) *cli.App {
	command := &cli.Command{Name: "release", Subcommands: []*cli.Command{releaseValidationPlanCmdWith(plan, local)}}
	configureCommandUsage(command)
	return &cli.App{Commands: []*cli.Command{command}, Writer: writer, ErrWriter: io.Discard}
}

func samplePlan() *validationplan.Plan {
	return &validationplan.Plan{
		SchemaVersion: validationplan.SchemaVersion, QualificationAuthority: validationplan.AuthorityNone,
		Release: validationplan.ReleaseRef{Reference: planTestReference},
		Targets: []validationplan.Target{{
			ID: "e2e/a", Executor: "nvke-e2e-gotest", Source: validationplan.Source{Planner: "p"},
			Inputs: validationplan.Inputs{
				Suite: "nvke/e2e", TestEnv: "env",
				Components: map[string]validationplan.Component{"c": {Version: "v1", Origin: validationplan.OriginResolved}},
			},
		}},
	}
}

func planArgs(extra ...string) []string {
	return append([]string{"nvkr", "release", "validation-plan",
		"--reference", planTestReference, "--policy", "policy.yaml", "--planners", "planners"}, extra...)
}

func TestReleaseValidationPlanForwardsFlagsAndWritesThePlan(t *testing.T) {
	var got validationplan.GenerateRequest
	var output bytes.Buffer
	app := planCLI(func(_ context.Context, req validationplan.GenerateRequest, _ lifecycle.QualificationRuntimeOptions) (*validationplan.Plan, error) {
		got = req
		return samplePlan(), nil
	}, &output)
	err := app.RunContext(t.Context(), planArgs("--planner-var", "p.root=./tree", "--planner-var", "p.os-image-amd64=https://x.example.test/a", "--planner-var", "q.k=v"))
	if err != nil {
		t.Fatal(err)
	}
	if got.Reference != planTestReference || got.Policy != "policy.yaml" || got.PlannersDir != "planners" {
		t.Fatalf("request = %+v", got)
	}
	if len(got.Vars["p"]) != 2 || got.Vars["p"]["root"] != "./tree" || got.Vars["q"]["k"] != "v" {
		t.Fatalf("vars = %v", got.Vars)
	}
	if !strings.HasSuffix(output.String(), "\n") || !strings.Contains(output.String(), `"qualificationAuthority":"none"`) {
		t.Fatalf("output = %q", output.String())
	}
}

func TestReleaseValidationPlanKeepsACommaSeparatedPlannerValueInOneArgument(t *testing.T) {
	var got validationplan.GenerateRequest
	var output bytes.Buffer
	app := planCLI(func(_ context.Context, req validationplan.GenerateRequest, _ lifecycle.QualificationRuntimeOptions) (*validationplan.Plan, error) {
		got = req
		return samplePlan(), nil
	}, &output)
	both := "os-image-amd64=https://images.example.test/a.qcow2,os-image-arm64=https://images.example.test/b.qcow2"
	if err := app.RunContext(t.Context(), planArgs("--planner-var", "nvke-qualify.overrides="+both)); err != nil {
		t.Fatal(err)
	}
	if got.Vars["nvke-qualify"]["overrides"] != both {
		t.Fatalf("overrides = %q, want both assignments in one value", got.Vars["nvke-qualify"]["overrides"])
	}
}

func TestReleaseValidationPlanWritesAFileWithOut(t *testing.T) {
	out := filepath.Join(t.TempDir(), "plan.json")
	var output bytes.Buffer
	app := planCLI(func(context.Context, validationplan.GenerateRequest, lifecycle.QualificationRuntimeOptions) (*validationplan.Plan, error) {
		return samplePlan(), nil
	}, &output)
	if err := app.RunContext(t.Context(), planArgs("--plan-out", out)); err != nil {
		t.Fatal(err)
	}
	if output.Len() != 0 {
		t.Fatalf("standard output = %q, want nothing when --plan-out is given", output.String())
	}
	raw, err := os.ReadFile(out)
	if err != nil || !strings.Contains(string(raw), `"schemaVersion":"nvkr.dev/validation-plan/v1"`) {
		t.Fatalf("file = %q, %v", raw, err)
	}
}

func TestReleaseValidationPlanWritesEachPlannersPlanBesideThePlan(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "planner-out")
	out := filepath.Join(t.TempDir(), "plan.json")
	own, err := validationplan.NewPlannerPlan("p", map[string]string{"b": "2", "a": "1"})
	if err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	app := planCLI(func(context.Context, validationplan.GenerateRequest, lifecycle.QualificationRuntimeOptions) (*validationplan.Plan, error) {
		plan := samplePlan()
		plan.PlannerPlans = []validationplan.PlannerPlan{own}
		return plan, nil
	}, &output)
	if err := app.RunContext(t.Context(), planArgs("--planner-out", dir, "--plan-out", out)); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "p.json"))
	if err != nil || string(raw) != `{"a":"1","b":"2"}`+"\n" {
		t.Fatalf("planner plan file = %q, %v", raw, err)
	}
	planRaw, err := os.ReadFile(out)
	if err != nil || strings.Contains(string(planRaw), `"plans"`) || strings.Contains(string(planRaw), `"a":"1"`) {
		t.Fatalf("the plan carries the planner plan: %q, %v", planRaw, err)
	}
}

func TestReleaseValidationPlanWritesNoPlannerPlansWhenPlanningFails(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "planner-out")
	var output bytes.Buffer
	app := planCLI(func(context.Context, validationplan.GenerateRequest, lifecycle.QualificationRuntimeOptions) (*validationplan.Plan, error) {
		return nil, e.New(e.CodeVerifyFailed, "release did not authenticate")
	}, &output)
	if err := app.RunContext(t.Context(), planArgs("--planner-out", dir)); cliErrorCode(err) != e.CodeVerifyFailed {
		t.Fatalf("error = %v, want the planner's code", err)
	}
	if _, statErr := os.Stat(dir); !os.IsNotExist(statErr) {
		t.Fatalf("a failed plan left a directory: %v", statErr)
	}
}

func TestReleaseValidationPlanAdmitsBeforeWork(t *testing.T) {
	tests := []struct {
		name string
		args []string
	}{
		{"no reference", []string{"nvkr", "release", "validation-plan", "--policy", "p", "--planners", "d"}},
		{"no policy", []string{"nvkr", "release", "validation-plan", "--reference", planTestReference, "--planners", "d"}},
		{"no planners directory", []string{"nvkr", "release", "validation-plan", "--reference", planTestReference, "--policy", "p"}},
		{"a validation profile", planArgs("--config", "profile.json")},
		{"a workspace", planArgs("--workspace", "w")},
		{"a check name", append(planArgs(), "cluster-conformance")},
		{"an empty plan-out", planArgs("--plan-out", " ")},
		{"an empty planner output directory", planArgs("--planner-out", " ")},
		{"a planner var with no planner", planArgs("--planner-var", "k=v")},
		{"a planner var with no value", planArgs("--planner-var", "p.k=")},
		{"a planner var with no equals", planArgs("--planner-var", "p.k")},
		{"a planner var given twice", planArgs("--planner-var", "p.k=1", "--planner-var", "p.k=2")},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			called := false
			var output bytes.Buffer
			app := planCLI(func(context.Context, validationplan.GenerateRequest, lifecycle.QualificationRuntimeOptions) (*validationplan.Plan, error) {
				called = true
				return samplePlan(), nil
			}, &output)
			err := app.RunContext(t.Context(), tc.args)
			if cliErrorCode(err) != e.CodeUsage || called || output.Len() != 0 {
				t.Fatalf("invalid input reached work: called=%v output=%q error=%v", called, output.String(), err)
			}
		})
	}
}

func TestReleaseValidationPlanWritesNothingWhenPlanningFails(t *testing.T) {
	out := filepath.Join(t.TempDir(), "plan.json")
	var output bytes.Buffer
	app := planCLI(func(context.Context, validationplan.GenerateRequest, lifecycle.QualificationRuntimeOptions) (*validationplan.Plan, error) {
		return nil, e.New(e.CodeVerifyFailed, "release did not authenticate")
	}, &output)
	err := app.RunContext(t.Context(), planArgs("--plan-out", out))
	if cliErrorCode(err) != e.CodeVerifyFailed {
		t.Fatalf("error = %v, want the planner's code", err)
	}
	if output.Len() != 0 {
		t.Fatalf("output = %q", output.String())
	}
	if _, statErr := os.Stat(out); !os.IsNotExist(statErr) {
		t.Fatalf("a failed plan left a file: %v", statErr)
	}
}

func TestReleaseValidationPlanRefusesAPlanThatClaimsAuthority(t *testing.T) {
	var output bytes.Buffer
	app := planCLI(func(context.Context, validationplan.GenerateRequest, lifecycle.QualificationRuntimeOptions) (*validationplan.Plan, error) {
		claimed := samplePlan()
		claimed.QualificationAuthority = "qualified"
		return claimed, nil
	}, &output)
	err := app.RunContext(t.Context(), planArgs())
	if err == nil || output.Len() != 0 {
		t.Fatalf("a plan claiming authority was printed: %q, %v", output.String(), err)
	}
}

func TestReleaseValidationPlanLocalRunForwardsAndNeedsNoPolicyOrReference(t *testing.T) {
	var got validationplan.LocalRequest
	hostedCalled := false
	var output bytes.Buffer
	app := planCLIWithLocal(
		func(context.Context, validationplan.GenerateRequest, lifecycle.QualificationRuntimeOptions) (*validationplan.Plan, error) {
			hostedCalled = true
			return samplePlan(), nil
		},
		func(_ context.Context, req validationplan.LocalRequest) (*validationplan.Plan, error) {
			got = req
			return samplePlan(), nil
		}, &output)
	err := app.RunContext(t.Context(), []string{"nvkr", "release", "validation-plan", "--local-run", ".nvkr/runs/a", "--planners", "planners", "--planner-var", "p.k=v"})
	if err != nil {
		t.Fatal(err)
	}
	if hostedCalled {
		t.Fatal("the published-release path ran for a local Run")
	}
	if got.AttemptDir != ".nvkr/runs/a" || got.PlannersDir != "planners" || got.Vars["p"]["k"] != "v" {
		t.Fatalf("request = %+v", got)
	}
	if !strings.Contains(output.String(), `"qualificationAuthority":"none"`) {
		t.Fatalf("output = %q", output.String())
	}
}

func TestReleaseValidationPlanLocalRunAdmitsBeforeWork(t *testing.T) {
	tests := []struct {
		name string
		args []string
	}{
		{"a local Run with a reference", []string{"nvkr", "release", "validation-plan", "--local-run", "r", "--reference", planTestReference, "--planners", "d"}},
		{"a local Run with a policy", []string{"nvkr", "release", "validation-plan", "--local-run", "r", "--policy", "p", "--planners", "d"}},
		{"an empty local Run path", []string{"nvkr", "release", "validation-plan", "--local-run", " ", "--planners", "d"}},
		{"a local Run without planners", []string{"nvkr", "release", "validation-plan", "--local-run", "r"}},
		{"no source at all", []string{"nvkr", "release", "validation-plan", "--planners", "d"}},
		{"a reference without a policy", []string{"nvkr", "release", "validation-plan", "--reference", planTestReference, "--planners", "d"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			called := false
			var output bytes.Buffer
			app := planCLIWithLocal(
				func(context.Context, validationplan.GenerateRequest, lifecycle.QualificationRuntimeOptions) (*validationplan.Plan, error) {
					called = true
					return samplePlan(), nil
				},
				func(context.Context, validationplan.LocalRequest) (*validationplan.Plan, error) {
					called = true
					return samplePlan(), nil
				}, &output)
			err := app.RunContext(t.Context(), tc.args)
			if cliErrorCode(err) != e.CodeUsage || called || output.Len() != 0 {
				t.Fatalf("invalid input reached work: called=%v output=%q error=%v", called, output.String(), err)
			}
		})
	}
}

func TestReleaseValidationPlanRefusesOverlappingOutputsBeforeWriting(t *testing.T) {
	dir := t.TempDir()
	own, err := validationplan.NewPlannerPlan("p", map[string]string{"k": "v"})
	if err != nil {
		t.Fatal(err)
	}
	run := func(planOut string) error {
		var output bytes.Buffer
		app := planCLI(func(context.Context, validationplan.GenerateRequest, lifecycle.QualificationRuntimeOptions) (*validationplan.Plan, error) {
			plan := samplePlan()
			plan.PlannerPlans = []validationplan.PlannerPlan{own}
			return plan, nil
		}, &output)
		return app.RunContext(t.Context(), planArgs("--planner-out", dir, "--plan-out", planOut))
	}
	for name, planOut := range map[string]string{
		"the same path":          filepath.Join(dir, "p.json"),
		"another spelling of it": filepath.Join(dir, ".", "sub", "..", "p.json"),
	} {
		if err := run(planOut); cliErrorCode(err) != e.CodeUsage {
			t.Errorf("%s: error = %v, want a usage error", name, err)
		}
		if _, statErr := os.Stat(filepath.Join(dir, "p.json")); !os.IsNotExist(statErr) {
			t.Errorf("%s: a refused run wrote the planner plan: %v", name, statErr)
		}
	}
	if err := run(filepath.Join(t.TempDir(), "plan.json")); err != nil {
		t.Fatalf("separate paths failed: %v", err)
	}
}

func TestReleaseValidationPlanPrintsNothingWhenCanceledAfterPlanning(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	var output bytes.Buffer
	app := planCLI(func(context.Context, validationplan.GenerateRequest, lifecycle.QualificationRuntimeOptions) (*validationplan.Plan, error) {
		cancel()
		return samplePlan(), nil
	}, &output)
	if err := app.RunContext(ctx, planArgs()); cliErrorCode(err) != e.CodeTimeout || output.Len() != 0 {
		t.Fatalf("a canceled run printed %q, error = %v", output.String(), err)
	}
}

func TestValidateNoLongerTakesPlanFlags(t *testing.T) {
	for _, flag := range []string{"--plan", "--reference", "--policy", "--local-run", "--planners", "--planner-var", "--planner-out", "--plan-out"} {
		t.Run(flag, func(t *testing.T) {
			ran := false
			run := func(context.Context, string, string, lifecycle.QualificationRuntimeOptions) ([]testresults.Output, error) {
				ran = true
				return nil, nil
			}
			command := cmdValidateWithRunner(run)
			configureCommandUsage(command)
			args := []string{"nvkr", "validate", "--config", "profile.json", flag}
			if flag != "--plan" {
				args = append(args, "x")
			}
			app := &cli.App{Commands: []*cli.Command{command}, Writer: io.Discard, ErrWriter: io.Discard}
			if err := app.RunContext(t.Context(), args); err == nil || ran {
				t.Fatalf("validate accepted %s: ran=%v error=%v", flag, ran, err)
			}
		})
	}
}
