// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestAuthenticateRootVerifiesOnlyTheRootAndReadsItsClaims(t *testing.T) {
	planDigest := "sha256:" + strings.Repeat("c", 64)
	fixture := newExactInputFixture(t).withReleaseMetadata(t, func(m *delivery.ReleaseMetadata) {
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
	if claims.PlanDigest != planDigest {
		t.Fatalf("claims = %+v, want the metadata's plan digest", claims)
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
			outputs, err := rootOutputs([]delivery.PublicationOutput{bad}, nil)
			if err == nil {
				t.Fatalf("outputs were returned: %+v", outputs)
			}
			assertCode(t, err, e.CodeProvenanceMissing)
		})
	}
	if _, err := rootOutputs([]delivery.PublicationOutput{good, good}, nil); err == nil {
		t.Fatal("an output listed twice was accepted")
	} else {
		assertCode(t, err, e.CodeAmbiguous)
	}
	outputs, err := rootOutputs([]delivery.PublicationOutput{good}, nil)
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
	got, err := rootOutputs([]delivery.PublicationOutput{wrapped}, nil)
	if err != nil || got[0].Reference != wrapped.Reference || got[0].Digest != wrapped.Digest || got[0].PayloadDigest != wrapped.Disk.PayloadDigest {
		t.Fatalf("wrapped output = %+v, %v", got, err)
	}
	disk := good
	disk.Disk = &delivery.DiskOutput{PayloadDigest: "sha256:" + strings.Repeat("b", 64)}
	outputs, err = rootOutputs([]delivery.PublicationOutput{disk}, nil)
	if err != nil || outputs[0].PayloadDigest != "sha256:"+strings.Repeat("b", 64) {
		t.Fatalf("a disk output lost its raw payload digest: %+v, %v", outputs, err)
	}
}

func TestAuthenticateRootFailsClosed(t *testing.T) {
	fixture := newExactInputFixture(t).withReleaseMetadata(t, func(m *delivery.ReleaseMetadata) {})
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
			if claims.PlanDigest != "" || claims.Outputs != nil {
				t.Fatalf("a failure returned claims: %+v", claims)
			}
		})
	}
}

// planProbe records what the private callback was asked to do.
type planProbe struct {
	rootCalls     int
	rootReference string
	rootTrust     VerificationPolicy
}

func (p *planProbe) root(claims releaseRootClaims, err error) authenticateRootFunc {
	return func(_ context.Context, reference string, trust VerificationPolicy) (releaseRootClaims, error) {
		p.rootCalls++
		p.rootReference, p.rootTrust = reference, trust
		return claims, err
	}
}

const releaseBuildReference = "registry.example.test/product/releases@sha256:" + "1111111111111111111111111111111111111111111111111111111111111111"

