// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"sort"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/factory"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/qualificationorigin"
)

// PublishedOutput is one output the release's signed metadata lists, which is
// what the producing Run published and not what its Plan declared. Its
// reference and digest are pinned by the verified root, but the output's own
// signature and evidence are not verified here. Reference is the subject a pull
// checks, and the digest inside it is the one a pull compares. Digest is the
// output's release-content identity. It equals the digest in Reference except
// for semantic kinds such as apt-repository, whose Digest is not the manifest
// digest, so a caller pulls by the digest in Reference and never by Digest.
// Components names what the output was built from, so a caller can join it with
// the components of the returned Plan. PublishedOutput keeps its JSON tags
// because it is the part of a ReleaseBuild a caller may serialize.
type PublishedOutput struct {
	Name       string   `json:"name"`
	Kind       string   `json:"kind"`
	Reference  string   `json:"reference"`
	Digest     string   `json:"digest"`
	Platform   string   `json:"platform,omitempty"`
	Components []string `json:"components,omitempty"`

	// PayloadDigest is the digest of the raw QCOW2 bytes, for a disk output. The
	// signed metadata states it separately from Digest, which identifies the
	// deliverable as published.
	PayloadDigest string `json:"payloadDigest,omitempty"`
}

// ReleaseBuild is what a published release was built from and what it
// published. The two come from different places. Plan is read from the
// producing attempt's handoff and bound to the Plan digest in the signed root.
// Outputs are read from the metadata the same root binds. Neither is a receipt,
// so a ReleaseBuild grants no verification, qualification or release authority.
//
// Plan is shared with the caller and must be treated as read-only.
type ReleaseBuild struct {
	// Release is the reference the build was read for.
	Release string

	// PlanDigest is the digest the signed root states, which Plan has.
	PlanDigest string

	// Origin is the exact attempt the handoff was read from.
	Origin qualificationorigin.Description

	Plan    *factory.Plan
	Outputs []PublishedOutput
}

// releaseRootClaims are the facts the release root's signed metadata states.
type releaseRootClaims struct {
	PlanDigest   string
	InvocationID string
	Outputs      []PublishedOutput
}

// authenticateRootFunc verifies the release root under a trust policy and
// returns what its metadata claims.
type authenticateRootFunc func(context.Context, string, VerificationPolicy) (releaseRootClaims, error)

// openHandoffFunc authenticates the exact source attempt and returns its origin
// with the handoff bytes. The callback closes the source.
type openHandoffFunc func(context.Context, qualificationorigin.RunLocator) (qualificationorigin.Description, []byte, func() error, error)

// ReadReleaseBuild reads what a published release was built from and what it
// published, without verifying each output.
//
// It verifies the release root's signature under the policy's producer identity,
// reads the plan digest and producing attempt from the metadata that root binds,
// authenticates that attempt, downloads its handoff, and requires the handoff's
// Plan to have exactly that digest. The check costs one signature verification
// and one handoff download, where the artifact check verifies every output. The
// outputs are those the verified root's metadata lists.
//
// The handoff is a CI artifact and expires. A release whose handoff has expired
// or been deleted cannot be read this way, and the read fails with
// CodeProvenanceMissing and a message that says so. A handoff that does not
// match the attempt, the release or the signed Plan digest fails with
// CodeVerifyFailed.
func ReadReleaseBuild(ctx context.Context, reference, policyPath string, options QualificationRuntimeOptions) (ReleaseBuild, error) {
	policy, consumer, err := prepareQualificationReference(ctx, reference, policyPath, options)
	if err != nil {
		return ReleaseBuild{}, err
	}
	provider := qualificationorigin.NewGitHubWithCIStorageCredential(options.GitHubToken,
		qualificationorigin.CIStorageCredential{Username: options.CIStorageUsername, Token: options.CIStorageToken})
	return readReleaseBuildWithPolicy(ctx, reference, policy, consumer.authenticateRoot,
		func(ctx context.Context, locator qualificationorigin.RunLocator) (qualificationorigin.Description, []byte, func() error, error) {
			source, err := provider.AuthenticateRun(ctx, locator, policy.Source)
			if err != nil {
				return qualificationorigin.Description{}, nil, nil, err
			}
			origin, err := source.Description()
			if err != nil {
				_ = source.Close()
				return qualificationorigin.Description{}, nil, nil, err
			}
			raw, err := provider.DownloadQualificationHandoff(ctx, source)
			if err != nil {
				_ = source.Close()
				return qualificationorigin.Description{}, nil, nil, err
			}
			return origin, raw, source.Close, nil
		})
}

