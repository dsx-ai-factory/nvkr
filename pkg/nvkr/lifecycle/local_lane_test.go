// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"regexp"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	nvkrerr "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/factory"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/sign"
)

func TestLocalExecutionLaneAdmitsOnlyTheLocalKey(t *testing.T) {
	if LaneLocalExecution != factory.TierLocalExecution.String() {
		t.Fatalf("local lane %q is not the local execution tier", LaneLocalExecution)
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	publicKey := string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
	keyed := func(scope string) VerificationPolicy {
		return VerificationPolicy{Lane: LaneLocalExecution, Scope: scope, PublicKey: publicKey, KeyIdentity: definition.LocalKeyIdentity,
			IdentityRegexp: "^" + regexp.QuoteMeta(definition.LocalKeyIdentity) + "$", Issuer: definition.LocalKeyIssuer}
	}
	for _, tc := range []struct {
		name   string
		policy VerificationPolicy
		code   nvkrerr.Code
	}{
		{"release", keyed(ScopeRelease), nvkrerr.CodeTrustPolicyMissing},
		{"authenticity", keyed(ScopeAuthenticity), nvkrerr.CodeTrustPolicyMissing},
		{"artifact publication", keyed(ScopeArtifactPublication), ""},
		{"selected boot artifacts", keyed(ScopeSelectedBootArtifacts), ""},
		{"keyless artifact publication", VerificationPolicy{Lane: LaneLocalExecution, Scope: ScopeArtifactPublication,
			IdentityRegexp: "^" + regexp.QuoteMeta(definition.LocalSigstoreIdentity) + "$", Issuer: definition.LocalSigstoreIssuer}, nvkrerr.CodeEngineCapability},
		{"inexact key identity", func() VerificationPolicy {
			policy := keyed(ScopeArtifactPublication)
			policy.IdentityRegexp = ".*"
			return policy
		}(), nvkrerr.CodeTrustPolicyMissing},
		{"another key identity", func() VerificationPolicy {
			policy := keyed(ScopeArtifactPublication)
			policy.KeyIdentity = "https://example.test/signers/other"
			policy.IdentityRegexp = "^" + regexp.QuoteMeta(policy.KeyIdentity) + "$"
			return policy
		}(), nvkrerr.CodeTrustPolicyMissing},
		{"another issuer", func() VerificationPolicy {
			policy := keyed(ScopeArtifactPublication)
			policy.Issuer = "https://token.actions.githubusercontent.com"
			return policy
		}(), nvkrerr.CodeTrustPolicyMissing},
		{"pipeline lane with the local key", func() VerificationPolicy {
			policy := keyed(ScopeArtifactPublication)
			policy.Lane = LanePipeline
			return policy
		}(), nvkrerr.CodeTrustPolicyMissing},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.code == "" {
				if err := tc.policy.Validate(); err != nil {
					t.Fatal(err)
				}
				if _, err := tc.policy.Digest(); err != nil {
					t.Fatal(err)
				}
				return
			}
			assertCode(t, tc.policy.Validate(), tc.code)
			_, err := tc.policy.Digest()
			assertCode(t, err, tc.code)
		})
	}
}

// A publication signed by the local profile's key verifies only under the local
// execution lane, and its verified view never names the pipeline lane.
func TestConsumerVerifiesLocalKeyPublicationInTheLocalLane(t *testing.T) {
	layout, digest := testPublicationLayout(t)
	reference := "127.0.0.1:5000/product@" + digest
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	identity := "^" + regexp.QuoteMeta(definition.LocalKeyIdentity) + "$"
	policy := VerificationPolicy{Lane: LaneLocalExecution, Scope: ScopeArtifactPublication, PublicKey: string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})),
		KeyIdentity: definition.LocalKeyIdentity, IdentityRegexp: identity, Issuer: definition.LocalKeyIssuer}
	normalized, err := sign.NormalizeLocalPublicKey([]byte(policy.PublicKey))
	if err != nil {
		t.Fatal(err)
	}
	fingerprint := sha256.Sum256(normalized)
	verifier := &releaseVerifier{record: sign.VerificationRecord{SchemaVersion: sign.VerificationRecordSchemaVersion,
		Ref: reference, Digest: digest, Identity: identity, Issuer: definition.LocalKeyIssuer, PredicateType: sign.ProvenancePredicateType,
		SignatureVerified: true, AttestationVerified: true, ObservedIdentity: definition.LocalKeyIdentity, ObservedIssuer: definition.LocalKeyIssuer,
		PublicKeySHA256: "sha256:" + hex.EncodeToString(fingerprint[:]), Ran: [][]string{{"cosign", "verify"}}}}
	consumer := &Consumer{verifier: verifier, materialize: func(ctx context.Context, _ string) (*delivery.Publication, error) {
		return delivery.OpenPublication(ctx, layout, digest)
	}}
	verified, err := consumer.Verify(t.Context(), reference, policy)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = verified.Close() }()
	description, err := verified.Description()
	if err != nil {
		t.Fatal(err)
	}
	if description.Lane != LaneLocalExecution || description.Scope != ScopeArtifactPublication || description.Subject != reference {
		t.Fatalf("local key publication verified as %+v", description)
	}
	// The same signer under the pipeline lane is refused before any adapter runs.
	policy.Lane = LanePipeline
	_, err = consumer.Verify(t.Context(), reference, policy)
	assertCode(t, err, nvkrerr.CodeTrustPolicyMissing)
	if verifier.calls != 1 {
		t.Fatalf("pipeline-lane policy reached the verifier: %d calls", verifier.calls)
	}
}
