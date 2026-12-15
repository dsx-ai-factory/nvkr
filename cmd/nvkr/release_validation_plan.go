// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"fmt"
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

func generateValidationPlan(ctx context.Context, req validationplan.GenerateRequest, options lifecycle.QualificationRuntimeOptions) (*validationplan.Plan, error) {
	planners, err := isolatedPlanners()
	if err != nil {
		return nil, err
	}
	return validationplan.Generate(ctx, req, planners, options)
}

// isolatedPlanners runs each planner in a child process of this executable, so
// a planner that takes no context and starts its own processes is stopped with
// the command.
func isolatedPlanners() (map[string]validationplan.Planner, error) {
	self, err := os.Executable()
	if err != nil {
		return nil, e.Wrap(e.CodeEngineCapability, err, "resolving the executable that runs planners")
	}
	return builtin.Isolated([]string{self, runValidationPlannerCommand}), nil
}

// runValidationPlannerCommand is the hidden command a planner's child process runs.
const runValidationPlannerCommand = "run-validation-planner"

// cmdRunValidationPlanner serves one planner request on standard input and
// answers on standard output. It exists only for the process that
// release validation-plan starts.
func cmdRunValidationPlanner() *cli.Command {
	return &cli.Command{
		Name:   runValidationPlannerCommand,
		Hidden: true,
		Usage:  "run one built-in validation planner for release validation-plan",
		Action: func(c *cli.Context) error {
			if c.Args().Present() {
				return e.New(e.CodeUsage, "%s does not accept arguments", runValidationPlannerCommand)
			}
			// Git settings in this process would redirect the Git commands that
			// NVKE starts, so they are removed and the planner is given them for
			// source import alone.
			environment := validationplan.DetachGitEnvironment()
			return validationplan.ServeChild(c.Context, os.Stdin, os.Stdout, builtin.PlannersWith(environment))
		},
	}
}

// releaseValidationPlanCmd describes what to validate for a published release.
func releaseValidationPlanCmd() *cli.Command {
	return releaseValidationPlanCmdWith(generateValidationPlan)
}

func releaseValidationPlanCmdWith(plan validationPlanner) *cli.Command {
	return &cli.Command{
		Name:         "validation-plan",
		Usage:        "describe what to validate for a published release and run nothing (descriptive, no qualification authority)",
		OnUsageError: codedUsageError,
		Flags: append([]cli.Flag{
			&cli.StringFlag{Name: "reference", Usage: "the immutable release reference, repository@sha256:digest"},
			&cli.StringFlag{Name: "qualification-policy", Usage: "the qualification policy that authenticates the release"},
			&cli.StringFlag{Name: "planners", Usage: "the directory holding config.yaml and each planner's files"},
			&cli.GenericFlag{Name: "planner-var", Value: &verbatimList{}, Usage: "a run-scoped value for one planner as planner.key=value, repeatable. A value is taken as given and is never split at a comma"},
			&cli.StringFlag{Name: "planner-out", Usage: "write each planner's own plan to <planner>.json in this directory, which the plan's targets name by digest"},
			&cli.StringFlag{Name: "plan-out", Usage: "write the plan here instead of standard output"},
		}, commandPresentationFlags()...),
		Action: func(c *cli.Context) error { return runValidationPlan(c, plan) },
	}
}

