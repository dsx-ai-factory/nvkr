// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"context"
	"errors"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/factory"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/qualificationorigin"
)

func TestAuthenticateRootVerifiesOnlyTheRootAndReadsItsClaims(t *testing.T) {
	invocation := qualificationSourceFixture().value.InvocationID
	planDigest := "sha256:" + strings.Repeat("c", 64)
	fixture := newExactInputFixture(t).withReleaseMetadata(t, func(m *delivery.ReleaseMetadata) {
		m.InvocationID = invocation
		m.PlanDigest = planDigest
	})
	metadata := filepath.Join(t.TempDir(), "metadata")
	if _, err := delivery.ExportMetadata(t.Context(), fixture.layout, metadata); err != nil {
		t.Fatal(err)
	}
	verifier := &authenticityVerifier{}
	consumer := &Consumer{verifier: verifier, inspection: InspectionOptions{LayoutPath: metadata}}

	claims, err := consumer.authenticateRoot(t.Context(), fixture.reference, authenticityPolicy())
	if err != nil {
		t.Fatal(err)
	}
	if claims.InvocationID != invocation || claims.PlanDigest != planDigest {
		t.Fatalf("claims = %+v, want the metadata's invocation and plan digest", claims)
	}
	if verifier.calls != 1 || verifier.bundles != 0 {
		t.Fatalf("verified %d subjects and %d bundles, want only the root", verifier.calls, verifier.bundles)
	}
	if len(claims.Outputs) == 0 {
		t.Fatal("the root's metadata lists outputs, and none was returned")
	}
	for _, o := range claims.Outputs {
		if o.Name == "" || o.Reference == "" || !canonical.IsDigest(o.Digest) {
			t.Errorf("output = %+v, want a name, a reference and a digest", o)
		}
	}
}

func TestRootOutputsRefusesWhatAPullByDigestCannotUse(t *testing.T) {
	good := delivery.PublicationOutput{Output: delivery.Output{Name: "a", Kind: "oci", Reference: "r/a@sha256:" + strings.Repeat("a", 64), Digest: "sha256:" + strings.Repeat("a", 64), OS: "linux", Arch: "arm64", Components: []string{"c"}}}
	tests := []struct {
		name   string
		mutate func(*delivery.PublicationOutput)
	}{
		{"no name", func(o *delivery.PublicationOutput) { o.Name = "" }},
		{"no reference", func(o *delivery.PublicationOutput) { o.Reference = "" }},
		{"a digest that is not one", func(o *delivery.PublicationOutput) { o.Digest = "sha256:short" }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			bad := good
			tc.mutate(&bad)
			outputs, err := rootOutputs([]delivery.PublicationOutput{bad})
			if err == nil {
				t.Fatalf("outputs were returned: %+v", outputs)
			}
			assertCode(t, err, e.CodeProvenanceMissing)
		})
	}
	if _, err := rootOutputs([]delivery.PublicationOutput{good, good}); err == nil {
		t.Fatal("an output listed twice was accepted")
	} else {
		assertCode(t, err, e.CodeAmbiguous)
	}
	outputs, err := rootOutputs([]delivery.PublicationOutput{good})
	if err != nil || len(outputs) != 1 || outputs[0].Platform != "linux/arm64" || outputs[0].Components[0] != "c" || outputs[0].PayloadDigest != "" {
		t.Fatalf("outputs = %+v, %v", outputs, err)
	}
	// The reference and the digest are the signed ones exactly, and neither is
	// replaced by a tag or by the other.
	if outputs[0].Reference != good.Reference || outputs[0].Digest != good.Digest {
		t.Fatalf("reference/digest = %q/%q, want %q/%q", outputs[0].Reference, outputs[0].Digest, good.Reference, good.Digest)
	}
	// A wrapped output has a manifest digest in its reference that differs from
	// its raw payload digest, and each is reported as it is.
	wrapped := good
	wrapped.Reference = "r/a:tagged@sha256:" + strings.Repeat("c", 64)
	wrapped.Digest = "sha256:" + strings.Repeat("c", 64)
	wrapped.Disk = &delivery.DiskOutput{PayloadDigest: "sha256:" + strings.Repeat("d", 64)}
	got, err := rootOutputs([]delivery.PublicationOutput{wrapped})
	if err != nil || got[0].Reference != wrapped.Reference || got[0].Digest != wrapped.Digest || got[0].PayloadDigest != wrapped.Disk.PayloadDigest {
		t.Fatalf("wrapped output = %+v, %v", got, err)
	}
	disk := good
	disk.Disk = &delivery.DiskOutput{PayloadDigest: "sha256:" + strings.Repeat("b", 64)}
	outputs, err = rootOutputs([]delivery.PublicationOutput{disk})
	if err != nil || outputs[0].PayloadDigest != "sha256:"+strings.Repeat("b", 64) {
		t.Fatalf("a disk output lost its raw payload digest: %+v, %v", outputs, err)
	}
}