func TestReadReleaseBuildReadsTheSignedRootAndNothingElse(t *testing.T) {
	probe := &planProbe{}
	planDigest := "sha256:" + strings.Repeat("c", 64)
	claims := releaseRootClaims{PlanDigest: planDigest, Outputs: []PublishedOutput{{
		Name: "a", Kind: "oci", Reference: "r/a@sha256:" + strings.Repeat("a", 64), Digest: "sha256:" + strings.Repeat("a", 64),
		Sources: []PublishedSource{{Component: "c", Repo: "https://example.test/one", Tag: "cli/v1.0.0", Commit: strings.Repeat("a", 40), TreeHash: strings.Repeat("b", 40)}},
	}}}
	got, err := readReleaseBuildWithPolicy(t.Context(), releaseBuildReference, qualificationPolicyFixture(), probe.root(claims, nil))
	if err != nil {
		t.Fatal(err)
	}
	if got.Release != releaseBuildReference || got.PlanDigest != planDigest || len(got.Outputs) != 1 || got.Outputs[0].Sources[0].Tag != "cli/v1.0.0" {
		t.Fatalf("build = %+v", got)
	}
	if probe.rootCalls != 1 {
		t.Fatalf("root verified %d times, want once", probe.rootCalls)
	}
	// The root is verified on the exact reference that was read, under the
	// policy's producer identity and issuer and nothing wider.
	policy := qualificationPolicyFixture()
	builder := "https://github.com/" + policy.Source.Repository + "/" + policy.Source.Workflow + "@refs/heads/" + policy.Source.DefaultBranch
	trust := probe.rootTrust
	if probe.rootReference != releaseBuildReference {
		t.Errorf("the root was verified at %q, want %q", probe.rootReference, releaseBuildReference)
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
	valid := releaseRootClaims{PlanDigest: "sha256:" + strings.Repeat("c", 64)}
	tests := []struct {
		name      string
		reference string
		claims    releaseRootClaims
		rootErr   error
		code      e.Code
		verified  bool
	}{
		{"the root does not authenticate", releaseBuildReference, releaseRootClaims{}, e.New(e.CodeUntrustedSigner, "wrong identity"), e.CodeUntrustedSigner, true},
		{"the root names no plan digest", releaseBuildReference, releaseRootClaims{}, nil, e.CodeProvenanceMissing, true},
		{"the requested reference is malformed", releaseBuildReference + "x", valid, nil, e.CodeUnverifiedRef, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			probe := &planProbe{}
			got, err := readReleaseBuildWithPolicy(t.Context(), tc.reference, qualificationPolicyFixture(), probe.root(tc.claims, tc.rootErr))
			if err == nil {
				t.Fatalf("a description was returned: %+v", got)
			}
			assertCode(t, err, tc.code)
			if got.Release != "" || got.PlanDigest != "" || len(got.Outputs) != 0 {
				t.Fatalf("a failure returned a description: %+v", got)
			}
			if verified := probe.rootCalls > 0; verified != tc.verified {
				t.Fatalf("the root was verified = %v, want %v", verified, tc.verified)
			}
		})
	}
}

// A Tekton policy names no hosted producer workflow, so the root cannot be
// verified against one, and the reader refuses it before any work.
func TestReadReleaseBuildRefusesATektonPolicy(t *testing.T) {
	probe := &planProbe{}
	got, err := readReleaseBuildWithPolicy(t.Context(), releaseBuildReference, tektonPolicyFixture(t),
		probe.root(releaseRootClaims{PlanDigest: "sha256:" + strings.Repeat("c", 64)}, nil))
	if err == nil {
		t.Fatalf("a description was returned: %+v", got)
	}
	assertCode(t, err, e.CodeEngineCapability)
	if probe.rootCalls != 0 {
		t.Fatal("the root was verified against a builder identity built from an empty hosted source")
	}
}

// The public entry point refuses a Tekton policy right after loading it, before
// the pinned signature tool is looked at. The policy names a signature tool that
// does not exist, so a refusal that came after the tool check would carry another
// code.
func anonymousQualificationOptions() QualificationRuntimeOptions {
	var options QualificationRuntimeOptions
	options.Registry.Anonymous = true
	return options
}

func TestReadReleaseBuildRefusesATektonPolicyBeforeTouchingTheSignatureTool(t *testing.T) {
	policy := tektonPolicyFixture(t)
	policy.Cosign.Path = filepath.Join(t.TempDir(), "no-such-cosign")
	raw, err := json.Marshal(policy)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "policy.json")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := ReadReleaseBuild(t.Context(), releaseBuildReference, path, anonymousQualificationOptions())
	if err == nil {
		t.Fatalf("a description was returned: %+v", got)
	}
	assertCode(t, err, e.CodeEngineCapability)
	// Unsupported hosts are refused before policy I/O. On Linux, the policy
	// refusal still precedes the missing signature tool's identical error code.
	want := "Tekton qualification policy"
	if runtime.GOOS != "linux" {
		want = "artifact qualification requires Linux pinned-executable verification"
	}
	if !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "cosign executable") {
		t.Fatalf("err = %v, want %q before the signature tool check", err, want)
	}
	if got.Release != "" || got.PlanDigest != "" || len(got.Outputs) != 0 {
		t.Fatalf("a refusal returned a description: %+v", got)
	}
}

