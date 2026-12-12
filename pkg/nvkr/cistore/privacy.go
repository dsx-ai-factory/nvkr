// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cistore

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/remote"
)

type backend struct {
	api       string
	client    *http.Client
	transport http.RoundTripper
	responses admissionResponses
	wait      func(context.Context, time.Duration) error
	now       func() time.Time
}

func newBackend() *backend {
	return &backend{
		api: "https://api.github.com",
		client: &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return e.New(e.CodeFetchFailed, "CI storage API redirects are not admitted")
		}},
		transport: http.DefaultTransport,
	}
}

type account struct {
	Login string `json:"login"`
	Type  string `json:"type"`
}

type repositoryRecord struct {
	ID         uint64          `json:"id"`
	FullName   string          `json:"full_name"`
	Owner      account         `json:"owner"`
	Private    *bool           `json:"private"`
	Visibility json.RawMessage `json:"visibility"`
}

type packageRecord struct {
	Name        string          `json:"name"`
	PackageType string          `json:"package_type"`
	Visibility  string          `json:"visibility"`
	Owner       account         `json:"owner"`
	Repository  json.RawMessage `json:"repository"`
}

func (b *backend) source(ctx context.Context, repository string, opts Options) (repositoryRecord, error) {
	var record repositoryRecord
	token := opts.RepositoryToken
	if token == "" {
		token = opts.Token
	}
	status, err := b.get(ctx, "/repos/"+repository, token, &record)
	if err != nil {
		return record, err
	}
	if status != http.StatusOK {
		return record, e.New(e.CodeFetchFailed, "CI storage source repository request returned HTTP %d", status)
	}
	if record.ID == 0 || record.FullName != repository || record.Owner.Login != strings.Split(repository, "/")[0] || (record.Owner.Type != "Organization" && record.Owner.Type != "User") {
		return record, e.New(e.CodeTrustPolicyMissing, "CI storage source repository identity was not authenticated by GitHub")
	}
	return record, nil
}

// Default transfer packages must have no reported repository association even
// while the source is private. The explicit job-token profile admits a private
// package readable by the job token (grant evidence: a private package granted
// to several repositories is readable from each) and internal packages on
// ADR-20's enterprise-wide-read basis with no grant claim, while refusing any
// present link naming a non-private repository. Neither check proves
// independent grants; operators retain that ACL obligation.
func (b *backend) checkPrivacy(ctx context.Context, request Request, source repositoryRecord, opts Options) (bool, error) {
	if opts.PlatformTokenCarrier {
		if source.ID != 0 {
			// A carrier missing at entry remains bound to the initially
			// authenticated repository throughout this upload.
			packageName := strings.ToLower(strings.Split(request.Repository, "/")[1]) + "/ci-artifacts"
			return b.checkSeedPrivacy(ctx, packageName, source, opts, platformTokenSeed)
		}
		return b.checkPlatformTokenCarrier(ctx, request, opts)
	}
	return b.checkPackagePrivacy(ctx, strings.ToLower(strings.Split(request.Repository, "/")[1])+"/ci-artifacts", source, opts, true)
}

// Reauthenticate source privacy at every carrier boundary, including the final
// pre-write check. A prior source record is not authority for current visibility.
func (b *backend) checkPlatformTokenCarrier(ctx context.Context, request Request, opts Options) (bool, error) {
	packageName := strings.ToLower(strings.Split(request.Repository, "/")[1]) + "/ci-artifacts"
	_, exists, err := b.inspectPlatformTokenPackage(ctx, request.Repository, packageName, opts)
	return exists, err
}

const (
	platformTokenPackageVisibilityMsg = "platform-token package visibility is not private or internal"
	platformTokenLinkedRepoPublicMsg  = "platform-token package linked repository is not private or internal"
)

func isPrivateRepository(repo repositoryRecord) bool {
	return repo.Private != nil && *repo.Private && privateRepositoryVisibility(repo.Visibility)
}

func isAbsentJSON(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null"))
}

func decodeLinkedRepository(raw json.RawMessage) (repositoryRecord, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return repositoryRecord{}, false
	}
	var linked repositoryRecord
	if err := json.Unmarshal(trimmed, &linked); err != nil {
		return repositoryRecord{}, false
	}
	return linked, true
}

func isValidPrivateLinkedRepository(raw json.RawMessage) bool {
	linked, ok := decodeLinkedRepository(raw)
	return ok && linked.ID != 0 && validateSourceRepository(linked.FullName) == nil && isPrivateRepository(linked)
}

// validatePresentPrivateLink admits absent or null repository metadata and
// refuses a present link that is malformed, lacks a canonical repository
// identity, or does not name a private/internal repository.
func validatePresentPrivateLink(raw json.RawMessage) error {
	if isAbsentJSON(raw) {
		return nil
	}
	if !isValidPrivateLinkedRepository(raw) {
		return e.New(e.CodeTrustPolicyMissing, platformTokenLinkedRepoPublicMsg)
	}
	return nil
}

