// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"regexp"
	"testing"
	"time"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	authored "github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/provenance"
)

// Under the local profile the key names the signer and the predicate names the
// local builder and this Run's one invocation; a hosted builder is refused.
func TestLocalProfilePredicateNamesTheLocalBuilder(t *testing.T) {
	plan := localPublicationPlan(t)
	digest, err := plan.IdentityDigest()
	if err != nil {
		t.Fatal(err)
	}
	started := time.Unix(100, 0).UTC()
	run := *plan
	run.localRun = started
	for _, tc := range []struct {
		name    string
		builder string
		start   time.Time
		code    e.Code
	}{
		{"this Run", provenance.LocalBuilderID, started, ""},
		{"another local Run", provenance.LocalBuilderID, started.Add(time.Minute), e.CodeVerifyFailed},
		{"hosted builder", "https://github.com/example/nvkr/.github/workflows/release.yml@refs/heads/main", started, e.CodeVerifyFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			candidate, err := provenance.NewLocalRunContext(digest, tc.start, tc.start.Add(time.Second))
			if err != nil {
				t.Fatal(err)
			}
			raw, err := productionPredicateForRun(&run, plan.Environment.Signing, hostedPredicateRun{builderID: tc.builder,
				invocationID: candidate.InvocationID(), startedOn: tc.start, finishedOn: tc.start.Add(time.Second)})
			if err != nil {
				t.Fatal(err)
			}
			err = validateHostedProductionPredicate(raw, &run, plan.Environment.Signing)
			if tc.code == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			assertFactoryErrorCode(t, err, tc.code)
		})
	}
	// A Plan that is not an executing Run has no invocation to bind, so its
	// predicate is refused rather than checked by builder name alone.
	raw, err := productionPredicateForRun(&run, plan.Environment.Signing, hostedPredicateRun{builderID: provenance.LocalBuilderID,
		invocationID: "unbound", startedOn: started, finishedOn: started.Add(time.Second)})
	if err != nil {
		t.Fatal(err)
	}
	assertFactoryErrorCode(t, validateHostedProductionPredicate(raw, plan, plan.Environment.Signing), e.CodeEngineCapability)
}

// The local profile admits per-output publication; every other local Run
// still refuses it before work.
func TestLocalProfileAdmitsPerOutputPublication(t *testing.T) {
	plan := localPublicationPlan(t, func(environment *authored.Environment) { environment.Publication.Mode = "per-output-v1" })
	if !PerOutputPublication(plan) {
		t.Fatal("fixture does not select per-output publication")
	}
	if err := AdmitLocalPlan(t.Context(), plan); err != nil {
		t.Fatal(err)
	}
	base := signedTestPlan(t, cosignSigningProfile(), Target{Kind: TargetOCI, Ref: "127.0.0.1:5000/nvkr-tools:latest", Anonymous: true, PlainHTTP: true})
	environment := base.Environment.Clone()
	environment.Publication.Mode = "per-output-v1"
	stack, err := catalog.ApplyStack(base.CatalogSnapshot)
	if err != nil {
		t.Fatal(err)
	}
	hosted, err := Compile(t.Context(), base.Definition, environment, stack, base.GeneratorVersion)
	if err != nil {
		t.Fatal(err)
	}
	assertFactoryErrorCode(t, admitLocalPlanBase(t.Context(), hosted), e.CodeEngineCapability)
}

// Production builds contain no mock disk producer: every mock hook is inert
// even for a local profile Plan.
func TestLocalBootMockIsAbsentFromProductionBuilds(t *testing.T) {
	if localBootMockBuild {
		t.Skip("nvkrbootmock build")
	}
	plan := localPublicationPlan(t)
	if localBootMock(plan) || localBootMockBinding(plan, "hello") != nil {
		t.Fatal("production build activated the mock disk")
	}
	for _, node := range plan.Graph.Nodes {
		if _, role := localMockDiskNode(plan, node); role != "" {
			t.Fatalf("production build routed %s to the mock disk", node.ID)
		}
	}
	options, deps := LocalRunOptions{}, productionLocalRunDeps()
	applyLocalBootMock(plan, &options, &deps)
	if options.vmResolver != nil || deps.makeDisk == nil {
		t.Fatal("production build replaced the VM producer")
	}
}

// profileBootPlan turns the hosted boot fixture into a local publication
// profile Plan with a loopback selective destination.
func profileBootPlan(t *testing.T, edit func(*authored.Environment)) *Plan {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	plan, _ := bootPlanFixtureWith(t, func(environment *authored.Environment) {
		environment.GitHubARC, environment.DiskEvidence, environment.RunsOn, environment.GitHubRunners = "", "", "", nil
		environment.Publication.RepositoryPrefix, environment.Publication.Anonymous, environment.Publication.PlainHTTP = "127.0.0.1:5000/local", true, true
		environment.Publication.CredentialRef = ""
		environment.Signing = &authored.Signing{Mode: SigningModeCosign, Identity: "^" + regexp.QuoteMeta(authored.LocalKeyIdentity) + "$", Issuer: authored.LocalKeyIssuer}
		environment.LocalPublication = &authored.LocalPublication{Signer: authored.LocalSignerEphemeralKey,
			PublicKey: string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))}
		destination := &environment.Publication.ObjectStores[0]
		destination.S3.Endpoint, destination.S3.Addressing, destination.S3.RoleRef = "https://127.0.0.1:9000", "path", ""
		destination.Serving.Origin = "https://127.0.0.1:9000"
		if edit != nil {
			edit(environment)
		}
	})
	return plan
}

// The local profile admits a selective boot Plan for local execution; the
// same selection outside the profile is still refused before work.
func TestLocalProfileAdmitsSelectiveBoot(t *testing.T) {
	plan := profileBootPlan(t, nil)
	if plan.BootPublication == nil || plan.Environment.LocalPublication == nil {
		t.Fatal("fixture is not a profile boot Plan")
	}
	if err := AdmitLocalPlan(t.Context(), plan); err != nil {
		t.Fatal(err)
	}
	hosted, _ := bootPlanFixture(t)
	assertFactoryErrorCode(t, AdmitLocalPlan(t.Context(), hosted), e.CodeEngineCapability)
}

// ReferenceRelease authenticates only a completed, publishing profile Run.
func TestLocalReferenceReleaseRequiresAPublishingProfileRun(t *testing.T) {
	profile := localPublicationPlan(t)
	hosted := signedTestPlan(t, cosignSigningProfile(), ghcrTarget())
	for _, tc := range []struct {
		name   string
		result *LocalRunResult
	}{
		{"no result", nil},
		{"no executed Plan", &LocalRunResult{}},
		{"outside the profile", &LocalRunResult{runPlan: hosted}},
		{"unstarted profile Run", &LocalRunResult{runPlan: profile}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := tc.result.ReferenceRelease(t.Context())
			assertFactoryErrorCode(t, err, e.CodeEngineCapability)
		})
	}
}