func TestReadReleaseBuildAdmitsBeforeWork(t *testing.T) {
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	tests := []struct {
		name      string
		ctx       context.Context
		reference string
		code      e.Code
	}{
		{"a nil context", nil, releaseBuildReference, e.CodeUsage},
		{"a canceled context", canceled, releaseBuildReference, e.CodeTimeout},
		{"a mutable reference", t.Context(), "registry.example.test/product:latest", e.CodeUnverifiedRef},
		{"a URL", t.Context(), "https://" + releaseBuildReference, e.CodeUnverifiedRef},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			probe := &planProbe{}
			_, err := readReleaseBuildWithPolicy(tc.ctx, tc.reference, qualificationPolicyFixture(), probe.root(releaseRootClaims{}, nil))
			assertCode(t, err, tc.code)
			if probe.rootCalls != 0 {
				t.Fatal("admission failed after work started")
			}
		})
	}
	t.Run("missing dependency", func(t *testing.T) {
		_, err := readReleaseBuildWithPolicy(t.Context(), releaseBuildReference, qualificationPolicyFixture(), nil)
		assertCode(t, err, e.CodeInternal)
	})
}

// The release's SBOMs are what says which source each output was built from, so
// the sources must come out of a real publication's authenticated root and not
// only out of a hand-built description.
func TestAuthenticateRootReadsEachOutputsSourcesFromItsSBOMs(t *testing.T) {
	layout, _, _, sources := exportReleaseFixture(t)
	inspection, err := delivery.Inspect(t.Context(), layout)
	if err != nil {
		t.Fatal(err)
	}
	metadata := filepath.Join(t.TempDir(), "metadata")
	if _, err := delivery.ExportMetadata(t.Context(), layout, metadata); err != nil {
		t.Fatal(err)
	}
	reference := "registry.example.test/product/releases@" + inspection.RootDigest
	consumer := &Consumer{verifier: &authenticityVerifier{}, inspection: InspectionOptions{LayoutPath: metadata}}
	claims, err := consumer.authenticateRoot(t.Context(), reference, authenticityPolicy())
	if err != nil {
		t.Fatal(err)
	}
	if len(claims.Outputs) != len(sources)+1 {
		t.Fatalf("outputs = %d, want one for each of the %d sourced components and the acquired one", len(claims.Outputs), len(sources))
	}
	for _, o := range claims.Outputs {
		want, sourced := sources[o.Name]
		if !sourced {
			if len(o.Sources) != 0 {
				t.Errorf("%s has sources %+v, want none for an acquired component", o.Name, o.Sources)
			}
			continue
		}
		wantSource := PublishedSource{Component: o.Name, Repo: want.Repo, Tag: want.Tag, Commit: want.Commit, TreeHash: want.TreeHash}
		if len(o.Sources) != 1 || o.Sources[0] != wantSource {
			t.Errorf("%s sources = %+v, want [%+v]", o.Name, o.Sources, wantSource)
		}
	}
}

func evidenceFor(component, tag string, outputs ...string) delivery.PublicationEvidence {
	return delivery.PublicationEvidence{
		Binding: delivery.EvidenceBinding{Component: component, Outputs: outputs},
		Source:  &delivery.PublicationSource{Repo: "https://example.test/" + component, Tag: tag, Commit: strings.Repeat("a", 40), TreeHash: strings.Repeat("b", 40)},
	}
}

