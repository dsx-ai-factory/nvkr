// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package delivery

import (
	"bytes"
	"context"
	"errors"
	"io"
	"mime"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/partial"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/remote/transport"
	"github.com/google/go-containerregistry/pkg/v1/static"
	"github.com/google/go-containerregistry/pkg/v1/types"
)

const maxDocumentArtifactBytes = 128 << 20

// PushDocumentArtifact carries bounded opaque document bytes in a deterministic
// single-layer OCI artifact. Config media type identifies the document family.
// It writes only an immutable manifest reference, with no signing authority.
// On upload failure the returned attempted reference may contain partial uploads.
func PushDocumentArtifact(ctx context.Context, repository, mediaType string, raw []byte, options RegistryOptions) (reference string, resultErr error) {
	return PushDocumentArtifactWithSubject(ctx, repository, mediaType, raw, nil, options)
}

// DocumentSubject describes the exact owning OCI manifest, never signer authority.
type DocumentSubject struct {
	MediaType, Digest string
	Size              int64
}

// PushDocumentArtifactWithSubject binds a document to an optional owner manifest.
// A nil subject preserves the original deterministic transport bytes.
func PushDocumentArtifactWithSubject(ctx context.Context, repository, mediaType string, raw []byte, subject *DocumentSubject, options RegistryOptions) (reference string, resultErr error) {
	ctx, observer := observeRegistry(ctx)
	if ctx != nil {
		ctx = context.WithValue(ctx, registryPublicationProgressKey{}, &registryPublicationProgress{})
	}
	defer func(observedCtx context.Context) { resultErr = observer.explain(observedCtx, resultErr) }(ctx)
	if err := admitDocumentTransport(ctx, mediaType, int64(len(raw)), options); err != nil {
		return "", err
	}
	if err := validateDocumentSubject(subject); err != nil {
		return "", err
	}
	ctx, cancel := registryPublicationContext(ctx, 5*time.Minute)
	defer cancel()
	parse := []name.Option{name.StrictValidation}
	if options.PlainHTTP {
		parse = append(parse, name.Insecure)
	}
	repo, err := name.NewRepository(repository, parse...)
	if err != nil || repo.Name() != repository || strings.ContainsAny(repository[strings.LastIndex(repository, "/")+1:], ":@") {
		return "", e.New(e.CodeUsage, "document publication requires a canonical untagged repository")
	}
	image, err := documentTransportImageWithSubject(bytes.Clone(raw), mediaType, subject)
	if err != nil {
		return "", e.Wrap(e.CodeInternal, err, "constructing document transport")
	}
	digest, err := image.Digest()
	if err != nil {
		return "", e.Wrap(e.CodeInternal, err, "digesting document transport")
	}
	ref := repo.Digest(digest.String())
	if subject == nil {
		if err := remote.Write(ref, image, registryOptions(ctx, options)...); err != nil {
			return ref.Name(), registryPublishError(ctx, err, "publishing document transport")
		}
	} else {
		// Upload dependencies using the client, then PUT the manifest once. Unlike
		// Write, Put also reconciles referrers for an already uploaded digest.
		layers, err := image.Layers()
		if err != nil {
			return ref.Name(), e.Wrap(e.CodeInternal, err, "reading document layers")
		}
		config, err := partial.ConfigLayer(image)
		if err != nil {
			return ref.Name(), e.Wrap(e.CodeInternal, err, "reading document config")
		}
		for _, layer := range append(layers, config) {
			if err := remote.WriteLayer(repo, layer, registryOptions(ctx, options)...); err != nil {
				return ref.Name(), registryPublishError(ctx, err, "publishing document blob")
			}
		}
		fallback := &documentFallbackPublication{tag: repo.Tag(strings.Replace(subject.Digest, ":", "-", 1))}
		publicationCtx := context.WithValue(ctx, documentReadKey{}, true)
		publicationCtx = context.WithValue(publicationCtx, documentFallbackPublicationKey{}, fallback)
		if err := remote.Put(ref, image, registryOptions(publicationCtx, options)...); err != nil {
			return ref.Name(), registryPublishError(ctx, err, "publishing document manifest and referrers")
		}
		if fallback.used.Load() {
			if err := verifyDocumentFallback(context.WithValue(ctx, documentReadKey{}, true), fallback.tag, image, options); err != nil {
				return ref.Name(), registryPublishError(ctx, err, "verifying document fallback for subject %s and bundle %s", subject.Digest, digest)
			}
		}
	}
	return ref.Name(), nil
}

