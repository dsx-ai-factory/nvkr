// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/lifecycle"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/validationplan"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/validationplan/builtin"
	"github.com/urfave/cli/v2"
)

type validationPlanner func(context.Context, validationplan.GenerateRequest, lifecycle.QualificationRuntimeOptions) (*validationplan.Plan, error)

type localValidationPlanner func(context.Context, validationplan.LocalRequest) (*validationplan.Plan, error)

func generateValidationPlan(ctx context.Context, req validationplan.GenerateRequest, options lifecycle.QualificationRuntimeOptions) (*validationplan.Plan, error) {
	return validationplan.Generate(ctx, req, builtin.Planners(), options)
}

func generateLocalValidationPlan(ctx context.Context, req validationplan.LocalRequest) (*validationplan.Plan, error) {
	return validationplan.GenerateLocal(ctx, req, builtin.Planners())
}

// releaseValidationPlanCmd describes what to validate for a published release.
func releaseValidationPlanCmd() *cli.Command {
	return releaseValidationPlanCmdWith(generateValidationPlan, generateLocalValidationPlan)
}

func releaseValidationPlanCmdWith(plan validationPlanner, local localValidationPlanner) *cli.Command {
	return &cli.Command{
		Name:         "validation-plan",
		Usage:        "describe what to validate for a published release and run nothing (descriptive, no qualification authority)",
		OnUsageError: codedUsageError,
		Flags: []cli.Flag{
			&cli.StringFlag{Name: "reference", Usage: "the immutable release reference, repository@sha256:digest"},
			&cli.StringFlag{Name: "policy", Usage: "the qualification policy that authenticates the release"},
			&cli.StringFlag{Name: "local-run", Usage: "a complete local Run directory to plan for in place of --reference and --policy. Its outputs have no registry location, so the plan is for local testing only"},
			&cli.StringFlag{Name: "planners", Usage: "the directory holding config.yaml and each planner's files"},
			&cli.GenericFlag{Name: "planner-var", Value: &verbatimList{}, Usage: "a run-scoped value for one planner as planner.key=value, repeatable. A value is taken as given and is never split at a comma"},
			&cli.StringFlag{Name: "planner-out", Usage: "write each planner's own plan to <planner>.json in this directory, which the plan's targets name by digest"},
			&cli.StringFlag{Name: "plan-out", Usage: "write the plan here instead of standard output"},
		},
		Action: func(c *cli.Context) error { return runValidationPlan(c, plan, local) },
	}
}

// runValidationPlan maps the plan flags and writes the plan. The planning
// itself lives in validationplan, and nothing here decides what a plan holds.
func runValidationPlan(c *cli.Context, plan validationPlanner, local localValidationPlanner) error {
	if c.NArg() != 0 {
		return e.New(e.CodeUsage, "release validation-plan takes flags only")
	}
	if strings.TrimSpace(c.String("planners")) == "" {
		return e.New(e.CodeUsage, "release validation-plan requires --planners")
	}
	// One source: a published release, which needs both its reference and the
	// policy that authenticates it, or a local Run, which needs neither.
	localRun := strings.TrimSpace(c.String("local-run"))
	if c.IsSet("local-run") && localRun == "" {
		return e.New(e.CodeUsage, "release validation-plan --local-run requires a path")
	}
	if localRun != "" {
		if c.IsSet("reference") || c.IsSet("policy") {
			return e.New(e.CodeUsage, "release validation-plan takes --local-run or --reference with --policy, not both")
		}
	} else {
		for _, name := range []string{"reference", "policy"} {
			if strings.TrimSpace(c.String(name)) == "" {
				return e.New(e.CodeUsage, "release validation-plan requires --%s, or --local-run", name)
			}
		}
	}
	if c.IsSet("plan-out") && strings.TrimSpace(c.String("plan-out")) == "" {
		return e.New(e.CodeUsage, "release validation-plan --plan-out requires a path")
	}
	if c.IsSet("planner-out") && strings.TrimSpace(c.String("planner-out")) == "" {
		return e.New(e.CodeUsage, "release validation-plan --planner-out requires a path")
	}
	vars, err := parsePlannerVars(plannerVarValues(c))
	if err != nil {
		return err
	}
	var result *validationplan.Plan
	if localRun != "" {
		result, err = local(c.Context, validationplan.LocalRequest{AttemptDir: localRun, PlannersDir: c.String("planners"), Vars: vars})
	} else {
		options := qualificationRuntimeOptions(c)
		if options.Credential.Registry == "" && options.Registry.Username == "" && options.Registry.Password == "" {
			options.Registry.Anonymous = true
		}
		result, err = plan(c.Context, validationplan.GenerateRequest{
			Reference:   c.String("reference"),
			Policy:      c.String("policy"),
			PlannersDir: c.String("planners"),
			Vars:        vars,
		}, options)
	}
	if err != nil {
		return err
	}
	// A canceled run writes and prints nothing, even when a planner returned a
	// result before it noticed.
	if err := c.Err(); err != nil {
		return e.Wrap(e.CodeTimeout, err, "release validation-plan canceled")
	}
	raw, err := result.Encode()
	if err != nil {
		return err
	}
	if err := refuseOverlappingOutputs(result, c.String("planner-out"), c.String("plan-out")); err != nil {
		return err
	}
	// The planner plans go first, so a written plan never names a file that is
	// missing.
	if dir := c.String("planner-out"); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return e.Wrap(e.CodeInternal, err, "creating %s", dir)
		}
		for _, own := range result.PlannerPlans {
			if err := writeAtomic(c.Context, filepath.Join(dir, own.FileName()), own.Encode(), 0o644); err != nil {
				return err
			}
		}
	}
	if out := c.String("plan-out"); out != "" {
		return writeAtomic(c.Context, out, raw, 0o644)
	}
	n, err := c.App.Writer.Write(raw)
	if err == nil && n != len(raw) {
		err = io.ErrShortWrite
	}
	if err != nil {
		return e.Wrap(e.CodeInternal, err, "writing the validation plan")
	}
	return nil
}

