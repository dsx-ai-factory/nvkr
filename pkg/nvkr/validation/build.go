// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package validation

import (
	"context"
	"errors"
	"io"
	"maps"
	"slices"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/lifecycle"
)

// BuildRequest names the authored inputs of a new local Run. Definition and
// Environment are relative to the working directory, which must be the
// repository root: compilation captures their exact bytes so the completed Run
// can be bound.
type BuildRequest struct {
	Definition       string
	Environment      string
	Attempt          string
	AttemptsRoot     string // empty uses lifecycle's default attempts root
	GeneratorVersion string
	Stdout, Stderr   io.Writer
}

// plannedBuild is a compiled local Run that has not executed yet.
type plannedBuild interface {
	OutputProducers() (delivery.OutputProducers, error)
	AdmitCapture() error
	Execute(ctx context.Context) (builtRun, error)
}

// plannedProducer returns the record entry of the one planned build of an
// input's output and component.
func plannedProducer(record delivery.OutputProducers, input RegistrationInput) (delivery.OutputProducer, error) {
	found := record.Lookup(input.Output, input.Component)
	switch {
	case len(found) == 1:
		return found[0], nil
	case len(found) > 1:
		return delivery.OutputProducer{}, e.New(e.CodeUsage, "Plan has more than one build of output %q", input.Output)
	case slices.ContainsFunc(record.Producers, func(p delivery.OutputProducer) bool { return p.Output == input.Output }):
		return delivery.OutputProducer{}, e.New(e.CodeEngineCapability, "output %q is not built from %q", input.Output, input.Component)
	default:
		return delivery.OutputProducer{}, e.New(e.CodeUsage, "Plan has no build of output %q", input.Output)
	}
}

// builtRun is the completed attempt a build produced and where lifecycle kept it.
type builtRun struct {
	directory string
	identity  RunIdentity
}

type localBuild struct {
	prepared *lifecycle.PreparedRun
	request  BuildRequest
}

func planLocalBuild(ctx context.Context, request BuildRequest) (plannedBuild, error) {
	prepared, err := lifecycle.PrepareCapturedFiles(ctx, ".", request.Definition, request.Environment, request.GeneratorVersion, request.Attempt)
	if err != nil {
		return nil, err
	}
	return localBuild{prepared: prepared, request: request}, nil
}

func (b localBuild) OutputProducers() (delivery.OutputProducers, error) {
	return b.prepared.OutputProducers()
}

func (b localBuild) AdmitCapture() error { return b.prepared.AdmitLocalDiagnosticCapture() }

func (b localBuild) Execute(ctx context.Context) (builtRun, error) {
	run, err := lifecycle.ExecuteLocal(ctx, b.prepared, lifecycle.LocalOptions{AttemptsRoot: b.request.AttemptsRoot,
		Stdout: b.request.Stdout, Stderr: b.request.Stderr})
	if err != nil {
		return builtRun{}, err
	}
	if run == nil || run.Status != lifecycle.RunComplete {
		return builtRun{}, e.New(e.CodeGateUnmet, "local build did not complete")
	}
	return builtRun{directory: lifecycle.LocalAttemptDirectory(b.request.AttemptsRoot, run.Attempt),
		identity: RunIdentity{Attempt: run.Attempt, PlanDigest: run.PlanDigest, ContentSubject: run.ContentSubject}}, nil
}

// Build compiles the request, checks that the Run can be bound and that every
// selected suite's inputs are planned outputs of the declared component on one
// declared platform, then builds a new local Run and binds it exactly as Bind
// binds an existing Run. A failed build binds nothing. A completed attempt is
// kept even when binding refuses it; the error names its directory so it can
// be bound later with Bind.
func (p *PreparedValidation) Build(ctx context.Context, request BuildRequest) (*BoundValidation, error) {
	return p.build(ctx, request, planLocalBuild, openLocalRun)
}

func (p *PreparedValidation) build(ctx context.Context, request BuildRequest, plan func(context.Context, BuildRequest) (plannedBuild, error),
	open func(context.Context, string) (completedRun, error)) (*BoundValidation, error) {
	if p == nil || len(p.suites) == 0 {
		return nil, usage("building requires a prepared validation")
	}
	if ctx == nil {
		return nil, usage("building requires context")
	}
	if err := ctx.Err(); err != nil {
		return nil, e.Wrap(e.CodeTimeout, err, "validation canceled before building")
	}
	if !pathText(request.Definition) || !pathText(request.Environment) || !pathText(request.Attempt) || request.GeneratorVersion == "" ||
		(request.AttemptsRoot != "" && !pathText(request.AttemptsRoot)) {
		return nil, usage("building requires a Definition, Environment, attempt and generator version")
	}
	planned, err := plan(ctx, request)
	if err != nil {
		return nil, err
	}
	if err := planned.AdmitCapture(); err != nil {
		return nil, err
	}
	// The completed Run's capture carries the same record, derived from the same Plan.
	record, err := planned.OutputProducers()
	if err != nil {
		return nil, err
	}
	for _, suite := range p.suites {
		platform := ""
		versions := map[string]string{}
		for _, role := range slices.Sorted(maps.Keys(suite.Inputs)) {
			input := suite.Inputs[role]
			producer, err := plannedProducer(record, input)
			if err != nil {
				return nil, keepCode(err, "suite %q input %q", suite.ID, role)
			}
			version, err := admitProducer(suite.Registration, role, producer)
			if err != nil {
				return nil, keepCode(err, "suite %q input %q", suite.ID, role)
			}
			if !slices.Contains(suite.Requires.Platforms, producer.Platform) {
				return nil, e.New(e.CodeEngineCapability, "suite %q input %q: planned platform %q is not a declared platform", suite.ID, role, producer.Platform)
			}
			// Binding runs a suite in one container, so its inputs share a platform.
			if platform != "" && producer.Platform != platform {
				return nil, e.New(e.CodeEngineCapability, "suite %q inputs are planned for different platforms %q and %q", suite.ID, platform, producer.Platform)
			}
			platform = producer.Platform
			versions[role] = version
		}
		// The planned versions are the bound ones, so the launch is checked before building.
		if err := checkLaunchSize(e.CodeEngineCapability, suite.Registration, suiteReferences(suite.Registration, suite.ParameterValues, versions)); err != nil {
			return nil, err
		}
	}
	built, err := planned.Execute(ctx)
	if err != nil {
		return nil, err
	}
	bound, err := p.bind(ctx, built.directory, open)
	if err != nil {
		return nil, keepCode(err, "built Run %q was kept; bind it later", built.directory)
	}
	if bound.Run() != built.identity {
		err := e.New(e.CodeVerifyFailed, "Run bound at %q is not the Run this build completed", built.directory)
		return nil, errors.Join(err, bound.Close())
	}
	return bound, nil
}
