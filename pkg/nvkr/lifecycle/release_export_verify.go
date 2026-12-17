// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/dsx-ai-factory/nvkr/internal/readbudget"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/exportprofile"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/heldfile"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/releaseexport"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/sbom"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/sign"
	protobundle "github.com/sigstore/protobuf-specs/gen/pb-go/bundle/v1"
	"google.golang.org/protobuf/encoding/protojson"
)

const (
	maxReleaseExportFileBytes   = 16 << 20
	maxReleaseExportBundleBytes = exportprofile.MaxBundleBytes
)

// ReleaseExportVerificationOptions configures local or OCI export verification. Local
// trust is optional; when selected, both the root path and its independent pin
// are mandatory. Without it cosign bootstraps public-good trust online.
type ReleaseExportVerificationOptions struct {
	ConsumerOptions
	Trust sign.ReleaseExportVerificationTrust
}

// ReleaseExportVerification contains the exact authenticated file and its export
// provenance. It grants no Release authority.
type ReleaseExportVerification struct {
	BundleReference string
	File            []byte
	Predicate       sign.ReleaseExportPredicate
}

// VerifyReleaseExport authenticates a local bundle for the exact file and Release
// under the caller's keyless signer policy, without registry discovery.
func VerifyReleaseExport(ctx context.Context, reference, identity, issuer string, file, bundle []byte, options ReleaseExportVerificationOptions) (sign.ReleaseExportPredicate, error) {
	return verifyReleaseExportWith(ctx, nil, reference, identity, issuer, file, bundle, options)
}

func verifyReleaseExportWith(ctx context.Context, runner sign.CommandRunner, reference, identity, issuer string, file, bundle []byte, options ReleaseExportVerificationOptions) (sign.ReleaseExportPredicate, error) {
	signer, ctx, cancel, err := admitReleaseExportVerification(ctx, runner, identity, issuer, options)
	if err != nil {
		return sign.ReleaseExportPredicate{}, err
	}
	defer cancel()
	statement, err := signer.VerifyReleaseExport(ctx, file, bundle, reference, options.Trust)
	if err != nil {
		return sign.ReleaseExportPredicate{}, err
	}
	return statement.Predicate, nil
}

// VerifyReleaseExportFiles admits verification before reading bounded regular
// files or digest-pinned OCI documents. Only an OCI file permits bundle discovery.
// A failure returns no file bytes or predicate.
func VerifyReleaseExportFiles(ctx context.Context, reference, identity, issuer, filePath, bundlePath string, options ReleaseExportVerificationOptions) (ReleaseExportVerification, error) {
	return verifyReleaseExportFilesWith(ctx, nil, reference, identity, issuer, filePath, bundlePath, options)
}