type documentFallbackPublicationKey struct{}
type documentFallbackPublication struct {
	tag  name.Tag
	used atomic.Bool
}

// Guard the actual fallback PUT, including the pinned client's first merge.
// A pre-read cannot bound a later read/modify/write under concurrent writers.
// Every outgoing snapshot is bounded; readback handles lost updates separately.
func (publication *documentFallbackPublication) admit(request *http.Request) (*http.Request, error) {
	if request.Method != http.MethodPut || request.URL.Path != "/v2/"+publication.tag.RepositoryStr()+"/manifests/"+publication.tag.TagStr() {
		return request, nil
	}
	if request.Body == nil {
		return nil, e.New(e.CodeVerifyFailed, "document fallback PUT requires an index body")
	}
	raw, readErr := io.ReadAll(io.LimitReader(request.Body, 4<<20+1))
	if err := errors.Join(readErr, request.Body.Close()); err != nil {
		return nil, e.Wrap(e.CodeVerifyFailed, err, "reading document fallback PUT")
	}
	if len(raw) > 4<<20 {
		return nil, e.New(e.CodeVerifyFailed, "document fallback merge exceeds index byte bound")
	}
	index, err := v1.ParseIndexManifest(bytes.NewReader(raw))
	if err != nil {
		return nil, e.Wrap(e.CodeVerifyFailed, err, "decoding document fallback PUT")
	}
	if index.SchemaVersion != 2 || index.MediaType != types.OCIImageIndex || index.Subject != nil || len(index.Manifests) > 256 {
		return nil, e.New(e.CodeVerifyFailed, "invalid or oversized document fallback merge")
	}
	clone := request.Clone(request.Context())
	clone.Body = io.NopCloser(bytes.NewReader(raw))
	return clone, nil
}

// Observe the client's actual fallback request, without probing or changing the
// Referrers API route. Only the fallback path needs readback and reconciliation.
func (publication *documentFallbackPublication) observe(request *http.Request) {
	if request.Method == http.MethodGet && request.URL.Path == "/v2/"+publication.tag.RepositoryStr()+"/manifests/"+publication.tag.TagStr() {
		publication.used.Store(true)
	}
}

func verifyDocumentFallback(ctx context.Context, tag name.Tag, image v1.Image, options RegistryOptions) error {
	expected, err := partial.Descriptor(image)
	if err != nil {
		return e.Wrap(e.CodeInternal, err, "describing document fallback referrer")
	}
	// The expected digest commits to the exact manifest constructed above,
	// including its subject. An index descriptor has no separate subject field.
	const retries = 3
	for attempt := 0; ; attempt++ {
		index, err := readDocumentFallback(ctx, tag, options)
		if err != nil {
			return err
		}
		present, err := documentFallbackContains(index, *expected)
		if err != nil || present {
			return err
		}
		if attempt == retries {
			return e.New(e.CodeUnavailable, "fallback index for subject %s does not retain bundle %s after %d retries", strings.Replace(tag.TagStr(), "-", ":", 1), expected.Digest, retries)
		}
		if err := waitDocumentFallback(ctx, time.Duration(attempt+1)*20*time.Millisecond); err != nil {
			return err
		}
		// Re-read after backoff: another job may have added descriptors since
		// verification. Preserve all of them, including other artifact families.
		index, err = readDocumentFallback(ctx, tag, options)
		if err != nil {
			return err
		}
		present, err = documentFallbackContains(index, *expected)
		if err != nil || present {
			return err
		}
		if len(index.Manifests) >= 256 {
			return e.New(e.CodeVerifyFailed, "document fallback merge exceeds descriptor bound")
		}
		index.Manifests = append(index.Manifests, *expected)
		slices.SortFunc(index.Manifests, func(a, b v1.Descriptor) int {
			return strings.Compare(a.Digest.String(), b.Digest.String())
		})
		raw, err := canonical.Marshal(index)
		if err != nil {
			return e.Wrap(e.CodeInternal, err, "encoding document fallback index")
		}
		if len(raw) > 4<<20 {
			return e.New(e.CodeVerifyFailed, "document fallback merge exceeds index byte bound")
		}
		// Put only the index. Re-uploading the bundle would invoke the client's
		// unguarded merge again; WriteIndex would traverse unrelated manifests.
		if err := remote.Put(tag, aliasManifest(raw), registryOptions(ctx, options)...); err != nil {
			return err
		}
	}
}

