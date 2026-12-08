// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sign

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/sbom"
	"github.com/google/go-containerregistry/pkg/name"
)

const maxReleaseExportFileBytes = 16 << 20

// VerifyReleaseExport authenticates a local keyless bundle before checking its
// canonical statement against the exact file and Release. It grants no Release
// authority and performs no registry discovery.
func (s *CosignOCISigner) VerifyReleaseExport(ctx context.Context, file, bundle []byte, reference string) (ReleaseExportStatement, error) {
	if err := contextError(ctx); err != nil {
		return ReleaseExportStatement{}, err
	}
	if s == nil || s.runner == nil {
		return ReleaseExportStatement{}, e.New(e.CodeInternal, "release export verifier is not initialized")
	}
	if err := s.admit(); err != nil {
		return ReleaseExportStatement{}, err
	}
	if s.keyTrust != nil {
		return ReleaseExportStatement{}, e.New(e.CodeEngineCapability, "release export verification requires a keyless signer")
	}
	// delivery imports sign; mirror ValidatePublicationReference's strict
	// go-containerregistry admission and code without creating an import cycle.
	ref, err := name.NewDigest(reference, name.StrictValidation)
	if err != nil || strings.Count(reference, "@") != 1 || ref.Name() != reference || !canonical.IsDigest(ref.DigestStr()) {
		return ReleaseExportStatement{}, e.New(e.CodeUnverifiedRef, "release access requires a canonical repository@sha256:digest reference")
	}
	if len(file) > maxReleaseExportFileBytes {
		return ReleaseExportStatement{}, e.New(e.CodeVerifyFailed, "release export file exceeds its byte limit")
	}
	if len(bundle) == 0 || int64(len(bundle)) > maxCosignOutputBytes {
		return ReleaseExportStatement{}, e.New(e.CodeSignatureInvalid, "release export bundle is empty or exceeds its byte limit")
	}
	finish, err := beginBoundedVerification(ctx)
	if err != nil {
		return ReleaseExportStatement{}, err
	}
	defer finish()

	selection, err := selectReleaseExportVerification(bundle)
	if err != nil {
		return ReleaseExportStatement{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	workspace, cleanup, err := newPrivateWorkspace("nvkr-release-export-verify-*")
	if err != nil {
		return ReleaseExportStatement{}, err
	}
	defer cleanup()
	path := filepath.Join(workspace, "bundle.json")
	if err := writePrivateFile(ctx, path, bundle); err != nil {
		return ReleaseExportStatement{}, err
	}
	args := releaseExportVerifyArgs(path, selection.digestHex, selection.predicateType)
	if _, err := s.capture(ctx, args, ociCosignEnvironment(os.Environ(), "")); err != nil {
		// capture wraps subprocess failures as signature rejections. Recover
		// tool/trust/budget failures and runner cancellation without changing
		// the shared SBOM adapter's classification.
		if failure := boundedCandidateFatalCode(err); failure != nil {
			return ReleaseExportStatement{}, e.Wrap(failure.Code, err, "release export verification failed")
		}
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			return ReleaseExportStatement{}, e.Wrap(e.CodeTimeout, err, "release export verification canceled")
		}
		return ReleaseExportStatement{}, err
	}
	if err := contextError(ctx); err != nil {
		return ReleaseExportStatement{}, err
	}
	if err := assertPrivateFileUnchanged(path, bundle); err != nil {
		return ReleaseExportStatement{}, err
	}
	if err := contextError(ctx); err != nil {
		return ReleaseExportStatement{}, err
	}
	if err := s.checkReleaseExportSigner(selection.certificate); err != nil {
		return ReleaseExportStatement{}, err
	}
	payload, err := base64.StdEncoding.DecodeString(selection.payload)
	if err != nil {
		return ReleaseExportStatement{}, e.Wrap(e.CodeVerifyFailed, err, "decoding authenticated release export payload")
	}
	statement, err := DecodeReleaseExportPayload(payload)
	if err != nil {
		return ReleaseExportStatement{}, err
	}
	if ReleaseExportSubjectSHA256(file) != statement.Subject[0].Digest.SHA256 || statement.Predicate.Release != reference {
		return ReleaseExportStatement{}, e.New(e.CodeVerifyFailed, "release export does not bind the exact file and Release")
	}
	if err := contextError(ctx); err != nil {
		return ReleaseExportStatement{}, err
	}
	return statement, nil
}

func releaseExportVerifyArgs(path, digestHex, predicateType string) []string {
	return []string{"verify-blob-attestation", "--bundle", path, "--type", predicateType,
		"--digest", digestHex, "--digestAlg", "sha256",
		"--certificate-identity-regexp", ".+", "--certificate-oidc-issuer-regexp", ".+"}
}

// These untrusted fields select cosign's checks only. Neither the signer nor
// the release-export payload is accepted until the exact bundle passes cosign.
type releaseExportVerificationSelection struct {
	digestHex, predicateType, certificate, payload string
}

func selectReleaseExportVerification(raw []byte) (releaseExportVerificationSelection, error) {
	var selection releaseExportVerificationSelection
	if err := canonical.ValidateJSONDocument(raw); err != nil {
		return selection, e.Wrap(e.CodeSignatureInvalid, err, "invalid release export bundle")
	}
	var bundle struct {
		MediaType string `json:"mediaType"`
		DSSE      struct {
			PayloadType string `json:"payloadType"`
			Payload     string `json:"payload"`
		} `json:"dsseEnvelope"`
		VerificationMaterial struct {
			Certificate struct {
				RawBytes string `json:"rawBytes"`
			} `json:"certificate"`
			PublicKey json.RawMessage `json:"publicKey"`
		} `json:"verificationMaterial"`
	}
	if err := json.Unmarshal(raw, &bundle); err != nil {
		return selection, e.Wrap(e.CodeSignatureInvalid, err, "decoding release export bundle")
	}
	if bundle.MediaType != sbom.BundleMediaType || bundle.DSSE.PayloadType != "application/vnd.in-toto+json" ||
		bundle.VerificationMaterial.Certificate.RawBytes == "" || len(bundle.VerificationMaterial.PublicKey) != 0 {
		return selection, e.New(e.CodeSignatureInvalid, "release export verification requires a keyless Sigstore v0.3 DSSE bundle")
	}
	payload, err := base64.StdEncoding.DecodeString(bundle.DSSE.Payload)
	if err != nil {
		return selection, e.Wrap(e.CodeSignatureInvalid, err, "decoding release export bundle payload")
	}
	if err := canonical.ValidateJSONDocument(payload); err != nil {
		return selection, e.Wrap(e.CodeSignatureInvalid, err, "invalid release export bundle payload")
	}
	var statement struct {
		Subject []struct {
			Digest map[string]string `json:"digest"`
		} `json:"subject"`
		PredicateType string `json:"predicateType"`
	}
	if err := json.Unmarshal(payload, &statement); err != nil {
		return selection, e.Wrap(e.CodeSignatureInvalid, err, "decoding release export verification selection")
	}
	// Only select what cosign checks; shape (one subject, one algorithm) is judged
	// by Validate after the signer is authenticated.
	if len(statement.Subject) == 0 ||
		!canonical.IsDigest("sha256:"+statement.Subject[0].Digest["sha256"]) ||
		statement.PredicateType == "" || len(statement.PredicateType) > 256 || strings.ContainsFunc(statement.PredicateType, unicode.IsControl) {
		return selection, e.New(e.CodeSignatureInvalid, "release export bundle requires one SHA-256 subject and a bounded predicate type")
	}
	return releaseExportVerificationSelection{
		digestHex: statement.Subject[0].Digest["sha256"], predicateType: statement.PredicateType,
		certificate: bundle.VerificationMaterial.Certificate.RawBytes, payload: bundle.DSSE.Payload,
	}, nil
}

func (s *CosignOCISigner) checkReleaseExportSigner(encoded string) error {
	der, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return e.Wrap(e.CodeSignatureInvalid, err, "decoding release export signing certificate")
	}
	certificate, err := parseCertificate(der)
	if err != nil {
		return err
	}
	issuer, err := certificateOIDCIssuer(certificate)
	if err != nil {
		return err
	}
	if issuer != s.issuer {
		return e.New(e.CodeUntrustedSigner, "release export signing certificate has an untrusted issuer")
	}
	pattern, err := regexp.Compile(s.identity)
	if err != nil {
		return e.Wrap(e.CodeTrustPolicyMissing, err, "invalid release export certificate identity policy")
	}
	matches := 0
	for _, identity := range certificateIdentities(certificate) {
		if pattern.MatchString(identity) {
			matches++
		}
	}
	if matches != 1 {
		return e.New(e.CodeUntrustedSigner, "release export signing certificate requires exactly one trusted identity, found %d", matches)
	}
	return nil
}