func verifyReleaseExportFilesWith(ctx context.Context, runner sign.CommandRunner, reference, identity, issuer, filePath, bundlePath string, options ReleaseExportVerificationOptions) (ReleaseExportVerification, error) {
	signer, ctx, cancel, err := admitReleaseExportVerification(ctx, runner, identity, issuer, options)
	if err != nil {
		return ReleaseExportVerification{}, err
	}
	defer cancel()
	if bundlePath == "" && !strings.HasPrefix(filePath, "oci://") {
		return ReleaseExportVerification{}, e.New(e.CodeUsage, "required flags missing: --bundle for a local export file")
	}
	// Meter all registry reads, including the export file. Keep this transport
	// allowance out of cosign's independently authenticated trust context.
	registryCtx := ctx
	var budget *readbudget.Budget
	if bundlePath == "" && !readbudget.Active(ctx) {
		registryCtx, budget, err = readbudget.WithLimit(ctx, 64<<20)
		if err != nil {
			return ReleaseExportVerification{}, err
		}
	}
	file, fileMediaType, err := readReleaseExportDocument(registryCtx, filePath, options.Registry)
	if err != nil {
		return ReleaseExportVerification{}, err
	}
	candidates := []delivery.DocumentReferrer{{Reference: bundlePath}}
	if bundlePath == "" {
		candidates, err = delivery.DocumentReferrers(registryCtx, strings.TrimPrefix(filePath, "oci://"), sbom.BundleMediaType, sign.ReleaseExportPredicateType, 32, options.Registry)
		if err != nil {
			return ReleaseExportVerification{}, err
		}
	}
	var last error = e.New(e.CodeVerifyFailed, "export file has no verifying bundle")
	var searched int
	for _, candidate := range candidates {
		input, bundle, selectedMediaType, err := readReleaseExportDocumentCandidate(ctx, registryCtx, candidate, bundlePath, file, fileMediaType, options.Registry)
		if ctxErr := releaseExportContextError(ctx); ctxErr != nil {
			return ReleaseExportVerification{}, ctxErr
		}
		if budget != nil && budget.Check() != nil {
			return ReleaseExportVerification{}, e.Wrap(e.CodeSignatureInvalid, budget.Check(), "export bundle discovery exceeds byte budget")
		}
		if err != nil {
			last = err
			continue
		}
		if bundlePath == "" {
			predicate := releaseExportCandidatePredicate(bundle)
			if predicate != "" && predicate != sign.ReleaseExportPredicateType {
				last = e.New(e.CodeVerifyFailed, "document candidate has a different predicate")
				continue
			}
			if predicate == sign.ReleaseExportPredicateType {
				searched += len(bundle)
				if searched > 8<<20 {
					return ReleaseExportVerification{}, e.New(e.CodeSignatureInvalid, "export bundle search exceeds predicate byte budget")
				}
			}
		}
		statement, err := signer.VerifyReleaseExport(ctx, file, bundle, reference, options.Trust)
		if err != nil {
			var coded *e.Error
			if errors.As(err, &coded) {
				switch coded.Code {
				case e.CodeUnpinnedInput, e.CodeEngineCapability, e.CodeTrustPolicyMissing, e.CodeTimeout, e.CodeInternal, e.CodeUsage:
					return ReleaseExportVerification{}, err
				}
			}
			last = err
			continue
		}
		if selectedMediaType != "" && releaseExportSubjectMediaType(statement.Subject[0].Name) != selectedMediaType {
			last = e.New(e.CodeVerifyFailed, "release export subject format differs from its OCI media type")
			continue
		}
		result := ReleaseExportVerification{File: file, Predicate: statement.Predicate}
		if strings.HasPrefix(input, "oci://") {
			result.BundleReference = input
		}
		return result, nil
	}
	return ReleaseExportVerification{}, last
}

// Registry files select their type only from the exact checked OCI wrapper.
// Local file names and contents do not select transport identity.
func readReleaseExportDocument(ctx context.Context, input string, registry delivery.RegistryOptions) ([]byte, string, error) {
	if reference, ok := strings.CutPrefix(input, "oci://"); ok {
		return delivery.PullDocumentArtifactMediaTypes(ctx, reference, []string{releaseexport.FileMediaType, releaseexport.JSONFileMediaType}, maxReleaseExportFileBytes, registry)
	}
	raw, err := readReleaseExportFile(ctx, input, maxReleaseExportFileBytes, e.CodeVerifyFailed)
	return raw, "", err
}

func releaseExportSubjectMediaType(name string) string {
	if strings.HasSuffix(name, ".json") {
		return releaseexport.JSONFileMediaType
	}
	return releaseexport.FileMediaType
}

// A local file has no OCI metadata. For an OCI bundle, admit only the two exact
// standard file descriptors, then bind the winning format to the authenticated
// statement. A mismatch never exposes bytes or provenance to the caller.
func readReleaseExportDocumentCandidate(ctx, registryCtx context.Context, candidate delivery.DocumentReferrer, bundlePath string, file []byte, mediaType string, registry delivery.RegistryOptions) (string, []byte, string, error) {
	if bundlePath != "" && !strings.HasPrefix(bundlePath, "oci://") {
		input, raw, err := readReleaseExportCandidate(ctx, registryCtx, candidate, bundlePath, nil, registry)
		return input, raw, mediaType, err
	}
	mediaTypes := []string{mediaType}
	if mediaType == "" {
		mediaTypes = []string{releaseexport.FileMediaType, releaseexport.JSONFileMediaType}
	}
	var last error
	for _, selected := range mediaTypes {
		subject, err := delivery.DescribeDocumentArtifact(file, selected)
		if err != nil {
			return "", nil, "", err
		}
		input, raw, err := readReleaseExportCandidate(ctx, registryCtx, candidate, bundlePath, &subject, registry)
		if err == nil {
			return input, raw, selected, nil
		}
		last = err
		var coded *e.Error
		if !errors.As(err, &coded) || coded.Code != e.CodeVerifyFailed {
			break
		}
	}
	return "", nil, "", last
}