func TestEvidenceSourcesKeepsEachOutputsOwnSource(t *testing.T) {
	listed := []delivery.PublicationOutput{{Output: delivery.Output{Name: "one"}}, {Output: delivery.Output{Name: "two"}}}
	// Two stages of one component's SBOM agree and count once. A sibling output
	// that pins the same component at another tag keeps its own.
	evidence := []delivery.PublicationEvidence{
		evidenceFor("ctl", "v1.0.0", "one"), evidenceFor("ctl", "v1.0.0", "one"),
		evidenceFor("ctl", "v1.1.0", "two"),
	}
	got, err := evidenceSources(listed, evidence)
	if err != nil {
		t.Fatal(err)
	}
	if len(got["one"]) != 1 || got["one"][0].Tag != "v1.0.0" || len(got["two"]) != 1 || got["two"][0].Tag != "v1.1.0" {
		t.Fatalf("sources = %+v", got)
	}
	// An evidence object with no source is a component built from something else.
	got, err = evidenceSources(listed, []delivery.PublicationEvidence{{Binding: delivery.EvidenceBinding{Component: "x", Outputs: []string{"one"}}}})
	if err != nil || len(got) != 0 {
		t.Fatalf("an acquired component produced sources: %+v, %v", got, err)
	}
}

// evidenceOn is evidence for one platform child of an image index.
func evidenceOn(platform, component, tag string, outputs ...string) delivery.PublicationEvidence {
	ev := evidenceFor(component, tag, outputs...)
	ev.Binding.Platform = platform
	ev.Source.Commit = strings.Repeat(string(tag[len(tag)-1]), 40)
	return ev
}

// An image index can bind one component at different revisions in its amd64 and
// arm64 children, and each child's source is kept apart.
func TestEvidenceSourcesKeepsEachPlatformChildsSource(t *testing.T) {
	listed := []delivery.PublicationOutput{{Output: delivery.Output{Name: "index"}}}
	evidence := []delivery.PublicationEvidence{
		evidenceOn("linux/amd64", "svc", "v1.0.1", "index"), evidenceOn("linux/amd64", "svc", "v1.0.1", "index"),
		evidenceOn("linux/arm64", "svc", "v1.0.2", "index"), evidenceOn("linux/arm64", "svc", "v1.0.2", "index"),
	}
	got, err := evidenceSources(listed, evidence)
	if err != nil {
		t.Fatal(err)
	}
	sources := got["index"]
	if len(sources) != 2 || sources[0].Platform != "linux/amd64" || sources[0].Tag != "v1.0.1" || sources[1].Platform != "linux/arm64" || sources[1].Tag != "v1.0.2" {
		t.Fatalf("sources = %+v, want one for each platform with its own tag", sources)
	}
	// The stages of one platform still have to agree.
	evidence[1] = evidenceOn("linux/amd64", "svc", "v1.0.9", "index")
	if _, err := evidenceSources(listed, evidence); err == nil {
		t.Fatal("two stages of one platform that record different sources were accepted")
	} else {
		assertCode(t, err, e.CodeVerifyFailed)
	}
}

// A component that one stage records as built from a source and another stage
// records as built from none is a disagreement, not a source.
func TestEvidenceSourcesRefusesStagesThatDisagreeAboutHavingASource(t *testing.T) {
	listed := []delivery.PublicationOutput{{Output: delivery.Output{Name: "one"}}}
	acquired := delivery.PublicationEvidence{Binding: delivery.EvidenceBinding{Component: "ctl", Outputs: []string{"one"}}}
	for name, evidence := range map[string][]delivery.PublicationEvidence{
		"a source first":  {evidenceFor("ctl", "v1.0.0", "one"), acquired},
		"a source second": {acquired, evidenceFor("ctl", "v1.0.0", "one")},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := evidenceSources(listed, evidence)
			if err == nil {
				t.Fatalf("sources were returned: %+v", got)
			}
			assertCode(t, err, e.CodeVerifyFailed)
		})
	}
	// Stages that agree that there is no source leave the component without one.
	got, err := evidenceSources(listed, []delivery.PublicationEvidence{acquired, acquired})
	if err != nil || len(got) != 0 {
		t.Fatalf("a component built from no source produced %+v, %v", got, err)
	}
}

