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
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/exportprofile"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/heldfile"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/sbom"
	"github.com/google/go-containerregistry/pkg/name"
	protobundle "github.com/sigstore/protobuf-specs/gen/pb-go/bundle/v1"
	"google.golang.org/protobuf/encoding/protojson"
)

const maxReleaseExportFileBytes = 16 << 20

// ReleaseExportVerificationTrust selects an independently trusted local Sigstore
// root by exact bytes. Both fields are required when offline trust is supplied.
// The root must never be selected from the bundle being authenticated.
type ReleaseExportVerificationTrust struct {
	TrustedRootPath   string
	TrustedRootDigest string
}

// VerifyReleaseExport authenticates a local keyless bundle before checking its
// canonical statement against the exact file and Release. It grants no Release
// authority and performs no registry discovery.
func (s *CosignOCISigner) VerifyReleaseExport(ctx context.Context, file, bundle []byte, reference string, trust ...ReleaseExportVerificationTrust) (ReleaseExportStatement, error) {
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
	policy, err := resolvePolicy(VerifyPolicy{}, s.identity, s.issuer)
	if err != nil {
		return ReleaseExportStatement{}, err
	}
	if len(trust) > 1 {
		return ReleaseExportStatement{}, e.New(e.CodeUsage, "release export verification accepts one trusted-root policy")
	}
	var rootPolicy ReleaseExportVerificationTrust
	if len(trust) == 1 {
		rootPolicy = trust[0]
	}
	if rootPolicy.TrustedRootPath != "" || rootPolicy.TrustedRootDigest != "" {
		if strings.TrimSpace(rootPolicy.TrustedRootPath) == "" || !canonical.IsDigest(rootPolicy.TrustedRootDigest) {
			return ReleaseExportStatement{}, e.New(e.CodeUnpinnedInput, "release export verification requires both a local trusted-root path and exact SHA-256 pin")
		}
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
	if len(bundle) == 0 || len(bundle) > exportprofile.MaxBundleBytes {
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
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 3*time.Minute)
		defer cancel()
	}
	workspace, cleanup, err := newPrivateWorkspace("nvkr-release-export-verify-*")
	if err != nil {
		return ReleaseExportStatement{}, err
	}
	defer cleanup()
	path := filepath.Join(workspace, "bundle.json")
	if err := writePrivateFile(ctx, path, bundle); err != nil {
		return ReleaseExportStatement{}, err
	}
	args := ociVerifyBundleArgs(path, "sha256:"+selection.digestHex, selection.predicateType, policy)
	var root []byte
	rootPath := filepath.Join(workspace, "trusted-root.json")
	if rootPolicy.TrustedRootPath != "" {
		held, err := heldfile.OpenContext(ctx, rootPolicy.TrustedRootPath, heldfile.Options{
			Label: "release export trusted root", MaxBytes: maxTrustDocumentBytes, ExpectedDigest: rootPolicy.TrustedRootDigest,
		})
		if err != nil {
			if ctxErr := contextError(ctx); ctxErr != nil {
				return ReleaseExportStatement{}, ctxErr
			}
			return ReleaseExportStatement{}, e.Wrap(e.CodeUnpinnedInput, err, "holding pinned release export trusted root")
		}
		defer func() { _ = held.Close() }()
		root, err = held.ReadAllContext(ctx, maxTrustDocumentBytes)
		if err != nil {
			if ctxErr := contextError(ctx); ctxErr != nil {
				return ReleaseExportStatement{}, ctxErr
			}
			return ReleaseExportStatement{}, e.Wrap(e.CodeUnpinnedInput, err, "reading pinned release export trusted root")
		}
		if len(root) == 0 {
			return ReleaseExportStatement{}, e.New(e.CodeUnpinnedInput, "release export trusted root is empty")
		}
		if err := writePrivateFile(ctx, rootPath, root); err != nil {
			return ReleaseExportStatement{}, err
		}
		args = append(args, "--new-bundle-format=true", "--trusted-root", rootPath, "--offline")
	}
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
	if root != nil {
		if err := assertPrivateFileUnchanged(rootPath, root); err != nil {
			return ReleaseExportStatement{}, err
		}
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
	// Use the same strict protobuf schema as cosign's new-bundle dispatch. In particular,
	// legacy members must not make cosign authenticate a different envelope from
	// the one whose certificate and payload we inspect after verification.
	var parsed protobundle.Bundle
	if err := protojson.Unmarshal(raw, &parsed); err != nil {
		return selection, e.Wrap(e.CodeSignatureInvalid, err, "decoding strict release export bundle")
	}
	// Protobuf treats null oneof alternatives as absent. Keep the keyless-only
	// wire contract strict even for an explicitly null public-key alternative.
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil {
		return selection, e.Wrap(e.CodeSignatureInvalid, err, "reading bundle field presence")
	}
	for _, name := range []string{"verificationMaterial", "verification_material"} {
		if material, ok := top[name]; ok {
			var members map[string]json.RawMessage
			if err := json.Unmarshal(material, &members); err != nil {
				return selection, e.Wrap(e.CodeSignatureInvalid, err, "reading verification-material fields")
			}
			for _, key := range []string{"publicKey", "public_key"} {
				if _, ok := members[key]; ok {
					return selection, e.New(e.CodeSignatureInvalid, "release export verification requires keyless certificate material")
				}
			}
		}
	}
	envelope := parsed.GetDsseEnvelope()
	certificate := parsed.GetVerificationMaterial().GetCertificate()
	if parsed.GetMediaType() != sbom.BundleMediaType || envelope.GetPayloadType() != "application/vnd.in-toto+json" ||
		len(certificate.GetRawBytes()) == 0 {
		return selection, e.New(e.CodeSignatureInvalid, "release export verification requires a keyless Sigstore v0.3 DSSE bundle")
	}
	payload := envelope.GetPayload()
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
		certificate: base64.StdEncoding.EncodeToString(parsed.GetVerificationMaterial().GetCertificate().GetRawBytes()),
		payload:     base64.StdEncoding.EncodeToString(parsed.GetDsseEnvelope().GetPayload()),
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
