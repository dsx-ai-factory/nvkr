// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package validationplan

import (
	"context"
	stderrors "errors"
	"path/filepath"
	"sort"
	"strings"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

// Request is everything Build needs besides the planners themselves.
type Request struct {
	// Release is the authenticated release the plan is for.
	Release Release

	// PlannersDir holds config.yaml and each planner's own files.
	PlannersDir string

	// Vars holds run-scoped values, keyed by planner name and then by key. A
	// planner only ever receives its own.
	Vars map[string]map[string]string

	// Admitted is the configuration Admit returned for this request. When it is
	// set, Build uses it and reads the planners directory no more, so the
	// configuration that was admitted is the one that is run.
	Admitted *Config
}

// VarValidator is a planner that can check its run-scoped values without a
// release, so a bad one is refused before the release is reached.
type VarValidator interface {
	ValidateVars(vars map[string]string) error
}

// Admit checks everything about a request that needs no release or Run, and
// returns the configuration to run. It reads the planners directory once, refuses
// a planner the build does not have, and refuses values for a planner the
// configuration does not list or values that planner rejects. Acquiring a release
// comes after it, so nothing reaches a registry on input that was never valid.
func Admit(dir string, vars map[string]map[string]string, planners map[string]Planner) (*Config, error) {
	cfg, err := LoadConfig(dir)
	if err != nil {
		return nil, err
	}
	listed := make(map[string]bool, len(cfg.Planners))
	for _, entry := range cfg.Planners {
		listed[entry.Name] = true
		planner, ok := planners[entry.Name]
		if !ok {
			return nil, e.New(e.CodeUnsupported, "planner %q is not built in", entry.Name)
		}
		if v, ok := planner.(VarValidator); ok {
			if err := v.ValidateVars(vars[entry.Name]); err != nil {
				return nil, err
			}
		}
	}
	for name := range vars {
		if !listed[name] {
			return nil, e.New(e.CodeUsage, "values were given for planner %q, which the configuration does not list", name)
		}
	}
	return &cfg, nil
}

// Build runs every planner the configuration lists and joins their targets
// into one plan. Any failure returns a coded error and no plan.
//
// Build does not authenticate the release. The caller owns that, and Release is
// a description until it has.
func Build(ctx context.Context, req Request, planners map[string]Planner) (*Plan, error) {
	if ctx == nil {
		return nil, e.New(e.CodeUsage, "validation planning requires context")
	}
	if err := ctx.Err(); err != nil {
		return nil, e.Wrap(e.CodeTimeout, err, "validation planning canceled")
	}
	if strings.TrimSpace(req.Release.Reference) == "" {
		return nil, e.New(e.CodeUsage, "validation planning requires a release reference")
	}
	if err := delivery.ValidatePublicationReference(req.Release.Reference); err != nil {
		return nil, err
	}
	cfg := req.Admitted
	if cfg == nil {
		var err error
		if cfg, err = Admit(req.PlannersDir, req.Vars, planners); err != nil {
			return nil, err
		}
	}

	plan := &Plan{
		SchemaVersion:          SchemaVersion,
		QualificationAuthority: AuthorityNone,
		Release:                ReleaseRef{Reference: req.Release.Reference},
		Targets:                []Target{},
	}
	for _, entry := range cfg.Planners {
		if err := ctx.Err(); err != nil {
			return nil, e.Wrap(e.CodeTimeout, err, "validation planning canceled")
		}
		planner, ok := planners[entry.Name]
		if !ok {
			return nil, e.New(e.CodeUnsupported, "planner %q is not built in", entry.Name)
		}
		vars := make(map[string]string, len(req.Vars[entry.Name]))
		for k, v := range req.Vars[entry.Name] {
			vars[k] = v
		}
		result, err := planner.Plan(ctx, Input{
			Release: req.Release,
			Config:  filepath.Join(req.PlannersDir, filepath.FromSlash(entry.Config)),
			Root:    req.PlannersDir,
			Vars:    vars,
		})
		if err != nil {
			return nil, coded(err, e.CodeInternal, "planner %q", entry.Name)
		}
		for _, target := range result.Targets {
			target.Executor = entry.Executor
			if target.Source.Planner != entry.Name {
				return nil, e.New(e.CodeInternal, "planner %q produced target %q attributed to %q", entry.Name, target.ID, target.Source.Planner)
			}
			if err := checkInputs(target); err != nil {
				return nil, err
			}
			plan.Targets = append(plan.Targets, target)
		}
		for _, own := range result.Plans {
			if own.Planner != entry.Name {
				return nil, e.New(e.CodeInternal, "planner %q returned a plan attributed to %q", entry.Name, own.Planner)
			}
			plan.PlannerPlans = append(plan.PlannerPlans, own)
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, e.Wrap(e.CodeTimeout, err, "validation planning canceled")
	}
	sort.Slice(plan.Targets, func(i, j int) bool { return plan.Targets[i].ID < plan.Targets[j].ID })
	sort.Slice(plan.PlannerPlans, func(i, j int) bool { return plan.PlannerPlans[i].Planner < plan.PlannerPlans[j].Planner })
	// Every planner plan is in hand here, so a link to one that no planner made
	// is refused whatever sidecars the planners returned.
	made := make(map[[2]string]bool, len(plan.PlannerPlans))
	for _, pp := range plan.PlannerPlans {
		made[[2]string{pp.Planner, pp.Digest}] = true
	}
	for _, t := range plan.Targets {
		if t.Source.PlannerPlanDigest != "" && !made[[2]string{t.Source.Planner, t.Source.PlannerPlanDigest}] {
			return nil, e.New(e.CodeVerifyFailed, "validation target %q names planner %q plan %s, which that planner did not return", t.ID, t.Source.Planner, t.Source.PlannerPlanDigest)
		}
	}
	if err := plan.Validate(); err != nil {
		return nil, err
	}
	return plan, nil
}

// coded keeps a coded error as it is and gives any other error a code, so
// nothing crosses this package uncoded.
func coded(err error, code e.Code, format string, args ...any) error {
	var already *e.Error
	if stderrors.As(err, &already) {
		return err
	}
	return e.Wrap(code, err, format, args...)
}
