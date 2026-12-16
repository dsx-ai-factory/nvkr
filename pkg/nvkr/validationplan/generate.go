// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package validationplan

import (
	"context"
	stderrors "errors"
	"slices"
	"strings"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/lifecycle"
)

// GenerateRequest names the release to plan for and where the planners live.
type GenerateRequest struct {
	// Reference is the immutable release, repository@sha256:digest.
	Reference string

	// Policy is the qualification policy that authenticates the release.
	Policy string

	PlannersDir string
	Vars        map[string]map[string]string
}

// readFunc reads what the release published and the sources of each output with
// the fast route: the signed root and the SBOMs it binds, and nothing else. The
// lifecycle owner satisfies it.
type readFunc func(context.Context, string, string, lifecycle.QualificationRuntimeOptions) (lifecycle.ReleaseBuild, error)

// Generate authenticates the release root under the policy, reads the release's
// outputs and the sources each was built from, and builds the plan. It does not verify each output's signature or evidence. The root binds
// every output's reference and digest, and a pull by digest authenticates the
// bytes an executor fetches.
func Generate(ctx context.Context, req GenerateRequest, planners map[string]Planner, options lifecycle.QualificationRuntimeOptions) (*Plan, error) {
	return generate(ctx, req, planners, options, lifecycle.ReadReleaseBuild)
}

func generate(ctx context.Context, req GenerateRequest, planners map[string]Planner, options lifecycle.QualificationRuntimeOptions, read readFunc) (plan *Plan, err error) {
	if ctx == nil {
		return nil, e.New(e.CodeUsage, "validation planning requires context")
	}
	if err := ctx.Err(); err != nil {
		return nil, e.Wrap(e.CodeTimeout, err, "validation planning canceled")
	}
	for name, value := range map[string]string{"release reference": req.Reference, "qualification policy": req.Policy, "planners directory": req.PlannersDir} {
		if strings.TrimSpace(value) == "" {
			return nil, e.New(e.CodeUsage, "validation planning requires a %s", name)
		}
	}
	if strings.Contains(req.Reference, "://") {
		return nil, e.New(e.CodeUnverifiedRef, "validation planning requires an OCI release reference, not a URL")
	}
	if err := delivery.ValidatePublicationReference(req.Reference); err != nil {
		return nil, err
	}
	// Every file of the planners directory is copied before the registry is
	// reached, so the planners read the bytes that were admitted whatever happens
	// to the directory while the release is fetched.
	// The planners, their configuration, their own files and their values are
	// admitted before the registry is reached, so bad input fails without any
	// provider work, and the configuration that is admitted is the one that runs.
	admission, err := Admit(req.PlannersDir, req.Vars, planners)
	if err != nil {
		return nil, err
	}
	defer closeAdmission(admission, &plan, &err)

	build, err := read(ctx, req.Reference, req.Policy, options)
	if err != nil {
		return nil, err
	}
	release, err := ReleaseFromBuild(build, req.Reference)
	if err != nil {
		return nil, err
	}
	return Build(ctx, Request{Release: release, Admission: admission})
}

// ReleaseFromBuild reads the release a planner sees out of what the release
// published. The build's own release must be exactly the reference that was
// asked for, repository and digest, so a plan is never made for a different
// release or for another repository's copy of the same digest.
//
// Each published output takes the tag of the source that built it, and the tag
// of each of its components, from the sources its own SBOMs record.
func ReleaseFromBuild(build lifecycle.ReleaseBuild, requested string) (Release, error) {
	if build.Release == "" {
		return Release{}, e.New(e.CodeProvenanceMissing, "the release build names no release")
	}
	if requested == "" || requested != build.Release {
		return Release{}, e.New(e.CodeVerifyFailed, "the described release differs from the requested reference")
	}
	sources, err := planSources(build.Outputs)
	if err != nil {
		return Release{}, err
	}
	bySource, err := outputSources(build.Outputs)
	if err != nil {
		return Release{}, err
	}
	outputs := make([]Output, 0, len(build.Outputs))
	for _, o := range build.Outputs {
		if o.Name == "" || !canonical.IsDigest(o.Digest) || o.Reference == "" {
			return Release{}, e.New(e.CodeProvenanceMissing, "release output %q lacks a name, a reference or a digest", o.Name)
		}
		// The output's version and sources come from its own SBOMs, so a sibling
		// output that pins the same component elsewhere cannot change them.
		own := bySource[o.Name]
		outputs = append(outputs, Output{
			Name: o.Name, Kind: o.Kind, Reference: o.Reference, Digest: o.Digest, Platform: o.Platform,
			Platforms:         slices.Clone(o.Platforms),
			Components:        o.Components,
			PayloadDigest:     o.PayloadDigest,
			Sources:           own,
			Version:           outputVersion(o.Components, own),
			ComponentVersions: componentVersions(o.Components, own),
		})
	}
	return Release{Reference: build.Release, Outputs: outputs, Sources: sources}, nil
}

// closeAdmission removes the planners snapshot and reports a failure to, so a
// copy that cannot be removed is not left behind unnoticed.
func closeAdmission(admission *Admission, plan **Plan, err *error) {
	if closeErr := admission.Close(); closeErr != nil {
		*plan = nil
		*err = stderrors.Join(*err, e.Wrap(e.CodeInternal, closeErr, "removing the planners snapshot"))
	}
}
