// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package validation

import (
	"context"
	"errors"
	"io"
	"maps"
	"slices"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/lifecycle"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/testinput"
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

// Build compiles the request, checks that the Run can be bound and that every
// selected suite's inputs are planned outputs of the declared component on one
// declared platform, then builds a new local Run and binds it exactly as Bind
// binds an existing Run. A failed build binds nothing. A completed attempt is
// kept even when binding refuses it; the error names its directory so it can
// be bound later with Bind.
func (p *PreparedValidation) Build(ctx context.Context, request BuildRequest) (*BoundValidation, error) {
	return p.build(ctx, request, lifecycle.LocalTestInputProvider{})
}

func (p *PreparedValidation) build(ctx context.Context, request BuildRequest, provider testinput.Provider) (*BoundValidation, error) {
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
	// The provider admits the planned record before it reserves an attempt or
	// runs a producer, and opens the completed Run's checked record after.
	run, err := provider.Build(ctx, testinput.BuildRequest{Definition: request.Definition, Environment: request.Environment,
		Attempt: request.Attempt, AttemptsRoot: request.AttemptsRoot, GeneratorVersion: request.GeneratorVersion,
		Stdout: request.Stdout, Stderr: request.Stderr}, p.admitPlanned)
	if err != nil {
		return nil, err
	}
	directory := lifecycle.LocalAttemptDirectory(request.AttemptsRoot, request.Attempt)
	bound, err := bindRun(p, run)
	if err != nil {
		return nil, errors.Join(keepCode(err, "built Run %q was kept; bind it later", directory), run.Close())
	}
	if bound.Run().Attempt != request.Attempt {
		err := e.New(e.CodeVerifyFailed, "Run bound at %q is not the Run this build completed", directory)
		return nil, errors.Join(err, bound.Close())
	}
	return bound, nil
}

// admitPlanned requires, before anything is built, that every selected
// suite's inputs are planned outputs of the declared component on one declared
// platform, with what each role derives from its producer.
func (p *PreparedValidation) admitPlanned(planned testinput.Record) error {
	for _, suite := range p.suites {
		platform := ""
		versions := map[string]string{}
		for _, role := range slices.Sorted(maps.Keys(suite.Inputs)) {
			input := suite.Inputs[role]
			output, producer, err := plannedProducer(planned, input)
			if err != nil {
				return keepCode(err, "suite %q input %q", suite.ID, role)
			}
			version, err := admitProducer(suite.Registration, role, output.Format, producer)
			if err != nil {
				return keepCode(err, "suite %q input %q", suite.ID, role)
			}
			if !slices.Contains(suite.Requires.Platforms, output.Platform) {
				return e.New(e.CodeEngineCapability, "suite %q input %q: planned platform %q is not a declared platform", suite.ID, role, output.Platform)
			}
			// Binding runs a suite in one container, so its inputs share a platform.
			if platform != "" && output.Platform != platform {
				return e.New(e.CodeEngineCapability, "suite %q inputs are planned for different platforms %q and %q", suite.ID, platform, output.Platform)
			}
			platform = output.Platform
			versions[role] = version
		}
		// The planned versions are the bound ones, so the launch is checked before building.
		if err := checkLaunchSize(e.CodeEngineCapability, suite.Registration, suiteReferences(suite.Registration, suite.ParameterValues, versions)); err != nil {
			return err
		}
	}
	return nil
}

// plannedProducer finds an input's output and producer in a planned record.
// An output the Plan does not build is the caller's mistake; one built without
// the declared component cannot supply the input.
func plannedProducer(planned testinput.Record, input RegistrationInput) (testinput.Output, testinput.Producer, error) {
	for _, output := range planned.Outputs {
		if output.Name != input.Output {
			continue
		}
		for _, producer := range output.Producers {
			if producer.Component == input.Component {
				return output, producer, nil
			}
		}
		return testinput.Output{}, testinput.Producer{}, e.New(e.CodeEngineCapability, "output %q is not built from %q", input.Output, input.Component)
	}
	return testinput.Output{}, testinput.Producer{}, e.New(e.CodeUsage, "Plan has no build of output %q", input.Output)
}