// evidenceAt places evidence at an evidence stage and subject kind.
func evidenceAt(ev delivery.PublicationEvidence, stage, subjectKind string) delivery.PublicationEvidence {
	ev.Binding.Stage, ev.Binding.SubjectKind = stage, subjectKind
	return ev
}

// silentEvidence is evidence for a component that records no source.
func silentEvidence(component, stage, subjectKind string, outputs ...string) delivery.PublicationEvidence {
	return evidenceAt(delivery.PublicationEvidence{Binding: delivery.EvidenceBinding{Component: component, Outputs: outputs}}, stage, subjectKind)
}

// A bundle's source-build stage records the source of its archive, and its
// packaging stage describes the packaged files and records none. The producer
// writes the two stages that way, so the pair is one source and not a disagreement.
func TestEvidenceSourcesAcceptsABundlesPackagingStageThatRecordsNoSource(t *testing.T) {
	listed := []delivery.PublicationOutput{{Output: delivery.Output{Name: "one"}}}
	for _, kind := range []string{"bundle", "helm-bundle"} {
		built := evidenceAt(evidenceFor("chart", "v1.0.0", "one"), "source-build", "source-archive")
		packaged := silentEvidence("chart", "packaging", kind, "one")
		for name, evidence := range map[string][]delivery.PublicationEvidence{
			"the source stage first":    {built, packaged},
			"the packaging stage first": {packaged, built},
		} {
			t.Run(kind+"/"+name, func(t *testing.T) {
				got, err := evidenceSources(listed, evidence)
				if err != nil {
					t.Fatal(err)
				}
				if len(got["one"]) != 1 || got["one"][0].Tag != "v1.0.0" || got["one"][0].Repo != "https://example.test/chart" {
					t.Fatalf("sources = %+v, want the source-build stage's source", got)
				}
			})
		}
	}
	t.Run("a bundle with no source anywhere has none", func(t *testing.T) {
		got, err := evidenceSources(listed, []delivery.PublicationEvidence{silentEvidence("chart", "packaging", "bundle", "one")})
		if err != nil || len(got) != 0 {
			t.Fatalf("a bundle built from no source produced %+v, %v", got, err)
		}
	})
}

// The exception is the packaging stage of a bundle beside a source-build stage that
// records the source, and nothing wider. Every other way two stages can disagree
// about the source is still refused.
func TestEvidenceSourcesStillRefusesDisagreementOutsideABundlesPackagingStage(t *testing.T) {
	listed := []delivery.PublicationOutput{{Output: delivery.Output{Name: "one"}}}
	built := evidenceAt(evidenceFor("chart", "v1.0.0", "one"), "source-build", "source-archive")
	tests := []struct {
		name     string
		evidence []delivery.PublicationEvidence
	}{
		{"a silent packaging stage of another subject kind", []delivery.PublicationEvidence{built, silentEvidence("chart", "packaging", "oci-layout", "one")}},
		{"a silent packaging stage with no subject kind", []delivery.PublicationEvidence{built, silentEvidence("chart", "packaging", "", "one")}},
		{"a silent stage that is not packaging", []delivery.PublicationEvidence{built, silentEvidence("chart", "build-output", "bundle", "one")}},
		{"a silent source-build stage", []delivery.PublicationEvidence{built, silentEvidence("chart", "source-build", "source-archive", "one")}},
		{"a stage with no stage name", []delivery.PublicationEvidence{built, silentEvidence("chart", "", "bundle", "one")}},
		{"a silent packaging stage beside a source that no source-build stage recorded", []delivery.PublicationEvidence{
			evidenceAt(evidenceFor("chart", "v1.0.0", "one"), "build-output", "oci-layout"), silentEvidence("chart", "packaging", "bundle", "one")}},
		{"a packaging stage that records another source", []delivery.PublicationEvidence{
			built, evidenceAt(evidenceFor("chart", "v1.0.1", "one"), "packaging", "bundle")}},
		{"a silent packaging stage and another silent stage beside the source", []delivery.PublicationEvidence{
			built, silentEvidence("chart", "packaging", "bundle", "one"), silentEvidence("chart", "build-output", "bundle", "one")}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := evidenceSources(listed, tc.evidence)
			if err == nil {
				t.Fatalf("sources were returned: %+v", got)
			}
			assertCode(t, err, e.CodeVerifyFailed)
			// The order the stages arrive in does not decide the outcome.
			reversed := slices.Clone(tc.evidence)
			slices.Reverse(reversed)
			if _, err := evidenceSources(listed, reversed); err == nil {
				t.Fatal("the reversed stages were accepted")
			}
		})
	}
	t.Run("a sibling output's silent packaging stage does not excuse this output", func(t *testing.T) {
		two := []delivery.PublicationOutput{{Output: delivery.Output{Name: "one"}}, {Output: delivery.Output{Name: "two"}}}
		_, err := evidenceSources(two, []delivery.PublicationEvidence{
			built, silentEvidence("chart", "packaging", "bundle", "two"), silentEvidence("chart", "build-output", "bundle", "one")})
		if err == nil {
			t.Fatal("a silent stage of output one was excused by the packaging stage of output two")
		}
		assertCode(t, err, e.CodeVerifyFailed)
	})
}

