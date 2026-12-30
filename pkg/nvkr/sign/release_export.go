// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sign

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/cosignrun"
	"github.com/google/go-containerregistry/pkg/name"
)

// ReleaseExportPredicateType identifies an ADR-33 release export statement.
const ReleaseExportPredicateType = "https://nvkr.dev/release-export/v1"

const releaseExportStatementType = "https://in-toto.io/Statement/v1"

var (
	// The stem follows delivery.outputNamePattern and releaseexport's 128-byte bound.
	releaseExportNamePattern    = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9._-]*[a-z0-9])?\.(?:yaml|json)$`)
	releaseExportAttemptPattern = regexp.MustCompile(`^[1-9][0-9]{0,9}$`)
)

// ReleaseExportStatement binds an exported file to its Release and export inputs.
// Validation establishes structure only, without authenticating a signer.
type ReleaseExportStatement struct {
	Type          string                 `json:"_type"`
	Subject       []ReleaseExportSubject `json:"subject"`
	PredicateType string                 `json:"predicateType"`
	Predicate     ReleaseExportPredicate `json:"predicate"`
}

// ReleaseExportSubject names the exact exported YAML or JSON file bytes.
type ReleaseExportSubject struct {
	Name   string              `json:"name"`
	Digest ReleaseExportSHA256 `json:"digest"`
}

// ReleaseExportSHA256 carries the in-toto subject's lowercase hexadecimal hash.
type ReleaseExportSHA256 struct {
	SHA256 string `json:"sha256"`
}

// ReleaseExportPredicate describes the Release, export attempt and pinned inputs.
type ReleaseExportPredicate struct {
	Release string `json:"release"`
	Run     string `json:"run"`
	Attempt string `json:"attempt"`
	Spec    string `json:"spec"`
	Schema  string `json:"schema"`
}

// Validate admits only the ADR-33 v1 statement and exact subject bindings.
func (s ReleaseExportStatement) Validate() error {
	if s.Type != releaseExportStatementType {
		return e.New(e.CodeVerifyFailed, "release export requires an in-toto Statement/v1")
	}
	if s.PredicateType != ReleaseExportPredicateType {
		return e.New(e.CodeVerifyFailed, "release export predicate type is invalid")
	}
	if len(s.Subject) != 1 {
		return e.New(e.CodeVerifyFailed, "release export requires exactly one subject")
	}
	subject := s.Subject[0]
	if len(strings.TrimSuffix(subject.Name, filepath.Ext(subject.Name))) > 128 || !releaseExportNamePattern.MatchString(subject.Name) {
		return e.New(e.CodeVerifyFailed, "release export subject requires a canonical YAML or JSON file name with a stem of at most 128 bytes")
	}
	if !canonical.IsDigest("sha256:" + subject.Digest.SHA256) {
		return e.New(e.CodeVerifyFailed, "release export subject requires a lowercase SHA-256 hash")
	}
	// delivery imports sign, so mirror delivery.ValidatePublicationReference's
	// strict go-containerregistry admission here to avoid an import cycle.
	ref, err := name.NewDigest(s.Predicate.Release, name.StrictValidation)
	if err != nil || strings.Count(s.Predicate.Release, "@") != 1 || ref.Name() != s.Predicate.Release || !canonical.IsDigest(ref.DigestStr()) {
		return e.New(e.CodeVerifyFailed, "release export requires a canonical repository@sha256:digest Release reference")
	}
	run, err := url.Parse(s.Predicate.Run)
	if err != nil || !run.IsAbs() || run.Scheme != "https" || run.Hostname() == "" ||
		strings.ContainsFunc(s.Predicate.Run, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
		return e.New(e.CodeVerifyFailed, "release export Run requires an absolute HTTPS URL without whitespace or control characters")
	}
	if !releaseExportAttemptPattern.MatchString(s.Predicate.Attempt) {
		return e.New(e.CodeVerifyFailed, "release export attempt requires 1 to 10 decimal digits without a leading zero")
	}
	if !canonical.IsDigest(s.Predicate.Spec) || !canonical.IsDigest(s.Predicate.Schema) {
		return e.New(e.CodeVerifyFailed, "release export requires canonical spec and schema digests")
	}
	return nil
}

// Canonical returns the validated canonical bytes and typed statement digest.
func (s ReleaseExportStatement) Canonical() ([]byte, string, error) {
	if err := s.Validate(); err != nil {
		return nil, "", err
	}
	raw, err := canonical.Marshal(s)
	if err != nil {
		return nil, "", e.New(e.CodeVerifyFailed, "canonicalizing release export: %v", err)
	}
	digest, err := canonical.Digest(canonical.KindReleaseExport, s)
	if err != nil {
		return nil, "", e.New(e.CodeVerifyFailed, "digesting release export: %v", err)
	}
	return raw, digest, nil
}

// ReleaseExportSubjectSHA256 hashes exact blob bytes for integrity only; it is
// not a structured semantic identity or an authenticated receipt.
func ReleaseExportSubjectSHA256(file []byte) string {
	digest := sha256.Sum256(file)
	return hex.EncodeToString(digest[:])
}

// DecodeReleaseExportPayload admits only validated, byte-exact canonical payloads.
func DecodeReleaseExportPayload(payload []byte) (ReleaseExportStatement, error) {
	var statement ReleaseExportStatement
	if err := canonical.UnmarshalExact(payload, &statement); err != nil {
		return ReleaseExportStatement{}, e.New(e.CodeVerifyFailed, "decoding release export payload: %v", err)
	}
	raw, _, err := statement.Canonical()
	if err != nil {
		return ReleaseExportStatement{}, err
	}
	if !bytes.Equal(raw, payload) {
		return ReleaseExportStatement{}, e.New(e.CodeVerifyFailed, "release export payload is not canonical")
	}
	return statement, nil
}

// CreateStatementBundle invokes keyless attest-blob for a private statement
// pathname. The caller owns the workspace and exact-input recheck. The returned
// path is untrusted output, not an authenticated statement or Release receipt;
// callers must authenticate its exact payload and signer before accepting it.
func (s *CosignOCISigner) CreateStatementBundle(ctx context.Context, input, digestHex, workspace string, unchanged func(context.Context) error) (string, error) {
	if err := contextError(ctx); err != nil {
		return "", err
	}
	if s == nil || s.runner == nil {
		return "", e.New(e.CodeInternal, "statement signer is not initialized")
	}
	if err := s.admit(); err != nil {
		return "", err
	}
	if s.keyTrust != nil {
		return "", e.New(e.CodeEngineCapability, "statement bundle creation requires a keyless signer")
	}
	if !canonical.IsDigest("sha256:"+digestHex) || unchanged == nil {
		return "", e.New(e.CodeUsage, "statement bundle creation requires an exact SHA-256 and input recheck")
	}
	if err := s.AdmitStatementBundle(); err != nil {
		return "", err
	}
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 3*time.Minute)
		defer cancel()
	}
	return cosignrun.CreateBundle(ctx, cosignrun.BundleOptions{
		Run:               s.run,
		Environment:       ociCosignEnvironment(os.Environ(), ""),
		PreserveToolCodes: true,
		Arguments: func(attempt int) ([]string, string, error) {
			output := filepath.Join(workspace, fmt.Sprintf("bundle-%d.json", attempt))
			return []string{"attest-blob", "--yes", "--new-bundle-format", "--bundle", output, "--statement", input, "--hash", digestHex, "--oidc-provider", "github-actions", "--fulcio-auth-flow=token", "artifact"}, output, nil
		},
		Unchanged: unchanged,
	})
}

// AdmitStatementBundle checks the hosted OIDC capability before staging inputs.
// Verification does not require producer credentials.
func (s *CosignOCISigner) AdmitStatementBundle() error {
	if s == nil || s.runner == nil {
		return e.New(e.CodeInternal, "statement signer is not initialized")
	}
	if s.keyTrust != nil {
		return e.New(e.CodeEngineCapability, "statement bundle creation requires a keyless signer")
	}
	if strings.TrimSpace(os.Getenv("ACTIONS_ID_TOKEN_REQUEST_URL")) == "" || strings.TrimSpace(os.Getenv("ACTIONS_ID_TOKEN_REQUEST_TOKEN")) == "" {
		return e.New(e.CodeTrustPolicyMissing, "release export signing requires GitHub Actions OIDC credentials")
	}
	if s.issuer != "https://token.actions.githubusercontent.com" {
		return e.New(e.CodeTrustPolicyMissing, "release export signing requires the GitHub Actions OIDC issuer")
	}
	return nil
}