// The operation context is checked before each candidate, independently of the
// registry's byte-budget context and before manifest or file admission.
func readReleaseExportCandidate(ctx, registryCtx context.Context, candidate delivery.DocumentReferrer, bundlePath string, subject *delivery.DocumentSubject, registry delivery.RegistryOptions) (string, []byte, error) {
	if err := releaseExportContextError(ctx); err != nil {
		return "", nil, err
	}
	input := candidate.Reference
	if bundlePath == "" {
		input = "oci://" + candidate.Reference
		raw, err := delivery.PullDocumentReferrer(registryCtx, candidate, sbom.BundleMediaType, maxReleaseExportBundleBytes, subject, registry)
		return input, raw, err
	}
	raw, err := readReleaseExportInput(registryCtx, input, sbom.BundleMediaType, maxReleaseExportBundleBytes, e.CodeSignatureInvalid, subject, registry)
	return input, raw, err
}

func newReleaseExportSigner(runner sign.CommandRunner, cosign, digest, identity, issuer string) (*sign.CosignOCISigner, error) {
	signer, err := sign.NewCosignOCISigner(sign.CosignOCIOptions{Binary: cosign, BinaryDigest: digest, Identity: identity, Issuer: issuer, Runner: runner})
	if err != nil {
		return nil, err
	}
	if _, err := regexp.Compile(identity); err != nil {
		return nil, e.Wrap(e.CodeTrustPolicyMissing, err, "invalid release export certificate identity policy")
	}
	if err := signer.AdmitBoundedVerification(); err != nil {
		return nil, err
	}
	return signer, nil
}

func admitReleaseExportVerification(ctx context.Context, runner sign.CommandRunner, identity, issuer string, options ReleaseExportVerificationOptions) (*sign.CosignOCISigner, context.Context, context.CancelFunc, error) {
	if err := releaseExportContextError(ctx); err != nil {
		return nil, nil, nil, err
	}
	if options.Timeout < 0 {
		return nil, nil, nil, e.New(e.CodeUsage, "release export verification timeout must be positive")
	}
	signer, err := newReleaseExportSigner(runner, options.CosignBinary, options.CosignDigest, identity, issuer)
	if err != nil {
		return nil, nil, nil, err
	}
	timeout := options.Timeout
	if timeout == 0 {
		timeout = time.Hour
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	return signer, ctx, cancel, nil
}

func releaseExportContextError(ctx context.Context) error {
	if ctx == nil {
		return e.New(e.CodeUsage, "release export requires a context")
	}
	if err := ctx.Err(); err != nil {
		return e.Wrap(e.CodeTimeout, err, "release export canceled")
	}
	return nil
}

func readReleaseExportFile(ctx context.Context, path string, limit int64, boundCode e.Code) ([]byte, error) {
	held, err := heldfile.OpenContext(ctx, path, heldfile.Options{Label: "release-export", MaxBytes: limit})
	if err != nil {
		if ctxErr := releaseExportContextError(ctx); ctxErr != nil {
			return nil, ctxErr
		}
		code := e.CodeUsage
		if errors.Is(err, heldfile.ErrTooLarge) {
			code = boundCode
		}
		return nil, e.Wrap(code, err, "reading release export input %q", path)
	}
	defer func() { _ = held.Close() }()
	raw, err := held.ReadAllContext(ctx, limit)
	if err != nil {
		if ctxErr := releaseExportContextError(ctx); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, e.Wrap(e.CodeUsage, err, "reading release export input %q", path)
	}
	return raw, nil
}

func readReleaseExportInput(ctx context.Context, input, mediaType string, limit int64, boundCode e.Code, subject *delivery.DocumentSubject, registry delivery.RegistryOptions) ([]byte, error) {
	if reference, ok := strings.CutPrefix(input, "oci://"); ok {
		return delivery.PullDocumentArtifactWithSubject(ctx, reference, mediaType, limit, subject, registry)
	}
	return readReleaseExportFile(ctx, input, limit, boundCode)
}

// releaseExportCandidatePredicate selects search accounting and skips unrelated
// predicates, never authority. Matching and malformed candidates still require
// cryptographic verification before any file or provenance can be accepted.
func releaseExportCandidatePredicate(raw []byte) string {
	if canonical.ValidateJSONDocument(raw) != nil {
		return ""
	}
	var bundle protobundle.Bundle
	if protojson.Unmarshal(raw, &bundle) != nil {
		return ""
	}
	payload := bundle.GetDsseEnvelope().GetPayload()
	if canonical.ValidateJSONDocument(payload) != nil {
		return ""
	}
	var statement struct {
		PredicateType string `json:"predicateType"`
	}
	if json.Unmarshal(payload, &statement) != nil {
		return ""
	}
	return statement.PredicateType
}