func TestAuthenticateRootFailsClosed(t *testing.T) {
	fixture := newExactInputFixture(t).withReleaseMetadata(t, func(m *delivery.ReleaseMetadata) {
		m.InvocationID = qualificationSourceFixture().value.InvocationID
	})
	metadata := filepath.Join(t.TempDir(), "metadata")
	if _, err := delivery.ExportMetadata(t.Context(), fixture.layout, metadata); err != nil {
		t.Fatal(err)
	}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	wrongScope := authenticityPolicy()
	wrongScope.Scope = ScopeArtifactPublication

	tests := []struct {
		name     string
		ctx      context.Context
		consumer *Consumer
		policy   VerificationPolicy
		code     e.Code
	}{
		{"a nil context", nil, &Consumer{verifier: &authenticityVerifier{}, inspection: InspectionOptions{LayoutPath: metadata}}, authenticityPolicy(), e.CodeUsage},
		{"a canceled context", canceled, &Consumer{verifier: &authenticityVerifier{}, inspection: InspectionOptions{LayoutPath: metadata}}, authenticityPolicy(), e.CodeTimeout},
		{"a scope that is not authenticity", t.Context(), &Consumer{verifier: &authenticityVerifier{}, inspection: InspectionOptions{LayoutPath: metadata}}, wrongScope, e.CodeEngineCapability},
		{"no signature adapter", t.Context(), &Consumer{inspection: InspectionOptions{LayoutPath: metadata}}, authenticityPolicy(), e.CodeEngineCapability},
		{"a root whose signature fails", t.Context(), &Consumer{verifier: &authenticityVerifier{verifyError: e.New(e.CodeSignatureInvalid, "bad signature")}, inspection: InspectionOptions{LayoutPath: metadata}}, authenticityPolicy(), e.CodeSignatureInvalid},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			claims, err := tc.consumer.authenticateRoot(tc.ctx, fixture.reference, tc.policy)
			if err == nil {
				t.Fatalf("claims were returned: %+v", claims)
			}
			assertCode(t, err, tc.code)
			if claims.PlanDigest != "" || claims.InvocationID != "" || claims.Outputs != nil {
				t.Fatalf("a failure returned claims: %+v", claims)
			}
		})
	}
}

// releaseBuildFixture is a real compiled Plan, the handoff that carries it, and
// the release reference and digest that handoff must match.
type releaseBuildFixture struct {
	reference  string
	raw        []byte
	origin     qualificationorigin.Description
	planDigest string
	plan       *factory.Plan
}

func newReleaseBuildFixture(t *testing.T) releaseBuildFixture {
	t.Helper()
	_, handoff, plan := qualificationHandoffFixture(t)
	digest, err := plan.IdentityDigest()
	if err != nil {
		t.Fatal(err)
	}
	return releaseBuildFixture{reference: handoff.Candidate.Reference, raw: qualificationHandoffJSON(t, handoff),
		origin: handoff.Source, planDigest: digest, plan: plan}
}

// planProbe records what the private callbacks were asked to do.
type planProbe struct {
	rootCalls, openCalls, closes int
	rootReference                string
	rootTrust                    VerificationPolicy
}

func (p *planProbe) root(claims releaseRootClaims, err error) authenticateRootFunc {
	return func(_ context.Context, reference string, trust VerificationPolicy) (releaseRootClaims, error) {
		p.rootCalls++
		p.rootReference, p.rootTrust = reference, trust
		return claims, err
	}
}

func (p *planProbe) handoff(origin qualificationorigin.Description, raw []byte, openErr, closeErr error) openHandoffFunc {
	return func(context.Context, qualificationorigin.RunLocator) (qualificationorigin.Description, []byte, func() error, error) {
		p.openCalls++
		if openErr != nil {
			return qualificationorigin.Description{}, nil, nil, openErr
		}
		return origin, raw, func() error { p.closes++; return closeErr }, nil
	}
}