// runValidationPlan maps the plan flags and writes the plan. The planning
// itself lives in validationplan, and nothing here decides what a plan holds.
func runValidationPlan(c *cli.Context, plan validationPlanner) error {
	if c.NArg() != 0 {
		return e.New(e.CodeUsage, "release validation-plan takes flags only")
	}
	// The plan is one document with no interactive view and no color, so the
	// common presentation flags are accepted and the one view it cannot give is
	// refused. Any other value is checked the way every command checks it.
	if c.String("ui") == "tui" {
		return e.New(e.CodeUsage, "release validation-plan prints one document and has no interactive view, so --ui=tui is not available")
	}
	if _, err := selectCommandPresentation(c); err != nil {
		return err
	}
	if strings.TrimSpace(c.String("planners")) == "" {
		return e.New(e.CodeUsage, "release validation-plan requires --planners")
	}
	for _, name := range []string{"reference", "qualification-policy"} {
		if strings.TrimSpace(c.String(name)) == "" {
			return e.New(e.CodeUsage, "release validation-plan requires --%s", name)
		}
	}
	if c.IsSet("plan-out") && strings.TrimSpace(c.String("plan-out")) == "" {
		return e.New(e.CodeUsage, "release validation-plan --plan-out requires a path")
	}
	if c.IsSet("planner-out") && strings.TrimSpace(c.String("planner-out")) == "" {
		return e.New(e.CodeUsage, "release validation-plan --planner-out requires a path")
	}
	vars, err := parsePlannerVars(verbatimValues(c, "planner-var"))
	if err != nil {
		return err
	}
	options := qualificationRuntimeOptions(c)
	if options.Credential.Registry == "" && options.Registry.Username == "" && options.Registry.Password == "" {
		options.Registry.Anonymous = true
	}
	result, err := plan(c.Context, validationplan.GenerateRequest{
		Reference:   c.String("reference"),
		Policy:      c.String("qualification-policy"),
		PlannersDir: c.String("planners"),
		Vars:        vars,
	}, options)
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
	// Encoding and the planner plans took time after the check above.
	if err := c.Err(); err != nil {
		return e.Wrap(e.CodeTimeout, err, "release validation-plan canceled before the plan was printed")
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
// overlap when they name the same file, whether or not it exists yet. Paths that
// differ only by case overlap too, because on a case-insensitive filesystem they
// are one file, and the command does not tell which kind it is on.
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
		if other == target || strings.EqualFold(other, target) {
			return e.New(e.CodeUsage, "--plan-out and --planner-out both write %s", target)
		}
	}
	return nil
}

// hasParentElement reports whether a path has a ".." element.
func hasParentElement(path string) bool {
	for _, element := range strings.Split(path, string(filepath.Separator)) {
		if element == ".." {
			return true
		}
	}
	return false
}

// canonicalOutputPath makes a path absolute and resolves symbolic links in its
// directory, which exists or is created by the command, so two spellings of one
// file compare equal.
func canonicalOutputPath(path string) (string, error) {
	abs := path
	if !filepath.IsAbs(abs) {
		wd, err := os.Getwd()
		if err != nil {
			return "", err
		}
		abs = wd + string(filepath.Separator) + path
	}
	// The path is not cleaned first. A parent reference that follows a symbolic
	// link names the parent of what the link points at, and cleaning it away
	// would name another file than the one the write reaches.
	trimmed := strings.TrimRight(abs, string(filepath.Separator))
	cut := strings.LastIndex(trimmed, string(filepath.Separator))
	name := trimmed[cut+1:]
	if cut < 0 || name == "" || name == "." || name == ".." {
		return "", fmt.Errorf("%q does not name a file", path)
	}
	dir := trimmed[:cut+1]
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		return filepath.Join(real, name), nil
	}
	if hasParentElement(dir) {
		return "", fmt.Errorf("%q has a parent reference after a directory that does not exist, so its destination is ambiguous", path)
	}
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

// verbatimValues returns each occurrence of the named verbatimList flag in the
// order given, or none when the command declares no such flag.
func verbatimValues(c *cli.Context, name string) []string {
	list, ok := c.Generic(name).(*verbatimList)
	if !ok || list == nil {
		return nil
	}
	return append([]string(nil), *list...)
}

// parsePlannerVars reads planner.key=value pairs into one map for each planner. A
// repeated key is an error, so a value is never silently replaced.
func parsePlannerVars(values []string) (map[string]map[string]string, error) {
	vars := map[string]map[string]string{}
	for i, value := range values {
		pair, text, ok := strings.Cut(value, "=")
		planner, key, dotted := strings.Cut(pair, ".")
		if !ok || !dotted || planner == "" || key == "" || text == "" {
			// The value is not echoed, because a malformed assignment can be a
			// misplaced secret or signed URL and the error is printed and logged.
			return nil, e.New(e.CodeUsage, "--planner-var number %d must be planner.key=value", i+1)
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