// readReleaseBuildWithPolicy keeps ownership and exact-binding checks in one
// production path. Its private callbacks cannot issue public authority.
func readReleaseBuildWithPolicy(ctx context.Context, reference string, policy QualificationPolicy,
	authenticateRoot authenticateRootFunc, openHandoff openHandoffFunc,
) (build ReleaseBuild, err error) {
	if ctx == nil {
		return ReleaseBuild{}, e.New(e.CodeUsage, "release build reading requires context")
	}
	if err := authenticityContext(ctx); err != nil {
		return ReleaseBuild{}, err
	}
	if err := admitQualificationReference(reference); err != nil {
		return ReleaseBuild{}, err
	}
	if err := policy.Validate(); err != nil {
		return ReleaseBuild{}, err
	}
	if authenticateRoot == nil || openHandoff == nil {
		return ReleaseBuild{}, e.New(e.CodeInternal, "release build dependencies are incomplete")
	}
	builder := "https://github.com/" + policy.Source.Repository + "/" + policy.Source.Workflow + "@refs/heads/" + policy.Source.DefaultBranch
	trust := VerificationPolicy{Lane: LanePipeline, Scope: ScopeAuthenticity, IdentityRegexp: "^" + regexp.QuoteMeta(builder) + "$", Issuer: "https://token.actions.githubusercontent.com"}
	claims, err := authenticateRoot(ctx, reference, trust)
	if err != nil {
		return ReleaseBuild{}, err
	}
	if claims.InvocationID == "" {
		return ReleaseBuild{}, e.New(e.CodeProvenanceMissing, "authenticated publication root omits its source invocation")
	}
	if !canonical.IsDigest(claims.PlanDigest) {
		return ReleaseBuild{}, e.New(e.CodeProvenanceMissing, "authenticated publication root omits its plan digest")
	}
	locator, err := qualificationorigin.ParseRunURL(claims.InvocationID)
	if err != nil {
		return ReleaseBuild{}, e.Wrap(e.CodeProvenanceMissing, err, "authenticated publication has no exact source attempt")
	}
	if locator.Repository != policy.Source.Repository {
		return ReleaseBuild{}, e.New(e.CodeUntrustedSigner, "authenticated publication source differs from the selected policy")
	}
	origin, raw, closeSource, err := openHandoff(ctx, locator)
	if err != nil {
		if errors.Is(err, qualificationorigin.ErrHandoffGone) {
			return ReleaseBuild{}, e.Wrap(e.CodeProvenanceMissing, err, "the release's handoff has expired or been deleted, so this release can no longer be read")
		}
		return ReleaseBuild{}, err
	}
	defer func() {
		if closeErr := closeSource(); closeErr != nil && err == nil {
			build, err = ReleaseBuild{}, e.Wrap(e.CodeGateUnmet, closeErr, "closing the source attempt")
		}
	}()
	plan, err := decodeBuildPlan(raw, reference, origin, claims.PlanDigest)
	if err != nil {
		return ReleaseBuild{}, err
	}
	if err := authenticityContext(ctx); err != nil {
		return ReleaseBuild{}, err
	}
	return ReleaseBuild{Release: reference, PlanDigest: claims.PlanDigest, Origin: origin, Plan: plan, Outputs: claims.Outputs}, nil
}

// decodeBuildPlan decodes the handoff and returns its Plan only when the
// handoff belongs to the authenticated attempt and selected release and the
// Plan has the digest the release's signed metadata states. It replays no
// compiler input, which is the artifact check's job.
func decodeBuildPlan(raw []byte, reference string, origin qualificationorigin.Description, planDigest string) (*factory.Plan, error) {
	if len(raw) == 0 || len(raw) > qualificationorigin.MaxQualificationHandoffBytes {
		return nil, e.New(e.CodeProvenanceMissing, "qualification handoff is empty or exceeds its byte limit")
	}
	var handoff QualificationHandoff
	if err := canonical.UnmarshalExact(raw, &handoff); err != nil {
		return nil, e.Wrap(e.CodeProvenanceMissing, err, "decoding the source handoff")
	}
	if handoff.SchemaVersion != QualificationHandoffSchema || handoff.Source != origin {
		return nil, e.New(e.CodeVerifyFailed, "the source handoff differs from the exact authenticated attempt")
	}
	if handoff.Candidate.SchemaVersion != QualificationCandidateSchema || handoff.Candidate.Reference != reference {
		return nil, e.New(e.CodeVerifyFailed, "the source handoff does not bind the selected release")
	}
	if len(handoff.Plan) == 0 || int64(len(handoff.Plan)) > factory.MaxPlanBytes {
		return nil, e.New(e.CodeProvenanceMissing, "the source handoff Plan is empty or exceeds its byte limit")
	}
	var plan factory.Plan
	if err := canonical.UnmarshalExact(handoff.Plan, &plan); err != nil {
		return nil, e.Wrap(e.CodeProvenanceMissing, err, "decoding the source handoff Plan")
	}
	got, err := plan.IdentityDigest()
	if err != nil {
		return nil, err
	}
	if got != planDigest {
		return nil, e.New(e.CodeVerifyFailed, "the source handoff Plan differs from the plan digest in the signed release metadata")
	}
	return &plan, nil
}