// RequirePlatformTokenPair checks that both package and repository job tokens
// are present and identical for platform-token-v1 carrier admission.
func RequirePlatformTokenPair(token, repositoryToken string) error {
	if !safeText(token, 16384) || !safeText(repositoryToken, 16384) ||
		subtle.ConstantTimeCompare([]byte(token), []byte(repositoryToken)) != 1 {
		return e.New(e.CodeTrustPolicyMissing, "platform-token carrier requires matching repository and package job tokens")
	}
	return nil
}

func validatePlatformTokenPair(opts Options) error {
	if opts.PlatformTokenCarrier {
		return RequirePlatformTokenPair(opts.Token, opts.RepositoryToken)
	}
	if opts.RepositoryToken != "" && subtle.ConstantTimeCompare([]byte(opts.Token), []byte(opts.RepositoryToken)) != 1 {
		return e.New(e.CodeTrustPolicyMissing, "platform-token admission requires matching repository and package job tokens")
	}
	return nil
}

// Seeded job-token destinations and carriers share the same private admission.
// For a private package, a successful job-token read is treated as grant
// evidence under the assumption that GITHUB_TOKEN can read only private
// packages granted to this repository (proving access is granted to this
// repository rather than owned by it; a private package granted to several
// repositories is readable from each). Internal packages stay admitted on
// ADR-20's enterprise-wide-read basis with no grant claim. Absent or null
// repository links are admitted; a present link that is malformed, lacks
// repository identity, or names a non-private repository is refused. Absence
// permits only a metadata seed, never payload access.
func (b *backend) inspectPlatformTokenPackage(ctx context.Context, sourceRepository, packageName string, opts Options) (repositoryRecord, bool, error) {
	if err := validatePlatformTokenPair(opts); err != nil {
		return repositoryRecord{}, false, err
	}
	source, err := b.source(ctx, sourceRepository, opts)
	if err != nil {
		if ctx.Err() != nil || e.Retryable(err) {
			return source, false, err
		}
		return source, false, e.Wrap(e.CodeTrustPolicyMissing, err, "platform-token source metadata is unavailable")
	}
	if !isPrivateRepository(source) {
		return source, false, e.New(e.CodeTrustPolicyMissing, "platform-token package requires a private/internal source repository")
	}
	record, exists, err := b.lookupPackage(ctx, packageName, source, opts)
	if err != nil {
		if ctx.Err() != nil || e.Retryable(err) {
			return source, false, err
		}
		return source, false, e.Wrap(e.CodeTrustPolicyMissing, err, "platform-token package metadata is unavailable")
	}
	if !exists {
		return source, false, nil
	}
	if !privateVisibility(record.Visibility) {
		return source, false, e.New(e.CodeTrustPolicyMissing, platformTokenPackageVisibilityMsg)
	}
	if err := validatePresentPrivateLink(record.Repository); err != nil {
		return source, false, err
	}
	return source, true, nil
}

func linkedPackageRepository(record packageRecord, source repositoryRecord) bool {
	linked, ok := decodeLinkedRepository(record.Repository)
	return ok && linked.ID == source.ID && linked.FullName == source.FullName
}

func (b *backend) checkPackagePrivacy(ctx context.Context, packageName string, source repositoryRecord, opts Options, requireUnlinked bool) (bool, error) {
	record, exists, err := b.lookupPackage(ctx, packageName, source, opts)
	if err != nil || !exists {
		return false, err
	}
	if !privateVisibility(record.Visibility) {
		return false, e.New(e.CodeTrustPolicyMissing, "CI storage requires the exact private or internal GHCR package")
	}
	// GitHub's package schema makes repository optional and nullable; its GET
	// example omits the field. Both forms report no association. This is only
	// provider metadata, not proof of effective grants or future visibility.
	// https://docs.github.com/en/rest/packages/packages#get-a-package-for-an-organization
	if !isAbsentJSON(record.Repository) {
		if requireUnlinked {
			return false, e.New(e.CodeTrustPolicyMissing, "GHCR package %q must be private/internal and unlinked from repositories", packageName)
		}
		if !isValidPrivateLinkedRepository(record.Repository) {
			return false, e.New(e.CodeTrustPolicyMissing, "CI storage rejects public or unknown linked repository access; a public source GITHUB_TOKEN may auto-link an unsuitable package")
		}
	}
	return true, nil
}

