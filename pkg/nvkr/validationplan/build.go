// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package validationplan

import (
	"context"
	stderrors "errors"
	"maps"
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

	// Admission is what Admit returned for the planners directory. Build runs the
	// configuration, the files and the run-scoped values that were admitted, and
	// reads the directory no more.
	Admission *Admission
}

// Admission is a planners directory that has been copied and admitted, with the
// run-scoped values and the planners that were admitted alongside it. Only Admit
// makes one, so a plan is never built from a configuration that was read from
// one directory and run against another, from values that were not the ones
// checked, from a different implementation of a planner than the one that
// checked its files, or from a directory that was not copied first. Close removes
// the copy and spends the admission, and Build refuses a spent one. A copy of the
// value shares the admission it was copied from, so closing either spends both.
// An Admission is not safe for concurrent use.
type Admission struct {
	state *admissionState
}

// admissionState is what an admission holds. Every copy of an Admission points at
// one of it, so spending one spends all.
type admissionState struct {
	snapshot *Snapshot
	cfg      Config
	vars     map[string]map[string]string
	planners map[string]Planner
}

// live reports whether the admission can still be built from.
func (a *Admission) live() bool {
	return a != nil && a.state != nil && a.state.snapshot != nil
}

// Close removes the copy of the planners directory and spends the admission.
func (a *Admission) Close() error {
	if !a.live() {
		return nil
	}
	snapshot := a.state.snapshot
	a.state.snapshot = nil
	return snapshot.Close()
}

// Admitter is a planner that checks its own documents and values before a release
// is reached, so a missing or malformed file fails without any provider work.
type Admitter interface {
	// Admit checks the planner's files under root, its configuration file at
	// config and its run-scoped values. It reads nothing outside root and does no
	// network work.
	Admit(root, config string, vars map[string]string) error
}

// Admit copies the planners directory and checks everything about a request that
// needs no release or Run. It refuses a planner the build does not have, a
// planner configuration file that is missing, not a regular file or too large,
// and values for a planner the configuration does not list. A planner that is an
// Admitter then checks its own files and values. Acquiring a release comes
// after it, so nothing reaches a registry on input that was never valid. It
// returns no admission with an error.
func Admit(dir string, vars map[string]map[string]string, planners map[string]Planner) (adm *Admission, err error) {
	snapshot, err := takeSnapshot(dir)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			if closeErr := snapshot.Close(); closeErr != nil {
				err = stderrors.Join(err, e.Wrap(e.CodeInternal, closeErr, "removing the planners snapshot"))
			}
		}
	}()
	cfg, err := LoadConfig(snapshot.Dir())
	if err != nil {
		return nil, err
	}
	listed := make(map[string]bool, len(cfg.Planners))
	admittedPlanners := make(map[string]Planner, len(cfg.Planners))
	for _, entry := range cfg.Planners {
		listed[entry.Name] = true
		planner, ok := planners[entry.Name]
		if !ok {
			return nil, e.New(e.CodeUnsupported, "planner %q is not built in", entry.Name)
		}
		if _, err := ReadFile(snapshot.Dir(), entry.Config, configByteLimit); err != nil {
			return nil, e.Wrap(e.CodeUsage, err, "reading the configuration of planner %q", entry.Name)
		}
		admittedPlanners[entry.Name] = planner
		if a, ok := planner.(Admitter); ok {
			config := filepath.Join(snapshot.Dir(), filepath.FromSlash(entry.Config))
			if err := a.Admit(snapshot.Dir(), config, vars[entry.Name]); err != nil {
				return nil, withContext(err, e.CodeUsage, "planner %q refused its files or values", entry.Name)
			}
		}
	}
	for name := range vars {
		if !listed[name] {
			return nil, e.New(e.CodeUsage, "values were given for planner %q, which the configuration does not list", name)
		}
	}
	admitted := make(map[string]map[string]string, len(vars))
	for name, values := range vars {
		admitted[name] = maps.Clone(values)
	}
	return &Admission{state: &admissionState{snapshot: snapshot, cfg: cfg, vars: admitted, planners: admittedPlanners}}, nil
}

// Build runs every planner the configuration lists, the implementations that
// Admit checked, and joins their targets into one plan. Any failure returns a
// coded error and no plan.
//
// Build does not authenticate the release. The caller owns that, and Release is
// a description until it has.
func Build(ctx context.Context, req Request) (*Plan, error) {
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
	if !req.Admission.live() {
		return nil, e.New(e.CodeUsage, "validation planning requires an admitted planners directory that has not been closed")
	}
	admitted := req.Admission.state
	root := admitted.snapshot.Dir()

	plan := &Plan{
		SchemaVersion:          SchemaVersion,
		QualificationAuthority: AuthorityNone,
		Release:                ReleaseRef{Reference: req.Release.Reference},
		Targets:                []Target{},
	}
	for _, entry := range admitted.cfg.Planners {
		if err := ctx.Err(); err != nil {
			return nil, e.Wrap(e.CodeTimeout, err, "validation planning canceled")
		}
		planner := admitted.planners[entry.Name]
		vars := maps.Clone(admitted.vars[entry.Name])
		if vars == nil {
			vars = map[string]string{}
		}
		result, err := planner.Plan(ctx, Input{
			Release: req.Release,
			Config:  filepath.Join(root, filepath.FromSlash(entry.Config)),
			Root:    root,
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
			if err := checkTestOrigin(target); err != nil {
				return nil, err
			}
			if err := checkReleaseBinding(req.Release, target); err != nil {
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

// withContext adds what failed to an error and keeps the code it already has. An
// error with no code takes the given one, so nothing crosses this package
// uncoded.
func withContext(err error, code e.Code, format string, args ...any) error {
	var already *e.Error
	if stderrors.As(err, &already) {
		code = already.Code
	}
	return e.Wrap(code, err, format, args...)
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