// authenticateRoot verifies the release root's signature under policy and reads
// the claims of the metadata it binds. It does not verify any output signature,
// evidence bundle or payload, so its result is not an AuthenticatedRelease and
// cannot stand in for one.
func (consumer *Consumer) authenticateRoot(ctx context.Context, reference string, policy VerificationPolicy) (releaseRootClaims, error) {
	if ctx == nil {
		return releaseRootClaims{}, e.New(e.CodeUsage, "release root authentication requires a context")
	}
	if err := authenticityContext(ctx); err != nil {
		return releaseRootClaims{}, err
	}
	if err := policy.Validate(); err != nil {
		return releaseRootClaims{}, err
	}
	if policy.Lane != LanePipeline || policy.Scope != ScopeAuthenticity {
		return releaseRootClaims{}, e.New(e.CodeEngineCapability, "release root authentication requires pipeline-attested authenticity scope")
	}
	if consumer == nil || (consumer.verifier == nil && consumer.verifierFor == nil) {
		return releaseRootClaims{}, e.New(e.CodeEngineCapability, "release root authentication requires a configured signature adapter")
	}
	if err := consumer.inspection.Registry.Validate(); err != nil {
		return releaseRootClaims{}, err
	}
	verifier := consumer.verifier
	if verifier == nil {
		var err error
		if verifier, err = consumer.verifierFor(policy); err != nil {
			return releaseRootClaims{}, err
		}
	}
	timeout := consumer.inspection.Timeout
	if timeout < 0 {
		return releaseRootClaims{}, e.New(e.CodeUsage, "release root authentication timeout must be positive")
	}
	if timeout == 0 {
		timeout = defaultInspectionTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if err := authenticateReleaseSubject(ctx, verifier, reference, policy); err != nil {
		return releaseRootClaims{}, err
	}
	// A nil evidence callback reads the metadata the verified root binds by
	// digest without verifying each evidence bundle.
	metadata, err := inspectReleaseMetadata(ctx, reference, consumer.inspection, nil)
	if err != nil {
		return releaseRootClaims{}, err
	}
	if err := authenticityContext(ctx); err != nil {
		return releaseRootClaims{}, err
	}
	outputs, err := rootOutputs(metadata.Outputs)
	if err != nil {
		return releaseRootClaims{}, err
	}
	return releaseRootClaims{PlanDigest: metadata.Metadata.PlanDigest, InvocationID: metadata.Metadata.InvocationID, Outputs: outputs}, nil
}

// rootOutputs lists the outputs the verified root's metadata binds, sorted by
// name. An output with no name, no reference or no digest is refused, because a
// pull by digest needs all three.
func rootOutputs(listed []delivery.PublicationOutput) ([]PublishedOutput, error) {
	outputs := make([]PublishedOutput, 0, len(listed))
	seen := map[string]bool{}
	for _, o := range listed {
		if o.Name == "" || o.Reference == "" || !canonical.IsDigest(o.Digest) {
			return nil, e.New(e.CodeProvenanceMissing, "release output %q lacks a name, a reference or a digest", o.Name)
		}
		if seen[o.Name] {
			return nil, e.New(e.CodeAmbiguous, "the release lists output %q more than once", o.Name)
		}
		seen[o.Name] = true
		output := PublishedOutput{Name: o.Name, Kind: o.Kind, Reference: o.Reference, Digest: o.Digest, Components: slices.Clone(o.Components)}
		if o.OS != "" && o.Arch != "" {
			output.Platform = o.OS + "/" + o.Arch
		}
		if o.Disk != nil {
			output.PayloadDigest = o.Disk.PayloadDigest
		}
		outputs = append(outputs, output)
	}
	sort.Slice(outputs, func(i, j int) bool { return outputs[i].Name < outputs[j].Name })
	return outputs, nil
}