// lookupPackage authenticates the exact package identity. Callers own visibility,
// linkage and missing-package policy; a successful lookup does not admit use.
func (b *backend) lookupPackage(ctx context.Context, packageName string, source repositoryRecord, opts Options) (packageRecord, bool, error) {
	kind := "users"
	if source.Owner.Type == "Organization" {
		kind = "orgs"
	}
	packagePath := "/" + kind + "/" + url.PathEscape(source.Owner.Login) + "/packages/container/" + url.PathEscape(packageName)
	var record packageRecord
	status, err := b.get(ctx, packagePath, opts.Token, &record)
	if err != nil {
		return packageRecord{}, false, err
	}
	if status == http.StatusNotFound {
		return packageRecord{}, false, nil
	}
	if status != http.StatusOK {
		return packageRecord{}, false, e.New(e.CodeFetchFailed, "GHCR package request returned HTTP %d", status)
	}
	if record.Name != packageName || record.PackageType != "container" || !strings.EqualFold(record.Owner.Login, source.Owner.Login) {
		return packageRecord{}, false, e.New(e.CodeTrustPolicyMissing, "GHCR package identity was not authenticated by GitHub")
	}
	return record, true, nil
}

type packageSeedPolicy uint8

const (
	unlinkedSeed packageSeedPolicy = iota + 1
	platformTokenSeed
)

func (b *backend) ensurePrivatePackage(ctx context.Context, repository name.Repository, source repositoryRecord, opts Options, policy packageSeedPolicy) error {
	// The repository was admitted before this operation; GitHub names packages
	// relative to the already-authenticated owner namespace.
	packageName := strings.TrimPrefix(repository.RepositoryStr(), strings.ToLower(source.Owner.Login)+"/")
	exists, err := b.checkSeedPrivacy(ctx, packageName, source, opts, policy)
	if err != nil || exists {
		return err
	}
	// This is the only pre-admission write: no filesystem layers, payload,
	// source path or run metadata. Never rely on GHCR's initial visibility.
	seed, err := mutate.Config(empty.Image, v1.Config{Labels: map[string]string{"nvkr.dev/ci-carrier-seed": "metadata-only-v1"}, Cmd: []string{"/__nvkr_ci_carrier_not_executable__"}})
	if err != nil {
		return e.New(e.CodeInternal, "constructing metadata-only private package seed")
	}
	if err := remote.Write(repository.Tag("privacy-probe-v1"), seed, b.registryOptions(ctx, opts)...); err != nil {
		code := e.CodeFetchFailed
		if policy == platformTokenSeed {
			code = admissionFailureCode(err)
		}
		return safeIOError(ctx, code, "seeding metadata-only private package")
	}
	return b.confirmSeedPrivacy(ctx, packageName, source, opts, policy)
}

func (b *backend) checkSeedPrivacy(ctx context.Context, packageName string, source repositoryRecord, opts Options, policy packageSeedPolicy) (bool, error) {
	switch policy {
	case platformTokenSeed:
		current, exists, err := b.inspectPlatformTokenPackage(ctx, source.FullName, packageName, opts)
		if err != nil {
			return false, err
		}
		if source.ID == 0 || current.ID != source.ID {
			return false, e.New(e.CodeTrustPolicyMissing, "platform-token publishing repository identity changed during package seeding")
		}
		return exists, nil
	case unlinkedSeed:
		return b.checkPackagePrivacy(ctx, packageName, source, opts, true)
	default:
		return false, e.New(e.CodeInternal, "unknown private package seed policy")
	}
}

// A successful registry write can precede visibility in the Packages API.
// Retry only absence after the metadata seed; an explicit policy rejection is
// terminal. No payload is admitted until the exact package passes every check.
func (b *backend) confirmSeedPrivacy(ctx context.Context, packageName string, source repositoryRecord, opts Options, policy packageSeedPolicy) error {
	wait := b.wait
	if wait == nil {
		wait = waitChunkRetry
	}
	const attempts = 6
	for attempt := range attempts {
		exists, err := b.checkSeedPrivacy(ctx, packageName, source, opts, policy)
		if err != nil || exists {
			return err
		}
		if attempt+1 < attempts {
			// Five absence waits total 62 seconds. Each get retains its own
			// bounded rate-limit retries under the caller's operation deadline.
			if err := wait(ctx, (2*time.Second)<<attempt); err != nil {
				return safeIOError(ctx, e.CodeTimeout, "private package confirmation wait canceled")
			}
		}
	}
	return e.New(e.CodeTrustPolicyMissing, "metadata seed did not establish an API-confirmed private package")
}

func privateVisibility(visibility string) bool {
	return visibility == "private" || visibility == "internal"
}

// GitHub's minimal repository schema requires private, checked by the caller,
// but permits visibility to be omitted. A supplied value must still be known
// and private/internal; explicit null, empty, public and malformed values fail.
func privateRepositoryVisibility(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return true
	}
	var visibility string
	return json.Unmarshal(raw, &visibility) == nil && privateVisibility(visibility)
}