func TestReadReleaseBuildBindsTheHandoffToTheSignedPlanDigest(t *testing.T) {
	f := newReleaseBuildFixture(t)
	probe := &planProbe{}
	claims := releaseRootClaims{PlanDigest: f.planDigest, InvocationID: f.origin.InvocationID,
		Outputs: []PublishedOutput{{Name: "a", Kind: "oci", Reference: "r/a@sha256:" + strings.Repeat("a", 64), Digest: "sha256:" + strings.Repeat("a", 64)}}}
	got, err := readReleaseBuildWithPolicy(t.Context(), f.reference, qualificationPolicyFixture(),
		probe.root(claims, nil),
		probe.handoff(f.origin, f.raw, nil, nil))
	if err != nil {
		t.Fatal(err)
	}
	if got.Release != f.reference || got.PlanDigest != f.planDigest || got.Origin != f.origin {
		t.Fatalf("build = %+v", got)
	}
	if got.Plan == nil {
		t.Fatal("no Plan was returned")
	}
	if digest, err := got.Plan.IdentityDigest(); err != nil || digest != f.planDigest {
		t.Fatalf("the returned Plan has digest %q, %v, want the signed %q", digest, err, f.planDigest)
	}
	if len(got.Outputs) != 1 || got.Outputs[0].Name != "a" {
		t.Fatalf("outputs = %+v, want the root's, kept apart from the Plan", got.Outputs)
	}
	if probe.rootCalls != 1 || probe.openCalls != 1 || probe.closes != 1 {
		t.Fatalf("root=%d open=%d closes=%d, want one each", probe.rootCalls, probe.openCalls, probe.closes)
	}
	// The root is verified on the exact reference that was read, under the
	// policy's producer identity and issuer and nothing wider.
	policy := qualificationPolicyFixture()
	builder := "https://github.com/" + policy.Source.Repository + "/" + policy.Source.Workflow + "@refs/heads/" + policy.Source.DefaultBranch
	trust := probe.rootTrust
	if probe.rootReference != f.reference {
		t.Errorf("the root was verified at %q, want %q", probe.rootReference, f.reference)
	}
	if trust.Lane != LanePipeline || trust.Scope != ScopeAuthenticity {
		t.Errorf("trust lane/scope = %s/%s, want pipeline/authenticity", trust.Lane, trust.Scope)
	}
	if trust.Issuer != "https://token.actions.githubusercontent.com" {
		t.Errorf("trust issuer = %q, want the GitHub Actions OIDC issuer", trust.Issuer)
	}
	if want := "^" + regexp.QuoteMeta(builder) + "$"; trust.IdentityRegexp != want {
		t.Errorf("trust identity = %q, want the anchored, quoted builder %q", trust.IdentityRegexp, want)
	}
}