func waitDocumentFallback(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return e.Wrap(e.CodeTimeout, ctx.Err(), "waiting to reconcile document fallback")
	case <-timer.C:
		return nil
	}
}

func readDocumentFallback(ctx context.Context, tag name.Tag, options RegistryOptions) (*v1.IndexManifest, error) {
	descriptor, err := remote.Get(tag, registryOptions(ctx, options)...)
	if isNotFoundError(err) {
		return &v1.IndexManifest{SchemaVersion: 2, MediaType: types.OCIImageIndex}, nil
	}
	if err != nil {
		return nil, err
	}
	if len(descriptor.Manifest) > 4<<20 || descriptor.MediaType != types.OCIImageIndex {
		return nil, e.New(e.CodeVerifyFailed, "invalid or oversized document fallback index")
	}
	if err := canonical.ValidateJSONDocument(descriptor.Manifest); err != nil {
		return nil, e.Wrap(e.CodeVerifyFailed, err, "invalid document fallback index")
	}
	index, err := v1.ParseIndexManifest(bytes.NewReader(descriptor.Manifest))
	if err != nil {
		return nil, e.Wrap(e.CodeVerifyFailed, err, "decoding document fallback index")
	}
	if index.SchemaVersion != 2 || index.MediaType != types.OCIImageIndex || len(index.Manifests) > 256 || index.Subject != nil {
		return nil, e.New(e.CodeVerifyFailed, "invalid or oversized document fallback index")
	}
	return index, nil
}

func documentFallbackContains(index *v1.IndexManifest, expected v1.Descriptor) (bool, error) {
	count := 0
	for _, descriptor := range index.Manifests {
		if descriptor.Digest != expected.Digest {
			continue
		}
		count++
		if count > 1 || descriptor.MediaType != expected.MediaType || descriptor.Size != expected.Size || descriptor.ArtifactType != expected.ArtifactType || len(descriptor.URLs) != 0 || len(descriptor.Data) != 0 {
			return false, e.New(e.CodeVerifyFailed, "document fallback descriptor for bundle %s differs from its subject-bound manifest", expected.Digest)
		}
	}
	return count == 1, nil
}

// PullDocumentArtifact checks the exact standard wrapper and bounded payload.
// Returned bytes remain untrusted until the owning module authenticates them.
func PullDocumentArtifact(ctx context.Context, reference, mediaType string, limit int64, options RegistryOptions) ([]byte, error) {
	return PullDocumentArtifactWithSubject(ctx, reference, mediaType, limit, nil, options)
}

// PullDocumentArtifactWithSubject requires the exact wrapper, including subject.
func PullDocumentArtifactWithSubject(ctx context.Context, reference, mediaType string, limit int64, subject *DocumentSubject, options RegistryOptions) ([]byte, error) {
	raw, _, err := pullDocumentArtifact(ctx, reference, []string{mediaType}, limit, subject, 0, options)
	return raw, err
}

// PullDocumentReferrer checks the discovered manifest's size in addition to its
// pinned digest, wrapper and subject, before fetching any payload bytes.
func PullDocumentReferrer(ctx context.Context, candidate DocumentReferrer, mediaType string, limit int64, subject *DocumentSubject, options RegistryOptions) ([]byte, error) {
	if candidate.ManifestSize <= 0 || candidate.ManifestSize > 1<<20 {
		return nil, e.New(e.CodeVerifyFailed, "document referrer has an invalid manifest size")
	}
	raw, _, err := pullDocumentArtifact(ctx, candidate.Reference, []string{mediaType}, limit, subject, candidate.ManifestSize, options)
	return raw, err
}

