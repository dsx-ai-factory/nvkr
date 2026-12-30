// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/releaseview"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/sign"
)

type previewAuthenticityVerifier struct{ *authenticityVerifier }

func (*previewAuthenticityVerifier) AdmitBoundedVerification() error { return nil }

type previewPublicationVerifier struct{ *releaseVerifier }

func (*previewPublicationVerifier) AdmitBoundedVerification() error { return nil }

type rejectingPreviewVerifier struct {
	*authenticityVerifier
	calls int
	err   error
}

func (v *rejectingPreviewVerifier) AdmitBoundedVerification() error {
	v.calls++
	return v.err
}

func previewFixture(t *testing.T, name string) string {
	t.Helper()
	base := filepath.Join("..", "releaseexport", "testdata")
	spec, err := os.ReadFile(filepath.Join(base, "nvke-install.spec.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	schema, err := os.ReadFile(filepath.Join(base, "nvke-install.schema.json"))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	sum := sha256.Sum256(schema)
	spec = bytes.Replace(spec, []byte("{pin: nvke-install-schema}"), []byte(fmt.Sprintf("{file: nvke-install.schema.json, sha256: \"sha256:%x\"}", sum)), 1)
	spec = bytes.ReplaceAll(spec, []byte("nvke-seed-bundle"), []byte(name))
	if err := os.WriteFile(filepath.Join(dir, "spec.yaml"), spec, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "nvke-install.schema.json"), schema, 0600); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, "spec.yaml")
}

func TestPreviewReleaseExportOfflineGolden(t *testing.T) {
	spec := previewFixture(t, "nvke-seed-bundle")
	digest := "sha256:" + strings.Repeat("1", 64)
	description := releaseview.Description{SchemaVersion: releaseview.DescriptionSchemaVersion, Reference: "example", Outputs: []releaseview.Output{{Name: "nvke-seed-bundle", Digest: digest, Reference: "registry.example.com:5000/nvke/seed-bundle@" + digest}}}
	raw, _ := json.Marshal(description)
	path := filepath.Join(t.TempDir(), "description.json")
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile(filepath.Join("..", "releaseexport", "testdata", "nvke-install.golden.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, ref string
		code      e.Code
	}{{"no reference", "", ""}, {"matching", "example", ""}, {"mismatch", "other", e.CodeInvalidCatalog}} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := PreviewReleaseExportOffline(t.Context(), spec, path, tc.ref)
			if tc.code != "" {
				assertCode(t, err, tc.code)
				if got != nil {
					t.Fatal("failure returned output")
				}
				return
			}
			if err != nil || !bytes.Equal(got, want) {
				t.Fatalf("got %s, err %v", got, err)
			}
		})
	}
}

func TestPreviewReleaseExportOfflineDescriptionTooLarge(t *testing.T) {
	const limit = 16 << 20 // PreviewReleaseExportOffline's description read limit.
	spec := previewFixture(t, "nvke-seed-bundle")
	digest := "sha256:" + strings.Repeat("1", 64)
	description := releaseview.Description{SchemaVersion: releaseview.DescriptionSchemaVersion, Reference: "example", Outputs: []releaseview.Output{{Name: "nvke-seed-bundle", Digest: digest, Reference: "registry.example.com:5000/nvke/seed-bundle@" + digest}}}
	raw, err := json.Marshal(description)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) > limit {
		t.Fatal("description exceeds test limit")
	}
	raw = append(raw, bytes.Repeat([]byte(" "), limit-len(raw))...)
	path := filepath.Join(t.TempDir(), "description.json")
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile(filepath.Join("..", "releaseexport", "testdata", "nvke-install.golden.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := PreviewReleaseExportOffline(t.Context(), spec, path, "")
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("at limit: got %s, err %v", got, err)
	}
	if err := os.WriteFile(path, append(raw, ' '), 0600); err != nil {
		t.Fatal(err)
	}
	got, err = PreviewReleaseExportOffline(t.Context(), spec, path, "")
	assertCode(t, err, e.CodeInvalidCatalog)
	if got != nil {
		t.Fatal("failure returned output")
	}
}

