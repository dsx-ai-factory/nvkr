// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/remote/transport"
	"github.com/google/go-containerregistry/pkg/v1/types"
)

// DocumentReferrer retains the index's manifest size for lazy integrity checks.
// It is an untrusted description, never an authenticated claim.
type DocumentReferrer struct {
	Reference    string
	ManifestSize int64
}

// DocumentReferrers discovers descriptive candidates, never authenticated claims.
// Bounds and ordering follow ADR-04 section 5. Predicate hints only prioritize.
func DocumentReferrers(ctx context.Context, subject, artifactType, predicateType string, max int, options RegistryOptions) ([]DocumentReferrer, error) {
	if err := admitDocumentTransport(ctx, artifactType, 1, options); err != nil {
		return nil, err
	}
	if max <= 0 || max > 32 {
		return nil, e.New(e.CodeUsage, "document discovery requires a candidate limit from 1 to 32")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	ctx = context.WithValue(ctx, documentReadKey{}, true)
	parse := []name.Option{name.StrictValidation}
	if options.PlainHTTP {
		parse = append(parse, name.Insecure)
	}
	ref, err := name.NewDigest(subject, parse...)
	if err != nil || ref.Name() != subject || !isDigest(ref.DigestStr()) {
		return nil, e.New(e.CodeUnpinnedSource, "document discovery requires a canonical digest reference")
	}
	// Explicit payload credentials never authorize discovery authentication.
	if options.Password != "" {
		options.Anonymous = true
		options.Username, options.Password = "", ""
	}
	opts := append(registryOptions(ctx, options), remote.WithReferrersTagFallback(true))
	index, err := remote.Referrers(ref, opts...)
	if err != nil {
		code := e.CodeSignatureInvalid
		var coded *e.Error
		var network *url.Error
		if errors.As(err, &coded) {
			return nil, classifyContext(ctx, e.Wrap(coded.Code, registryRedactedCause{cause: err}, "discovering document referrers"))
		}
		if errors.As(err, &network) {
			code = e.CodeUnavailable
		}
		var response *transport.Error
		if errors.As(err, &response) && (response.StatusCode == http.StatusUnauthorized || response.StatusCode == http.StatusForbidden) {
			code = e.CodeFetchFailed
		} else if errors.As(err, &response) && response.StatusCode >= 500 {
			code = e.CodeUnavailable
		}
		return nil, classifyContext(ctx, e.Wrap(code, registryRedactedCause{cause: err}, "discovering document referrers"))
	}
	raw, err := index.RawManifest()
	if err != nil {
		return nil, e.Wrap(e.CodeSignatureInvalid, err, "reading document referrers")
	}
	if len(raw) > 4<<20 {
		return nil, e.New(e.CodeSignatureInvalid, "document referrers exceed index bound")
	}
	if err := canonical.ValidateJSONDocument(raw); err != nil {
		return nil, e.Wrap(e.CodeSignatureInvalid, err, "invalid document referrers")
	}
	var manifest v1.IndexManifest
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return nil, e.Wrap(e.CodeSignatureInvalid, err, "decoding document referrers")
	}
	if manifest.SchemaVersion != 2 || manifest.MediaType != types.OCIImageIndex || len(manifest.Manifests) > 256 {
		return nil, e.New(e.CodeSignatureInvalid, "invalid or oversized document referrers index")
	}
	seen := map[string]bool{}
	var candidates []v1.Descriptor
	for _, descriptor := range manifest.Manifests {
		if descriptor.MediaType == "" || !isDigest(descriptor.Digest.String()) || descriptor.Size <= 0 || descriptor.Size > 1<<20 || len(descriptor.URLs) != 0 || len(descriptor.Data) != 0 || seen[descriptor.Digest.String()] {
			return nil, e.New(e.CodeSignatureInvalid, "invalid or duplicate document referrer descriptor")
		}
		seen[descriptor.Digest.String()] = true
		if descriptor.MediaType == types.OCIManifestSchema1 && descriptor.ArtifactType == artifactType {
			candidates = append(candidates, descriptor)
		}
	}
	slices.SortFunc(candidates, func(a, b v1.Descriptor) int {
		ah, bh := a.Annotations["dev.sigstore.bundle.predicateType"] == predicateType, b.Annotations["dev.sigstore.bundle.predicateType"] == predicateType
		if ah != bh {
			if ah {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Digest.String(), b.Digest.String())
	})
	refs := make([]DocumentReferrer, 0, min(max, len(candidates)))
	for _, candidate := range candidates[:min(max, len(candidates))] {
		refs = append(refs, DocumentReferrer{Reference: ref.Context().Digest(candidate.Digest.String()).Name(), ManifestSize: candidate.Size})
	}
	return refs, nil
}

// The pinned registry client buffers manifests and does not follow referrers
// pagination. Bound bodies before buffering and refuse incomplete discovery.
type documentReadKey struct{}
type documentReadTransport struct{ base http.RoundTripper }

func (t documentReadTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	// Distribution endpoints are the final two components. Repository components
	// may themselves be named referrers, manifests or blobs.
	original := request
	for original.Response != nil && original.Response.Request != nil {
		original = original.Response.Request
	}
	parts := strings.Split(strings.TrimSuffix(original.URL.Path, "/"), "/")
	endpoint, identifier := "", ""
	if len(parts) >= 2 {
		endpoint, identifier = parts[len(parts)-2], parts[len(parts)-1]
	}
	if publication, ok := request.Context().Value(documentFallbackPublicationKey{}).(*documentFallbackPublication); ok {
		var err error
		request, err = publication.admit(request)
		if err != nil {
			return nil, err
		}
		publication.observe(original)
		if original.Method == http.MethodGet && endpoint == "referrers" {
			return t.base.RoundTrip(request)
		}
	}
	response, err := t.base.RoundTrip(request)
	if err != nil {
		return response, err
	}
	limit := int64(maxDocumentArtifactBytes)
	switch endpoint {
	case "referrers":
		limit = 4 << 20
		if response.StatusCode == http.StatusOK && response.Header.Get("Link") != "" {
			return nil, errors.Join(e.New(e.CodeSignatureInvalid, "paginated document referrers are unsupported"), response.Body.Close())
		}
	case "manifests":
		limit = 4 << 20
		if strings.HasPrefix(identifier, "sha256:") {
			limit = 1 << 20
		}
	}
	if response.ContentLength > limit {
		return nil, errors.Join(e.New(e.CodeSignatureInvalid, "document response exceeds byte bound"), response.Body.Close())
	}
	response.Body = &documentReadBody{ReadCloser: response.Body, remaining: limit}
	return response, nil
}

type documentReadBody struct {
	io.ReadCloser
	remaining int64
}

func (b *documentReadBody) Read(p []byte) (int, error) {
	if b.remaining < 0 {
		return 0, e.New(e.CodeSignatureInvalid, "document response exceeds byte bound")
	}
	if int64(len(p)) > b.remaining+1 {
		p = p[:b.remaining+1]
	}
	n, err := b.ReadCloser.Read(p)
	b.remaining -= int64(n)
	if b.remaining < 0 {
		return n, e.New(e.CodeSignatureInvalid, "document response exceeds byte bound")
	}
	return n, err
}
