// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	authored "github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

// evidenceTierDefinition is the ONE file allowed to spell the tier tokens. Every
// other site must go through the typed constants.
const evidenceTierDefinition = "evidence.go"

// TestEvidenceTierTokensAppearOnlyInTheEnumDefinition is the guard that keeps the
// tier from silently re-fragmenting into copies of a string. A qualification claim
// that is retyped at each site is one typo away from a document no gate matches,
// and the typo is invisible in review because both spellings "look right".
func TestEvidenceTierTokensAppearOnlyInTheEnumDefinition(t *testing.T) {
	tokens := []string{
		string(TierStaticUnqualified),
		string(TierPipelineAttested),
		string(TierTerminalObservation),
		string(TierLocalExecution),
	}
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	scanned := 0
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") ||
			name == evidenceTierDefinition || name == "evidence_test.go" {
			continue
		}
		raw, err := os.ReadFile(filepath.Clean(name))
		if err != nil {
			t.Fatal(err)
		}
		scanned++
		for _, token := range tokens {
			if strings.Contains(string(raw), `"`+token+`"`) {
				t.Errorf("%s spells the evidence tier %q as a literal; use the EvidenceTier constant from %s",
					name, token, evidenceTierDefinition)
			}
		}
	}
	if scanned < 5 {
		t.Fatalf("scanned only %d package sources; the guard is not actually looking at the package", scanned)
	}
}

func TestEvidenceTierZeroValueIsTheLegacyTier(t *testing.T) {
	var unset EvidenceTier
	if unset.Normalize() != TierStaticUnqualified || unset.String() != string(TierStaticUnqualified) {
		t.Fatalf("zero-value tier normalized to %q, want %q", unset.Normalize(), TierStaticUnqualified)
	}
	if TierPipelineAttested.Normalize() != TierPipelineAttested {
		t.Fatal("a set tier must not be rewritten by normalization")
	}
}

func TestPlanTierIsAttestedOnlyForHostedCosignSigning(t *testing.T) {
	dryRun := &authored.Signing{Mode: SigningModeDryRun, Identity: "^local$", Issuer: "https://nvkr.dev/local"}
	cosign := &authored.Signing{Mode: SigningModeCosign, Identity: "^local$", Issuer: "https://nvkr.dev/local"}
	local := &authored.LocalPublication{Signer: authored.LocalSignerEphemeralKey}
	for _, tc := range []struct {
		name        string
		environment authored.Environment
		want        EvidenceTier
	}{
		{"unsigned", authored.Environment{}, TierStaticUnqualified},
		{"dry run signs nothing", authored.Environment{Signing: dryRun}, TierStaticUnqualified},
		{"hosted cosign", authored.Environment{Signing: cosign}, TierPipelineAttested},
		{"local publication profile", authored.Environment{Signing: cosign, LocalPublication: local}, TierLocalExecution},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := planTier(tc.environment); got != tc.want {
				t.Fatalf("planTier = %q, want %q", got, tc.want)
			}
			if err := tc.want.ValidatePlanTier(tc.environment); err != nil {
				t.Fatalf("compiled tier was not admitted: %v", err)
			}
		})
	}
	for _, tc := range []struct {
		name        string
		tier        EvidenceTier
		environment authored.Environment
	}{
		{"dry run claims attestation", TierPipelineAttested, authored.Environment{Signing: dryRun}},
		{"unsigned claims attestation", TierPipelineAttested, authored.Environment{}},
		{"local profile claims attestation", TierPipelineAttested, authored.Environment{Signing: cosign, LocalPublication: local}},
		{"local profile claims static", TierStaticUnqualified, authored.Environment{Signing: cosign, LocalPublication: local}},
		{"hosted claims local execution", TierLocalExecution, authored.Environment{Signing: cosign}},
		{"reserved qualified tier", TierQualified, authored.Environment{Signing: cosign}},
		{"unknown tier", EvidenceTier("qualified-release"), authored.Environment{Signing: cosign}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assertFactoryErrorCode(t, tc.tier.ValidatePlanTier(tc.environment), e.CodeInvalidCatalog)
		})
	}
}