// PullDocumentArtifactMediaTypes admits only one of the caller's permitted
// document media types, returning the selected type with the exact payload.
// Every type retains the same pinned, bounded standard-wrapper validation as
// PullDocumentArtifact. Returned bytes and type grant no signer authority.
func PullDocumentArtifactMediaTypes(ctx context.Context, reference string, mediaTypes []string, limit int64, options RegistryOptions) ([]byte, string, error) {
	return pullDocumentArtifact(ctx, reference, mediaTypes, limit, nil, 0, options)
}

func pullDocumentArtifact(ctx context.Context, reference string, mediaTypes []string, limit int64, subject *DocumentSubject, manifestSize int64, options RegistryOptions) ([]byte, string, error) {
	if len(mediaTypes) == 0 {
		return nil, "", e.New(e.CodeUsage, "document download requires at least one permitted media type")
	}
	for _, mediaType := range mediaTypes {
		if err := admitDocumentTransport(ctx, mediaType, limit, options); err != nil {
			return nil, "", err
		}
	}
	if err := validateDocumentSubject(subject); err != nil {
		return nil, "", err
	}
	ctx = context.WithValue(ctx, documentReadKey{}, true)
	if _, bounded := ctx.Deadline(); !bounded {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 5*time.Minute)
		defer cancel()
	}
	parse := []name.Option{name.StrictValidation}
	if options.PlainHTTP {
		parse = append(parse, name.Insecure)
	}
	ref, err := name.NewDigest(reference, parse...)
	if err != nil || ref.Name() != reference || !isDigest(ref.DigestStr()) {
		return nil, "", e.New(e.CodeUnpinnedSource, "document download requires a canonical digest reference")
	}
	descriptor, err := remote.Get(ref, registryOptions(ctx, options)...)
	if err != nil {
		return nil, "", classifyContext(ctx, documentFetchError(err, "fetching document manifest"))
	}
	if (manifestSize != 0 && int64(len(descriptor.Manifest)) != manifestSize) || len(descriptor.Manifest) > 1<<20 || digestBytes(descriptor.Manifest) != ref.DigestStr() || descriptor.MediaType != types.OCIManifestSchema1 {
		return nil, "", e.New(e.CodeVerifyFailed, "document manifest differs from its pinned identity")
	}
	image, err := descriptor.Image()
	if err != nil {
		return nil, "", e.Wrap(e.CodeVerifyFailed, err, "opening document manifest")
	}
	manifest, err := image.Manifest()
	if err != nil {
		return nil, "", e.Wrap(e.CodeVerifyFailed, err, "decoding document manifest")
	}
	mediaType := string(manifest.Config.MediaType)
	if !slices.Contains(mediaTypes, mediaType) || len(manifest.Layers) != 1 || manifest.Layers[0].MediaType != types.MediaType(mediaType) || len(manifest.Layers[0].URLs) != 0 || manifest.Layers[0].Size <= 0 || manifest.Layers[0].Size > limit {
		return nil, "", e.New(e.CodeVerifyFailed, "document transport changes its type, membership or payload bound")
	}
	layer, err := remote.Layer(ref.Context().Digest(manifest.Layers[0].Digest.String()), registryOptions(ctx, options)...)
	if err != nil {
		return nil, "", classifyContext(ctx, documentFetchError(err, "fetching document payload"))
	}
	stream, err := layer.Compressed()
	if err != nil {
		return nil, "", classifyContext(ctx, documentFetchError(err, "opening document payload"))
	}
	raw, readErr := io.ReadAll(io.LimitReader(stream, manifest.Layers[0].Size+1))
	if err := errors.Join(readErr, stream.Close()); err != nil {
		return nil, "", classifyContext(ctx, documentFetchError(err, "reading document payload"))
	}
	if int64(len(raw)) != manifest.Layers[0].Size || digestBytes(raw) != manifest.Layers[0].Digest.String() {
		return nil, "", e.New(e.CodeVerifyFailed, "document payload differs from descriptor")
	}
	expected, err := documentTransportImageWithSubject(raw, mediaType, subject)
	if err != nil {
		return nil, "", e.Wrap(e.CodeInternal, err, "reconstructing document transport")
	}
	digest, err := expected.Digest()
	if err != nil {
		return nil, "", e.Wrap(e.CodeInternal, err, "digesting reconstructed document transport")
	}
	if digest.String() != ref.DigestStr() {
		return nil, "", e.New(e.CodeVerifyFailed, "document wrapper differs from standard transport")
	}
	return raw, mediaType, nil
}