func TestPreviewReleaseExportLiveMatchesOffline(t *testing.T) {
	layout, digest := testPublicationLayout(t)
	reference := "registry.example.test/product@" + digest
	metadata := filepath.Join(t.TempDir(), "metadata")
	if _, err := delivery.ExportMetadata(t.Context(), layout, metadata); err != nil {
		t.Fatal(err)
	}
	spec := previewFixture(t, "tools")
	for _, scope := range []string{ScopeAuthenticity, ScopeArtifactPublication} {
		t.Run(scope, func(t *testing.T) {
			policy := VerificationPolicy{Lane: LanePipeline, Scope: scope, IdentityRegexp: "^builder$", Issuer: "issuer"}
			consumer := &Consumer{inspection: InspectionOptions{LayoutPath: metadata}}
			var held *delivery.Publication
			materializeCalls := 0
			if scope == ScopeAuthenticity {
				consumer.verifier = &previewAuthenticityVerifier{&authenticityVerifier{}}
			} else {
				consumer.verifier = &previewPublicationVerifier{&releaseVerifier{record: sign.VerificationRecord{SchemaVersion: sign.VerificationRecordSchemaVersion, Ref: reference, Digest: digest, Identity: "^builder$", Issuer: "issuer", PredicateType: sign.ProvenancePredicateType, SignatureVerified: true, AttestationVerified: true, ObservedIdentity: "builder", ObservedIssuer: "issuer", Ran: [][]string{{"fixture", "verify"}}}}}
				consumer.materialize = func(ctx context.Context, _ string) (*delivery.Publication, error) {
					materializeCalls++
					var err error
					held, err = delivery.OpenPublication(ctx, layout, digest)
					return held, err
				}
			}
			got, err := previewReleaseExportWithConsumer(t.Context(), ExportPreviewOptions{SpecPath: spec, Reference: reference, Policy: policy}, func(ConsumerOptions) (*Consumer, error) { return consumer, nil })
			if err != nil {
				t.Fatal(err)
			}
			if scope == ScopeArtifactPublication {
				if materializeCalls != 1 {
					t.Fatalf("materialize calls = %d, want 1", materializeCalls)
				}
				if held == nil {
					t.Fatal("publication was not materialized")
				}
				_, err := held.Description(reference)
				assertCode(t, err, e.CodeGateUnmet)
			}
			publication, err := delivery.InspectMetadataDescription(t.Context(), metadata, reference)
			if err != nil {
				t.Fatal(err)
			}
			description, err := releaseview.Describe(publication, releaseview.Options{})
			if err != nil {
				t.Fatal(err)
			}
			raw, _ := json.Marshal(description)
			path := filepath.Join(t.TempDir(), "description.json")
			if err := os.WriteFile(path, raw, 0600); err != nil {
				t.Fatal(err)
			}
			want, err := PreviewReleaseExportOffline(t.Context(), spec, path, reference)
			if err != nil || !bytes.Equal(got, want) {
				t.Fatalf("live %s offline %s err %v", got, want, err)
			}
		})
	}
}

func TestPreviewReleaseExportLiveRejectsUntrustedSigner(t *testing.T) {
	layout, digest := testPublicationLayout(t)
	reference := "registry.example.test/product@" + digest
	metadata := filepath.Join(t.TempDir(), "metadata")
	if _, err := delivery.ExportMetadata(t.Context(), layout, metadata); err != nil {
		t.Fatal(err)
	}
	for _, scope := range []string{ScopeAuthenticity, ScopeArtifactPublication} {
		t.Run(scope, func(t *testing.T) {
			policy := VerificationPolicy{Lane: LanePipeline, Scope: scope, IdentityRegexp: "^builder$", Issuer: "issuer"}
			consumer := &Consumer{inspection: InspectionOptions{LayoutPath: metadata}}
			if scope == ScopeAuthenticity {
				consumer.verifier = &previewAuthenticityVerifier{&authenticityVerifier{mutate: func(_ int, record *sign.VerificationRecord) { record.ObservedIdentity = "attacker" }}}
			} else {
				consumer.verifier = &previewPublicationVerifier{&releaseVerifier{record: sign.VerificationRecord{SchemaVersion: sign.VerificationRecordSchemaVersion, Ref: reference, Digest: digest, Identity: "^builder$", Issuer: "issuer", PredicateType: sign.ProvenancePredicateType, SignatureVerified: true, AttestationVerified: true, ObservedIdentity: "attacker", ObservedIssuer: "issuer", Ran: [][]string{{"fixture", "verify"}}}}}
				consumer.materialize = func(ctx context.Context, _ string) (*delivery.Publication, error) {
					t.Fatal("untrusted release was materialized")
					return nil, nil
				}
			}
			got, err := previewReleaseExportWithConsumer(t.Context(), ExportPreviewOptions{SpecPath: previewFixture(t, "tools"), Reference: reference, Policy: policy}, func(ConsumerOptions) (*Consumer, error) { return consumer, nil })
			assertCode(t, err, e.CodeUntrustedSigner)
			if got != nil {
				t.Fatal("failure returned output")
			}
		})
	}
}