func TestEvidenceSourcesFailsClosed(t *testing.T) {
	listed := []delivery.PublicationOutput{{Output: delivery.Output{Name: "one"}}}
	missing := func(edit func(*delivery.PublicationSource)) delivery.PublicationEvidence {
		ev := evidenceFor("ctl", "v1.0.0", "one")
		edit(ev.Source)
		return ev
	}
	tests := []struct {
		name     string
		evidence []delivery.PublicationEvidence
		code     e.Code
	}{
		{"a source with no tag, as in an SBOM from before the tag was recorded", []delivery.PublicationEvidence{missing(func(s *delivery.PublicationSource) { s.Tag = "" })}, e.CodeProvenanceMissing},
		{"a source with no repository", []delivery.PublicationEvidence{missing(func(s *delivery.PublicationSource) { s.Repo = "" })}, e.CodeProvenanceMissing},
		{"a source with no commit", []delivery.PublicationEvidence{missing(func(s *delivery.PublicationSource) { s.Commit = "" })}, e.CodeProvenanceMissing},
		{"a source with no tree hash", []delivery.PublicationEvidence{missing(func(s *delivery.PublicationSource) { s.TreeHash = "" })}, e.CodeProvenanceMissing},
		{"a source for no named component", []delivery.PublicationEvidence{evidenceFor("", "v1.0.0", "one")}, e.CodeProvenanceMissing},
		{"an SBOM bound to an output the release does not list", []delivery.PublicationEvidence{evidenceFor("ctl", "v1.0.0", "other")}, e.CodeVerifyFailed},
		{"two SBOMs of one component that disagree", []delivery.PublicationEvidence{evidenceFor("ctl", "v1.0.0", "one"), evidenceFor("ctl", "v1.0.1", "one")}, e.CodeVerifyFailed},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := evidenceSources(listed, tc.evidence)
			if err == nil {
				t.Fatalf("sources were returned: %+v", got)
			}
			assertCode(t, err, tc.code)
		})
	}
}

func TestRootOutputsKeepsAnAPTOutputsDigestApartFromItsReference(t *testing.T) {
	apt := delivery.PublicationOutput{Output: delivery.Output{
		Name: "apt", Kind: "apt-repository",
		Reference: "registry.example.test/nvkr/apt@sha256:" + strings.Repeat("a", 64),
		Digest:    "sha256:" + strings.Repeat("b", 64),
	}}
	got, err := rootOutputs([]delivery.PublicationOutput{apt}, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, referenceDigest, _ := strings.Cut(got[0].Reference, "@")
	if got[0].Digest != apt.Digest || referenceDigest != "sha256:"+strings.Repeat("a", 64) || got[0].Digest == referenceDigest {
		t.Fatalf("output = %+v, want the semantic digest kept apart from the pull digest in the reference", got[0])
	}
}