func documentTransportImage(raw []byte, mediaType string) (v1.Image, error) {
	return documentTransportImageWithSubject(raw, mediaType, nil)
}

func documentTransportImageWithSubject(raw []byte, mediaType string, subject *DocumentSubject) (v1.Image, error) {
	if err := validateDocumentSubject(subject); err != nil {
		return nil, err
	}
	image := mutate.ConfigMediaType(mutate.MediaType(empty.Image, types.OCIManifestSchema1), types.MediaType(mediaType))
	image, err := mutate.AppendLayers(image, static.NewLayer(raw, types.MediaType(mediaType)))
	if err != nil {
		return nil, err
	}
	if subject != nil {
		hash, _ := v1.NewHash(subject.Digest)
		image = mutate.Subject(image, v1.Descriptor{MediaType: types.MediaType(subject.MediaType), Digest: hash, Size: subject.Size}).(v1.Image)
	}
	return image, nil
}

func admitDocumentTransport(ctx context.Context, mediaType string, limit int64, options RegistryOptions) error {
	if err := deliveryContext(ctx); err != nil {
		return err
	}
	if err := options.Validate(); err != nil {
		return err
	}
	if err := validateDocumentMediaType(mediaType); err != nil {
		return err
	}
	if limit <= 0 || limit > maxDocumentArtifactBytes {
		return e.New(e.CodeVerifyFailed, "document transport requires a positive bound at most 128 MiB")
	}
	return nil
}

func validateDocumentSubject(subject *DocumentSubject) error {
	if subject != nil && (subject.MediaType != string(types.OCIManifestSchema1) || !isDigest(subject.Digest) || subject.Size <= 0 || subject.Size > 1<<20) {
		return e.New(e.CodeVerifyFailed, "document subject requires an exact bounded OCI manifest descriptor")
	}
	return nil
}

// DescribeDocumentArtifact computes the standard manifest descriptor without I/O.
// It is descriptive; the pulling owner must still authenticate the document.
func DescribeDocumentArtifact(raw []byte, mediaType string) (DocumentSubject, error) {
	if err := validateDocumentMediaType(mediaType); err != nil {
		return DocumentSubject{}, err
	}
	if len(raw) == 0 || len(raw) > maxDocumentArtifactBytes {
		return DocumentSubject{}, e.New(e.CodeVerifyFailed, "document payload exceeds its bound")
	}
	image, err := documentTransportImage(raw, mediaType)
	if err != nil {
		return DocumentSubject{}, e.Wrap(e.CodeVerifyFailed, err, "describing document")
	}
	digest, err := image.Digest()
	if err != nil {
		return DocumentSubject{}, e.Wrap(e.CodeVerifyFailed, err, "digesting document")
	}
	manifest, err := image.RawManifest()
	if err != nil {
		return DocumentSubject{}, e.Wrap(e.CodeVerifyFailed, err, "reading document manifest")
	}
	return DocumentSubject{MediaType: string(types.OCIManifestSchema1), Digest: digest.String(), Size: int64(len(manifest))}, nil
}

func validateDocumentMediaType(mediaType string) error {
	parsed, params, err := mime.ParseMediaType(mediaType)
	if err != nil || parsed != mediaType || len(params) != 0 || len(mediaType) > 200 {
		return e.New(e.CodeUsage, "document transport requires a canonical media type")
	}
	return nil
}

func documentFetchError(err error, message string) error {
	code := e.CodeUnavailable
	var coded *e.Error
	if errors.As(err, &coded) {
		return e.Wrap(coded.Code, err, "%s", message)
	}
	var response *transport.Error
	if errors.As(err, &response) && (response.StatusCode == http.StatusUnauthorized || response.StatusCode == http.StatusForbidden) {
		code = e.CodeFetchFailed
	}
	return e.Wrap(code, err, "%s", message)
}