func TestPreviewReleaseExportLiveClosesPublicationOnFailure(t *testing.T) {
	layout, digest := testPublicationLayout(t)
	reference := "registry.example.test/product@" + digest
	policy := VerificationPolicy{Lane: LanePipeline, Scope: ScopeArtifactPublication, IdentityRegexp: "^builder$", Issuer: "issuer"}
	consumer := &Consumer{verifier: &previewPublicationVerifier{&releaseVerifier{record: sign.VerificationRecord{SchemaVersion: sign.VerificationRecordSchemaVersion, Ref: reference, Digest: digest, Identity: "^builder$", Issuer: "issuer", PredicateType: sign.ProvenancePredicateType, SignatureVerified: true, AttestationVerified: true, ObservedIdentity: "builder", ObservedIssuer: "issuer", Ran: [][]string{{"fixture", "verify"}}}}}}
	var held *delivery.Publication
	consumer.materialize = func(ctx context.Context, _ string) (*delivery.Publication, error) {
		var err error
		held, err = delivery.OpenPublication(ctx, layout, digest)
		return held, err
	}
	got, err := previewReleaseExportWithConsumer(t.Context(), ExportPreviewOptions{SpecPath: previewFixture(t, "missing-output"), Reference: reference, Policy: policy}, func(ConsumerOptions) (*Consumer, error) { return consumer, nil })
	assertCode(t, err, e.CodeReleaseIncomplete)
	if got != nil || held == nil {
		t.Fatalf("output=%q publication=%v", got, held)
	}
	_, err = held.Description(reference)
	assertCode(t, err, e.CodeGateUnmet)
}

func TestPreviewReleaseExportAdmission(t *testing.T) {
	for _, tc := range []struct {
		name   string
		policy VerificationPolicy
	}{
		{"qualified", VerificationPolicy{Lane: LaneQualified, Scope: ScopeRelease}},
		{"release", VerificationPolicy{Lane: LanePipeline, Scope: ScopeRelease, IdentityRegexp: "^builder$", Issuer: "issuer"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			got, err := previewReleaseExportWithConsumer(t.Context(), ExportPreviewOptions{SpecPath: "/must-not-open", Policy: tc.policy}, func(ConsumerOptions) (*Consumer, error) { calls++; return nil, nil })
			assertCode(t, err, e.CodeEngineCapability)
			if got != nil || calls != 0 {
				t.Fatal("admission returned output")
			}
		})
	}
	for _, scope := range []string{ScopeAuthenticity, ScopeArtifactPublication} {
		t.Run("verifier "+scope, func(t *testing.T) {
			sentinel := e.New(e.CodeTimeout, "admission sentinel")
			verifier := &rejectingPreviewVerifier{authenticityVerifier: &authenticityVerifier{}, err: sentinel}
			policy := VerificationPolicy{Lane: LanePipeline, Scope: scope, IdentityRegexp: "^builder$", Issuer: "issuer"}
			got, err := previewReleaseExportWithConsumer(t.Context(), ExportPreviewOptions{SpecPath: filepath.Join(t.TempDir(), "missing"), Policy: policy}, func(ConsumerOptions) (*Consumer, error) {
				return &Consumer{verifier: verifier}, nil
			})
			assertCode(t, err, e.CodeTimeout)
			if !errors.Is(err, sentinel) || verifier.calls != 1 || got != nil {
				t.Fatalf("err=%v admission calls=%d output=%q", err, verifier.calls, got)
			}
		})
	}
	_, err := PreviewReleaseExportOffline(t.Context(), filepath.Join("..", "releaseexport", "testdata", "nvke-install.spec.yaml"), "/must-not-open", "")
	assertCode(t, err, e.CodeEngineCapability)
}
