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
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/provenance"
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

// plannedBuild is a compiled local Run that has not executed yet.
type plannedBuild interface {
	// Preview returns the native preview and the historical record the Run will store.
	Preview() (provenance.Description, testinput.Record, error)
	AdmitCapture() error
	Execute(ctx context.Context) (builtRun, error)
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

func (b localBuild) Preview() (provenance.Description, testinput.Record, error) {
	preview, err := b.prepared.PreviewProvenance()
	if err != nil {
		return provenance.Description{}, testinput.Record{}, err
	}
	record, err := b.prepared.TestInputs()
	return preview, record, err
}

// recordedPreview is the description binding will read from the completed Run,
// before anything is observed. A local Run still stores its producers in the
// historical test-input record, which lifecycle adapts (ADR-36 §4): it keeps a
// toolchain image only for a hermetic OCI build, attributes an executable
// member only where the package holds one, and gives an index's children only
// the facts they all share. Build-first selects from this description, so that
// what binding would refuse is refused before the build. Its members name what
// the Run will attribute, without the digests only the build observes, so it
// is never marshaled.
func recordedPreview(preview provenance.Description, record testinput.Record) (provenance.Description, error) {
	if record.Source.PlanDigest != preview.PlanDigest || len(record.Outputs) != len(preview.Outputs) {
		return provenance.Description{}, e.New(e.CodeVerifyFailed, "planned test inputs do not describe the previewed Plan")
	}
	d := provenance.Description{SchemaVersion: preview.SchemaVersion, Attempt: preview.Attempt, PlanDigest: preview.PlanDigest}
	for i, old := range record.Outputs {
		native := preview.Outputs[i]
		if native.Name != old.Name || native.Format != old.Format || native.BuildDigest != old.BuildDigest {
			return provenance.Description{}, e.New(e.CodeVerifyFailed, "planned test inputs differ from the preview of %q", old.Name)
		}
		out := provenance.Output{Name: old.Name, Format: old.Format, Platform: old.Platform, BuildDigest: old.BuildDigest}
		for _, row := range old.Producers {
			p := provenance.Producer{Component: row.Component, ToolchainImage: row.ToolchainImage, VersionStamps: row.VersionStamps}
			if row.Source != nil {
				p.Source = (*provenance.Revision)(row.Source)
			}
			if row.ExecutableMember {
				p.Members = []provenance.Member{{Name: row.Component}}
			}
			out.Producers = append(out.Producers, p)
		}
		if old.MultiPlatform {
			for _, child := range native.Children {
				out.Children = append(out.Children, provenance.Child{Platform: child.Platform, BuildDigest: child.BuildDigest, Producers: out.Producers})
			}
			out.Producers = nil
		}
		d.Outputs = append(d.Outputs, out)
	}
	return d, nil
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
	preview, record, err := planned.Preview()
	if err != nil {
		return nil, err
	}
	recorded, err := recordedPreview(preview, record)
	if err != nil {
		return nil, err
	}
	for _, suite := range p.suites {
		platform := ""
		versions := map[string]string{}
		for _, role := range slices.Sorted(maps.Keys(suite.Inputs)) {
			chosen, err := selectInput(recorded, suite.Requires.Platforms, suite.Inputs[role])
			if err == nil {
				_, err = executableMember(chosen.producer, chosen.output.Name)
			}
			if err != nil {
				return nil, keepCode(err, "suite %q input %q", suite.ID, role)
			}
			// Binding runs a suite in one container, so its inputs share a platform.
			if platform != "" && chosen.output.Platform != platform {
				return nil, e.New(e.CodeEngineCapability, "suite %q inputs are planned for different platforms %q and %q", suite.ID, platform, chosen.output.Platform)
			}
			platform = chosen.output.Platform
			versions[role] = chosen.version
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