func TestReadReleaseBuildFailsClosed(t *testing.T) {
	f := newReleaseBuildFixture(t)
	otherDigest := "sha256:" + strings.Repeat("f", 64)
	foreign := f.origin
	foreign.RunID = "999"
	foreignInvocation := "https://github.com/other/nvkr/actions/runs/42/attempts/2"

	valid := releaseRootClaims{PlanDigest: f.planDigest, InvocationID: f.origin.InvocationID}
	// References that are well formed and name another release, so each reaches
	// the comparison with the reference the handoff binds. The malformed one
	// below fails earlier, before anything is acquired.
	repository, releaseDigest, _ := strings.Cut(f.reference, "@")
	sameRepositoryOtherDigest := repository + "@sha256:" + strings.Repeat("e", 64)
	otherRepositorySameDigest := "registry.example.test/another/repository@" + releaseDigest
	tests := []struct {
		name      string
		reference string
		claims    releaseRootClaims
		rootErr   error
		origin    qualificationorigin.Description
		raw       []byte
		openErr   error
		closeErr  error
		code      e.Code
		opened    bool
	}{
		{"the root does not authenticate", f.reference, releaseRootClaims{}, e.New(e.CodeUntrustedSigner, "wrong identity"), f.origin, f.raw, nil, nil, e.CodeUntrustedSigner, false},
		{"the root names no source attempt", f.reference, releaseRootClaims{PlanDigest: f.planDigest}, nil, f.origin, f.raw, nil, nil, e.CodeProvenanceMissing, false},
		{"the root names no plan digest", f.reference, releaseRootClaims{InvocationID: f.origin.InvocationID}, nil, f.origin, f.raw, nil, nil, e.CodeProvenanceMissing, false},
		{"the root names an attempt with no number", f.reference, releaseRootClaims{PlanDigest: f.planDigest, InvocationID: "https://github.com/example/nvkr/actions/runs/42"}, nil, f.origin, f.raw, nil, nil, e.CodeProvenanceMissing, false},
		{"the root names another repository", f.reference, releaseRootClaims{PlanDigest: f.planDigest, InvocationID: foreignInvocation}, nil, f.origin, f.raw, nil, nil, e.CodeUntrustedSigner, false},
		{"the attempt cannot be opened", f.reference, valid, nil, f.origin, nil, e.New(e.CodeFetchFailed, "no handoff"), nil, e.CodeFetchFailed, true},
		{"the handoff is empty", f.reference, valid, nil, f.origin, nil, nil, nil, e.CodeProvenanceMissing, true},
		{"the handoff is not a handoff", f.reference, valid, nil, f.origin, []byte(`{"unknown":1}`), nil, nil, e.CodeProvenanceMissing, true},
		{"the handoff is from another attempt", f.reference, valid, nil, foreign, f.raw, nil, nil, e.CodeVerifyFailed, true},
		{"the requested reference is malformed", f.reference + "x", valid, nil, f.origin, f.raw, nil, nil, e.CodeUnverifiedRef, false},
		{"the handoff binds another digest in the same repository", sameRepositoryOtherDigest, valid, nil, f.origin, f.raw, nil, nil, e.CodeVerifyFailed, true},
		{"the handoff binds the same digest in another repository", otherRepositorySameDigest, valid, nil, f.origin, f.raw, nil, nil, e.CodeVerifyFailed, true},
		{"the Plan is not the one the release states", f.reference, releaseRootClaims{PlanDigest: otherDigest, InvocationID: f.origin.InvocationID}, nil, f.origin, f.raw, nil, nil, e.CodeVerifyFailed, true},
		{"the source will not close", f.reference, valid, nil, f.origin, f.raw, nil, errors.New("held"), e.CodeGateUnmet, true},
		{"the handoff has expired or been deleted", f.reference, valid, nil, f.origin, nil, e.Wrap(e.CodeVerifyFailed, qualificationorigin.ErrHandoffGone, "provider"), nil, e.CodeProvenanceMissing, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			probe := &planProbe{}
			got, err := readReleaseBuildWithPolicy(t.Context(), tc.reference, qualificationPolicyFixture(),
				probe.root(tc.claims, tc.rootErr), probe.handoff(tc.origin, tc.raw, tc.openErr, tc.closeErr))
			if err == nil {
				t.Fatalf("a description was returned: %+v", got)
			}
			assertCode(t, err, tc.code)
			if got.Release != "" || got.PlanDigest != "" || got.Origin != (qualificationorigin.Description{}) || got.Plan != nil || len(got.Outputs) != 0 {
				t.Fatalf("a failure returned a description: %+v", got)
			}
			if opened := probe.openCalls > 0; opened != tc.opened {
				t.Fatalf("the attempt was opened = %v, want %v", opened, tc.opened)
			}
			if probe.openCalls == 1 && tc.openErr == nil && probe.closes != 1 {
				t.Fatalf("the source was closed %d times, want once", probe.closes)
			}
		})
	}
}

func TestReadReleaseBuildAdmitsBeforeWork(t *testing.T) {
	f := newReleaseBuildFixture(t)
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	tests := []struct {
		name      string
		ctx       context.Context
		reference string
		code      e.Code
	}{
		{"a nil context", nil, f.reference, e.CodeUsage},
		{"a canceled context", canceled, f.reference, e.CodeTimeout},
		{"a mutable reference", t.Context(), "registry.example.test/product:latest", e.CodeUnverifiedRef},
		{"a URL", t.Context(), "https://" + f.reference, e.CodeUnverifiedRef},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			probe := &planProbe{}
			_, err := readReleaseBuildWithPolicy(tc.ctx, tc.reference, qualificationPolicyFixture(),
				probe.root(releaseRootClaims{}, nil), probe.handoff(f.origin, f.raw, nil, nil))
			assertCode(t, err, tc.code)
			if probe.rootCalls != 0 || probe.openCalls != 0 {
				t.Fatal("admission failed after work started")
			}
		})
	}
	t.Run("missing dependencies", func(t *testing.T) {
		_, err := readReleaseBuildWithPolicy(t.Context(), f.reference, qualificationPolicyFixture(), nil, nil)
		assertCode(t, err, e.CodeInternal)
	})
}

