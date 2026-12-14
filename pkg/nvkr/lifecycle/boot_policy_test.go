// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"regexp"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func selectedBootPolicyFixture() VerificationPolicy {
	return VerificationPolicy{Lane: LanePipeline, Scope: ScopeSelectedBootArtifacts,
		IdentityRegexp: "^https://github.com/example/nvkr/.*$", Issuer: "https://token.actions.githubusercontent.com"}
}

func TestSelectedBootPolicySeparatesScopeBeforeWork(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*VerificationPolicy)
		code e.Code
	}{
		{name: "selected"},
		{name: "guest disk evidence", edit: func(p *VerificationPolicy) { p.MinimumDiskEvidence = DiskEvidenceGuestInventory }},
		{name: "retired strict disk evidence", edit: func(p *VerificationPolicy) { p.MinimumDiskEvidence = DiskEvidenceStrict }, code: e.CodeTrustPolicyMissing},
		{name: "authenticity", edit: func(p *VerificationPolicy) { p.Scope = ScopeAuthenticity }, code: e.CodeEngineCapability},
		{name: "whole publication", edit: func(p *VerificationPolicy) { p.Scope = ScopeArtifactPublication }, code: e.CodeEngineCapability},
		{name: "release", edit: func(p *VerificationPolicy) { p.Scope = ScopeRelease }, code: e.CodeEngineCapability},
		{name: "qualified release", edit: func(p *VerificationPolicy) { p.Lane, p.Scope = LaneQualified, ScopeRelease }, code: e.CodeEngineCapability},
		{name: "missing signer", edit: func(p *VerificationPolicy) { p.IdentityRegexp = "" }, code: e.CodeTrustPolicyMissing},
		{name: "unknown evidence", edit: func(p *VerificationPolicy) { p.MinimumDiskEvidence = "checksum-only" }, code: e.CodeTrustPolicyMissing},
	} {
		t.Run(tc.name, func(t *testing.T) {
			policy := selectedBootPolicyFixture()
			if tc.edit != nil {
				tc.edit(&policy)
			}
			err := admitSelectedBootPolicy(policy)
			if tc.code == "" {
				if err != nil {
					t.Fatal(err)
				}
			} else {
				requireBootPolicyCode(t, err, tc.code)
			}
		})
	}
	policy := selectedBootPolicyFixture()
	var consumer *Consumer
	verified, err := consumer.Verify(t.Context(), "ghcr.io/example/release@sha256:"+strings.Repeat("a", 64), policy)
	requireBootPolicyCode(t, err, e.CodeEngineCapability)
	if verified != nil {
		t.Fatal("selected scope returned a full-publication capability")
	}
	selectedDigest, err := policy.Digest()
	if err != nil {
		t.Fatal(err)
	}
	policy.Scope = ScopeArtifactPublication
	fullDigest, err := policy.Digest()
	if err != nil || selectedDigest == fullDigest {
		t.Fatal("selected scope aliases whole-publication policy identity", err)
	}
}

func requireBootPolicyCode(t *testing.T, err error, code e.Code) {
	t.Helper()
	var coded *e.Error
	if !errors.As(err, &coded) || coded.Code != code {
		t.Fatalf("want %s, got %v", code, err)
	}
}

// The local publication profile's key policy is admitted for selected boot only
// in the local lane; Validate pins its identity and issuer.
func TestSelectedBootPolicyAdmitsOnlyTheLocalKeyLocally(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	local := VerificationPolicy{Lane: LaneLocalExecution, Scope: ScopeSelectedBootArtifacts,
		PublicKey: string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})), KeyIdentity: definition.LocalKeyIdentity,
		IdentityRegexp: "^" + regexp.QuoteMeta(definition.LocalKeyIdentity) + "$", Issuer: definition.LocalKeyIssuer,
		MinimumDiskEvidence: DiskEvidenceBuildProvenance}
	for _, tc := range []struct {
		name string
		edit func(*VerificationPolicy)
		code e.Code
	}{
		{name: "local key"},
		{name: "whole publication", edit: func(p *VerificationPolicy) { p.Scope = ScopeArtifactPublication }, code: e.CodeEngineCapability},
		{name: "pipeline lane", edit: func(p *VerificationPolicy) { p.Lane = LanePipeline }, code: e.CodeTrustPolicyMissing},
		// Validate admits another explicit key in the pipeline lane; selected boot does not.
		{name: "pipeline lane with another key", edit: func(p *VerificationPolicy) {
			p.Lane, p.KeyIdentity = LanePipeline, "https://example.test/signers/other"
			p.IdentityRegexp = "^" + regexp.QuoteMeta(p.KeyIdentity) + "$"
		}, code: e.CodeEngineCapability},
		{name: "local keyless", edit: func(p *VerificationPolicy) { p.PublicKey, p.KeyIdentity = "", "" }, code: e.CodeEngineCapability},
		{name: "another issuer", edit: func(p *VerificationPolicy) { p.Issuer = "https://token.actions.githubusercontent.com" }, code: e.CodeTrustPolicyMissing},
	} {
		t.Run(tc.name, func(t *testing.T) {
			policy := local
			if tc.edit != nil {
				tc.edit(&policy)
			}
			err := admitSelectedBootPolicy(policy)
			if tc.code == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			requireBootPolicyCode(t, err, tc.code)
		})
	}
}