func (b *backend) get(ctx context.Context, endpoint, token string, result any) (int, error) {
	// Four 30-second requests and three waits of at most 120 seconds.
	ctx, cancel := context.WithTimeout(ctx, 8*time.Minute)
	defer cancel()
	key := admissionResponseKey{url: b.api + endpoint, token: token}
	held, conditional := b.responses.lookup(key)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, key.url, nil)
	if err != nil {
		b.responses.forget(key)
		return 0, e.New(e.CodeFetchFailed, "constructing CI storage admission request")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if conditional {
		req.Header.Set("If-None-Match", held.etag)
	}
	response, err := b.admissionGET(ctx, req, key)
	if err != nil {
		b.responses.forget(key)
		return 0, err
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusNotModified {
		// A fresh authenticated response must validate the exact representation
		// sent in this request. The cache alone never grants access.
		etags := response.Header.Values("ETag")
		if !conditional || req.Header.Get("If-None-Match") != held.etag ||
			len(etags) > 1 || (len(etags) == 1 && !matchingAdmissionETags(etags[0], held.etag)) ||
			json.Unmarshal(held.raw, result) != nil {
			b.responses.forget(key)
			return 0, e.New(e.CodeTrustPolicyMissing, "CI storage admission received an invalid conditional response")
		}
		if ctx.Err() != nil {
			b.responses.forget(key)
			return 0, safeIOError(ctx, e.CodeTimeout, "CI storage admission canceled")
		}
		return http.StatusOK, nil
	}
	// Every replacement or failure invalidates the previous representation.
	b.responses.forget(key)
	if response.StatusCode != http.StatusOK {
		return response.StatusCode, nil
	}
	const bodyLimit = 1 << 20
	raw, err := io.ReadAll(io.LimitReader(response.Body, bodyLimit+1))
	if err != nil {
		return 0, safeIOError(ctx, admissionFailureCode(err), "reading CI storage admission response")
	}
	if len(raw) > bodyLimit || canonical.ValidateJSONDocument(raw) != nil || json.Unmarshal(raw, result) != nil {
		return 0, e.New(e.CodeTrustPolicyMissing, "CI storage admission response is malformed or oversized")
	}
	if ctx.Err() != nil {
		return 0, safeIOError(ctx, e.CodeTimeout, "CI storage admission canceled")
	}
	etags := response.Header.Values("ETag")
	if len(etags) == 1 && validAdmissionETag(etags[0]) {
		b.responses.remember(key, admissionResponse{etag: etags[0], raw: raw})
	}
	return response.StatusCode, nil
}

func safeIOError(ctx context.Context, code e.Code, message string) error {
	if ctx != nil && ctx.Err() != nil {
		return e.Wrap(e.CodeTimeout, ctx.Err(), "%s", message)
	}
	// Upstream HTTP and registry errors can contain credentials or response bodies.
	return e.New(code, "%s", message)
}

func admit(ctx context.Context, request Request, opts Options) (context.Context, context.CancelFunc, Options, error) {
	if ctx == nil {
		return nil, nil, opts, e.New(e.CodeUsage, "CI storage requires a non-nil context")
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, opts, e.Wrap(e.CodeTimeout, err, "CI storage canceled")
	}
	if err := request.validate(); err != nil {
		return nil, nil, opts, err
	}
	return admitSource(ctx, request.Repository, opts)
}

func admitSource(ctx context.Context, repository string, opts Options) (context.Context, context.CancelFunc, Options, error) {
	if ctx == nil {
		return nil, nil, opts, e.New(e.CodeUsage, "private package admission requires a non-nil context")
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, opts, e.Wrap(e.CodeTimeout, err, "private package admission canceled")
	}
	if err := validateSourceRepository(repository); err != nil {
		return nil, nil, opts, err
	}
	if opts.RepositoryToken != "" && !safeText(opts.RepositoryToken, 16384) {
		return nil, nil, opts, e.New(e.CodeTrustPolicyMissing, "repository metadata credential is malformed")
	}
	if opts.PlatformTokenCarrier {
		if err := RequirePlatformTokenPair(opts.Token, opts.RepositoryToken); err != nil {
			return nil, nil, opts, err
		}
	}
	if !safeText(opts.Token, 16384) {
		return nil, nil, opts, e.New(e.CodeTrustPolicyMissing, "CI storage requires an explicit access token")
	}
	if opts.Username == "" {
		opts.Username = strings.Split(repository, "/")[0]
	}
	if !safeText(opts.Username, 256) || strings.Contains(opts.Username, ":") {
		return nil, nil, opts, e.New(e.CodeUsage, "CI storage requires a safe credential username")
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Minute)
	return ctx, cancel, opts, nil
}