// refuseOverlappingOutputs fails when the plan would be written over a planner's
// own plan, or the other way round, so the second write cannot replace the first
// while the command reports success. It runs before the first write. Two paths
// overlap when they name the same file, whether or not it exists yet.
func refuseOverlappingOutputs(result *validationplan.Plan, plannerDir, planOut string) error {
	if plannerDir == "" || planOut == "" {
		return nil
	}
	target, err := canonicalOutputPath(planOut)
	if err != nil {
		return e.Wrap(e.CodeUsage, err, "resolving --plan-out")
	}
	for _, own := range result.PlannerPlans {
		other, err := canonicalOutputPath(filepath.Join(plannerDir, own.FileName()))
		if err != nil {
			return e.Wrap(e.CodeUsage, err, "resolving --planner-out")
		}
		if other == target {
			return e.New(e.CodeUsage, "--plan-out and --planner-out both write %s", target)
		}
	}
	return nil
}

// canonicalOutputPath makes a path absolute and resolves symbolic links in its
// directory, which exists or is created by the command, so two spellings of one
// file compare equal.
func canonicalOutputPath(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	dir, name := filepath.Split(abs)
	for resolved := filepath.Clean(dir); ; resolved = filepath.Dir(resolved) {
		real, err := filepath.EvalSymlinks(resolved)
		if err == nil {
			rest, relErr := filepath.Rel(resolved, filepath.Clean(dir))
			if relErr != nil {
				return "", relErr
			}
			return filepath.Join(real, rest, name), nil
		}
		if resolved == filepath.Dir(resolved) {
			return "", err
		}
	}
}

// verbatimList collects each occurrence of a repeatable flag exactly as given.
// The standard string-slice flag splits a value at every comma, which would cut a
// planner value that holds a list, such as two image overrides, into pieces that
// are not assignments.
type verbatimList []string

func (v *verbatimList) Set(value string) error {
	*v = append(*v, value)
	return nil
}

func (v *verbatimList) String() string {
	if v == nil {
		return ""
	}
	return strings.Join(*v, " ")
}

// plannerVarValues returns each --planner-var occurrence in the order given.
func plannerVarValues(c *cli.Context) []string {
	list, ok := c.Generic("planner-var").(*verbatimList)
	if !ok || list == nil {
		return nil
	}
	return append([]string(nil), *list...)
}

// parsePlannerVars reads planner.key=value pairs into one map for each planner. A
// repeated key is an error, so a value is never silently replaced.
func parsePlannerVars(values []string) (map[string]map[string]string, error) {
	vars := map[string]map[string]string{}
	for _, value := range values {
		pair, text, ok := strings.Cut(value, "=")
		planner, key, dotted := strings.Cut(pair, ".")
		if !ok || !dotted || planner == "" || key == "" || text == "" {
			return nil, e.New(e.CodeUsage, "--planner-var %q must be planner.key=value", value)
		}
		if vars[planner] == nil {
			vars[planner] = map[string]string{}
		}
		if _, repeated := vars[planner][key]; repeated {
			return nil, e.New(e.CodeUsage, "--planner-var %s.%s is given more than once", planner, key)
		}
		vars[planner][key] = text
	}
	return vars, nil
}
