// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sign

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/cosignrun"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/heldfile"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/sbom"
)

// SBOMAttester creates and authenticates standard CycloneDX attestation bundles.
// The caller binds the digest and exact document to its admitted preparation.
// Per-output GitHub attestation checks exported controls; preparation and
// publication own complete payload inspection. This interface issues no payload
// verification capability.
type SBOMAttester interface {
	AttestSBOM(context.Context, string, []byte) ([]byte, error)
	VerifySBOM(context.Context, string, []byte) error
}

func (s *CosignOCISigner) AttestSBOM(ctx context.Context, digest string, predicate []byte) ([]byte, error) {
	if err := s.admitSBOM(ctx, digest); err != nil {
		return nil, err
	}
	// This inventory policy applies to every SBOM subject, not only disks.
	// Provenance retains its separate 4 MiB / CodeProvenanceMissing admission.
	if err := requireOCIPredicateWithLimit(predicate, sbom.MaxDocumentBytes, e.CodeVerifyFailed, "SBOM inventory"); err != nil {
		return nil, err
	}
	exactPredicate := append([]byte(nil), predicate...)
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	workspace, cleanup, err := newPrivateWorkspace("nvkr-sbom-attest-*")
	if err != nil {
		return nil, err
	}
	defer cleanup()
	input := filepath.Join(workspace, "sbom.json")
	if err := writePrivateFile(ctx, input, exactPredicate); err != nil {
		return nil, err
	}
	output, err := s.createSBOMBundle(ctx, digest, exactPredicate, input, workspace)
	if err != nil {
		return nil, err
	}
	held, err := heldfile.OpenContext(ctx, output, heldfile.Options{Label: "SBOM attestation", MaxBytes: sbom.MaxBundleBytes})
	if err != nil {
		return nil, e.Wrap(e.CodeSignatureInvalid, err, "reading SBOM attestation")
	}
	defer func() { _ = held.Close() }()
	raw, err := held.ReadAllContext(ctx, sbom.MaxBundleBytes)
	if err != nil {
		return nil, e.Wrap(e.CodeSignatureInvalid, err, "reading SBOM attestation")
	}
	document, err := sbom.AttestedDocument(raw, digest)
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(document, exactPredicate) {
		return nil, e.New(e.CodeVerifyFailed, "attestation substituted SBOM predicate")
	}
	if err := s.VerifySBOM(ctx, digest, raw); err != nil {
		return nil, err
	}
	if err := contextError(ctx); err != nil {
		return nil, err
	}
	return raw, nil
}

// cosign 3.1.3 cannot recover an accepted Rekor v1 entry after a conflicting
// response (sigstore-go#647). Retry only that creation failure with a fresh
// keyless invocation. A conflict never authenticates a bundle; the caller still
// verifies the successful attempt's exact subject, predicate and trust policy.
func (s *CosignOCISigner) createSBOMBundle(ctx context.Context, digest string, predicate []byte, input, workspace string) (string, error) {
	environment := ociCosignEnvironment(os.Environ(), "")
	if s.keyTrust != nil {
		environment = keyCosignEnvironment(environment)
	}
	return cosignrun.CreateBundle(ctx, cosignrun.BundleOptions{
		Run:         s.run,
		Environment: environment,
		Arguments: func(attempt int) ([]string, string, error) {
			output := filepath.Join(workspace, fmt.Sprintf("bundle-%d.json", attempt))
			args := []string{"attest-blob", "--yes", "--new-bundle-format", "--bundle", output, "--type", "cyclonedx", "--predicate", input, "--hash", strings.TrimPrefix(digest, "sha256:"), "artifact"}
			args, err := s.keySigningArguments(ctx, args, workspace)
			return args, output, err
		},
		Unchanged:    func(ctx context.Context) error { return recheckSBOMPredicate(ctx, input, predicate) },
		Keyed:        s.keyTrust != nil,
		KeyedFailure: "explicit-key SBOM signing failed",
	})
}

func (s *CosignOCISigner) VerifySBOM(ctx context.Context, digest string, bundle []byte) error {
	// Refuse a nil context with its coded error before deriving the keyed marker.
	if err := contextError(ctx); err != nil {
		return err
	}
	if s != nil && s.keyTrust != nil {
		ctx = withKeyedVerification(ctx)
	}
	finish, err := beginBoundedVerification(ctx)
	if err != nil {
		return err
	}
	defer finish()
	if err := s.admitSBOM(ctx, digest); err != nil {
		return err
	}
	if _, err := sbom.AttestedDocument(bundle, digest); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	workspace, cleanup, err := newPrivateWorkspace("nvkr-sbom-verify-*")
	if err != nil {
		return err
	}
	defer cleanup()
	path := filepath.Join(workspace, "bundle.json")
	if err := writePrivateFile(ctx, path, bundle); err != nil {
		return err
	}
	policy := VerifyPolicy{IdentityRegexp: s.identity, Issuer: s.issuer, keyTrust: s.keyTrust}
	if s.keyTrust != nil {
		if _, _, err := ociBundleClaims(bundle, digest, sbom.CycloneDXPredicateType, policy); err != nil {
			return err
		}
	}
	args := ociVerifyBundleArgs(path, digest, sbom.CycloneDXPredicateType, policy)
	args, err = keyedBundleArguments(ctx, args, workspace, s.keyTrust)
	if err != nil {
		return err
	}
	environment := ociCosignEnvironment(os.Environ(), "")
	if s.keyTrust != nil {
		environment = keyCosignEnvironment(environment)
	}
	if _, err := s.capture(ctx, args, environment); err != nil {
		return err
	}
	if err := contextError(ctx); err != nil {
		return err
	}
	if err := assertPrivateFileUnchanged(path, bundle); err != nil {
		return err
	}
	return contextError(ctx)
}

func (s *CosignOCISigner) admitSBOM(ctx context.Context, digest string) error {
	if s == nil || s.runner == nil {
		return e.New(e.CodeInternal, "SBOM signer is not initialized")
	}
	if err := contextError(ctx); err != nil {
		return err
	}
	if err := s.admit(); err != nil {
		return err
	}
	if !canonical.IsDigest(digest) {
		return e.New(e.CodeUnpinnedSource, "SBOM attestation requires an exact subject digest")
	}
	return nil
}

func recheckSBOMPredicate(ctx context.Context, input string, predicate []byte) error {
	held, err := heldfile.OpenContext(ctx, input, heldfile.Options{Label: "SBOM predicate recheck", MaxBytes: int64(len(predicate))})
	if err != nil {
		return e.Wrap(e.CodeSignatureInvalid, err, "opening private SBOM predicate recheck")
	}
	defer func() { _ = held.Close() }()
	got, err := held.ReadAllContext(ctx, int64(len(predicate)))
	if err != nil {
		return e.Wrap(e.CodeSignatureInvalid, err, "rechecking private SBOM predicate")
	}
	if !bytes.Equal(got, predicate) {
		return e.New(e.CodeSignatureInvalid, "private SBOM predicate changed while cosign was running")
	}
	return nil
}