func TestReadReleaseBuildSaysWhenTheHandoffIsGone(t *testing.T) {
	f := newReleaseBuildFixture(t)
	claims := releaseRootClaims{PlanDigest: f.planDigest, InvocationID: f.origin.InvocationID}
	gone := e.Wrap(e.CodeVerifyFailed, qualificationorigin.ErrHandoffGone, "provider")
	_, err := readReleaseBuildWithPolicy(t.Context(), f.reference, qualificationPolicyFixture(),
		(&planProbe{}).root(claims, nil), (&planProbe{}).handoff(f.origin, nil, gone, nil))
	assertCode(t, err, e.CodeProvenanceMissing)
	if !strings.Contains(err.Error(), "can no longer be read") {
		t.Fatalf("err = %v, want a message that says the release can no longer be read", err)
	}
	// A handoff that is present and wrong keeps its own code and does not read as expired.
	_, err = readReleaseBuildWithPolicy(t.Context(), f.reference, qualificationPolicyFixture(),
		(&planProbe{}).root(claims, nil), (&planProbe{}).handoff(f.origin, nil, e.New(e.CodeVerifyFailed, "mismatch"), nil))
	assertCode(t, err, e.CodeVerifyFailed)
	if strings.Contains(err.Error(), "can no longer be read") {
		t.Fatalf("a mismatched handoff reads as expired: %v", err)
	}
}

func TestReadReleaseBuildRefusesAHandoffWhosePlanWasEdited(t *testing.T) {
	f := newReleaseBuildFixture(t)
	var handoff QualificationHandoff
	if err := canonical.UnmarshalExact(f.raw, &handoff); err != nil {
		t.Fatal(err)
	}
	var plan factory.Plan
	if err := canonical.UnmarshalExact(handoff.Plan, &plan); err != nil {
		t.Fatal(err)
	}
	var edited bool
	for i := range plan.Builds {
		for j := range plan.Builds[i].ResolvedComponents {
			if c := &plan.Builds[i].ResolvedComponents[j]; c.FromSource && c.Tag != "" {
				c.Tag += "-edited"
				edited = true
			}
		}
	}
	if !edited {
		t.Fatal("the fixture has no component built from a tagged source to edit")
	}
	handoff.Plan = qualificationHandoffJSON(t, plan)
	claims := releaseRootClaims{PlanDigest: f.planDigest, InvocationID: f.origin.InvocationID}
	got, err := readReleaseBuildWithPolicy(t.Context(), f.reference, qualificationPolicyFixture(),
		(&planProbe{}).root(claims, nil), (&planProbe{}).handoff(f.origin, qualificationHandoffJSON(t, handoff), nil, nil))
	if err == nil {
		t.Fatalf("an edited Plan was returned: %+v", got)
	}
	if got.Plan != nil || got.PlanDigest != "" {
		t.Fatalf("a failure returned %+v", got)
	}
	// The edit changes the Plan, so it fails Plan validation before the digest
	// comparison is reached, and it is refused either way.
	assertCode(t, err, e.CodeUnverifiedRef)
}

func TestRootOutputsKeepsAnAPTOutputsDigestApartFromItsReference(t *testing.T) {
	apt := delivery.PublicationOutput{Output: delivery.Output{
		Name: "apt", Kind: "apt-repository",
		Reference: "registry.example.test/nvkr/apt@sha256:" + strings.Repeat("a", 64),
		Digest:    "sha256:" + strings.Repeat("b", 64),
	}}
	got, err := rootOutputs([]delivery.PublicationOutput{apt})
	if err != nil {
		t.Fatal(err)
	}
	_, referenceDigest, _ := strings.Cut(got[0].Reference, "@")
	if got[0].Digest != apt.Digest || referenceDigest != "sha256:"+strings.Repeat("a", 64) || got[0].Digest == referenceDigest {
		t.Fatalf("output = %+v, want the semantic digest kept apart from the pull digest in the reference", got[0])
	}
}
