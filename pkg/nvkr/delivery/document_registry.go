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
	"strings"
	"time"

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
		if err := remote.Put(ref, image, registryOptions(ctx, options)...); err != nil {
			return ref.Name(), registryPublishError(ctx, err, "publishing document manifest and referrers")
		}
	}
	return ref.Name(), nil
}

// PullDocumentArtifact checks the exact standard wrapper and bounded payload.
// Returned bytes remain untrusted until the owning module authenticates them.
func PullDocumentArtifact(ctx context.Context, reference, mediaType string, limit int64, options RegistryOptions) ([]byte, error) {
	return PullDocumentArtifactWithSubject(ctx, reference, mediaType, limit, nil, options)
}

// PullDocumentArtifactWithSubject requires the exact wrapper, including subject.
func PullDocumentArtifactWithSubject(ctx context.Context, reference, mediaType string, limit int64, subject *DocumentSubject, options RegistryOptions) ([]byte, error) {
	return pullDocumentArtifact(ctx, reference, mediaType, limit, subject, 0, options)
}

// PullDocumentReferrer checks the discovered manifest's size in addition to its
// pinned digest, wrapper and subject, before fetching any payload bytes.
func PullDocumentReferrer(ctx context.Context, candidate DocumentReferrer, mediaType string, limit int64, subject *DocumentSubject, options RegistryOptions) ([]byte, error) {
	if candidate.ManifestSize <= 0 || candidate.ManifestSize > 1<<20 {
		return nil, e.New(e.CodeVerifyFailed, "document referrer has an invalid manifest size")
	}
	return pullDocumentArtifact(ctx, candidate.Reference, mediaType, limit, subject, candidate.ManifestSize, options)
}

func pullDocumentArtifact(ctx context.Context, reference, mediaType string, limit int64, subject *DocumentSubject, manifestSize int64, options RegistryOptions) ([]byte, error) {
	if err := admitDocumentTransport(ctx, mediaType, limit, options); err != nil {
		return nil, err
	}
	if err := validateDocumentSubject(subject); err != nil {
		return nil, err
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
		return nil, e.New(e.CodeUnpinnedSource, "document download requires a canonical digest reference")
	}
	descriptor, err := remote.Get(ref, registryOptions(ctx, options)...)
	if err != nil {
		return nil, classifyContext(ctx, documentFetchError(err, "fetching document manifest"))
	}
	if (manifestSize != 0 && int64(len(descriptor.Manifest)) != manifestSize) || len(descriptor.Manifest) > 1<<20 || digestBytes(descriptor.Manifest) != ref.DigestStr() || descriptor.MediaType != types.OCIManifestSchema1 {
		return nil, e.New(e.CodeVerifyFailed, "document manifest differs from its pinned identity")
	}
	image, err := descriptor.Image()
	if err != nil {
		return nil, e.Wrap(e.CodeVerifyFailed, err, "opening document manifest")
	}
	manifest, err := image.Manifest()
	if err != nil {
		return nil, e.Wrap(e.CodeVerifyFailed, err, "decoding document manifest")
	}
	if manifest.Config.MediaType != types.MediaType(mediaType) || len(manifest.Layers) != 1 || manifest.Layers[0].MediaType != types.MediaType(mediaType) || len(manifest.Layers[0].URLs) != 0 || manifest.Layers[0].Size <= 0 || manifest.Layers[0].Size > limit {
		return nil, e.New(e.CodeVerifyFailed, "document transport changes its type, membership or payload bound")
	}
	layer, err := remote.Layer(ref.Context().Digest(manifest.Layers[0].Digest.String()), registryOptions(ctx, options)...)
	if err != nil {
		return nil, classifyContext(ctx, documentFetchError(err, "fetching document payload"))
	}
	stream, err := layer.Compressed()
	if err != nil {
		return nil, classifyContext(ctx, documentFetchError(err, "opening document payload"))
	}
	raw, readErr := io.ReadAll(io.LimitReader(stream, manifest.Layers[0].Size+1))
	if err := errors.Join(readErr, stream.Close()); err != nil {
		return nil, classifyContext(ctx, documentFetchError(err, "reading document payload"))
	}
	if int64(len(raw)) != manifest.Layers[0].Size || digestBytes(raw) != manifest.Layers[0].Digest.String() {
		return nil, e.New(e.CodeVerifyFailed, "document payload differs from descriptor")
	}
	expected, err := documentTransportImageWithSubject(raw, mediaType, subject)
	if err != nil {
		return nil, e.Wrap(e.CodeInternal, err, "reconstructing document transport")
	}
	digest, err := expected.Digest()
	if err != nil {
		return nil, e.Wrap(e.CodeInternal, err, "digesting reconstructed document transport")
	}
	if digest.String() != ref.DigestStr() {
		return nil, e.New(e.CodeVerifyFailed, "document wrapper differs from standard transport")
	}
	return raw, nil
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
