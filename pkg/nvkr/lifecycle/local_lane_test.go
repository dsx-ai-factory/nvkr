// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"regexp"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	nvkrerr "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/factory"
)

func TestLocalExecutionLaneIsNeverReleaseAndNotYetConsumable(t *testing.T) {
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
		{"artifact publication", keyed(ScopeArtifactPublication), nvkrerr.CodeEngineCapability},
		{"selected boot artifacts", keyed(ScopeSelectedBootArtifacts), nvkrerr.CodeEngineCapability},
		{"keyless artifact publication", VerificationPolicy{Lane: LaneLocalExecution, Scope: ScopeArtifactPublication,
			IdentityRegexp: "^" + regexp.QuoteMeta(definition.LocalSigstoreIdentity) + "$", Issuer: definition.LocalSigstoreIssuer}, nvkrerr.CodeEngineCapability},
		{"inexact key identity", func() VerificationPolicy {
			policy := keyed(ScopeArtifactPublication)
			policy.IdentityRegexp = ".*"
			return policy
		}(), nvkrerr.CodeTrustPolicyMissing},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assertCode(t, tc.policy.Validate(), tc.code)
			_, err := tc.policy.Digest()
			assertCode(t, err, tc.code)
		})
	}
}
