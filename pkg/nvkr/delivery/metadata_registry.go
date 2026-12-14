// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package delivery

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/sbom"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/v1/layout"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/remote/transport"
	"golang.org/x/sync/semaphore"
)

// PullMetadata fetches bounded manifests, configs and evidence, never output
// layers. Its result is an integrity description, not a verified publication.
func PullMetadata(ctx context.Context, reference, out string, options RegistryOptions) (Inspection, error) {
	return PullMetadataWithOptions(ctx, reference, out, MetadataPullOptions{Registry: options})
}

// PullMetadataWithOptions optionally reports provisional acquisition progress.
func PullMetadataWithOptions(ctx context.Context, reference, out string, request MetadataPullOptions) (Inspection, error) {
	return pullSelectedMetadata(ctx, reference, out, request, nil)
}

// PullSelectedMetadata retrieves intact original root bytes and only the named
// outputs' control/evidence closure. It never fetches output payloads or grants
// signature authority, and does not use the complete-metadata cache.
func PullSelectedMetadata(ctx context.Context, reference, out string, options RegistryOptions, names []string) (Inspection, error) {
	selection, err := newMetadataSelection(names)
	if err != nil {
		return Inspection{}, err
	}
	return pullSelectedMetadata(ctx, reference, out, MetadataPullOptions{Registry: options}, selection)
}

func pullSelectedMetadata(ctx context.Context, reference, out string, request MetadataPullOptions, selection metadataSelection) (Inspection, error) {
	options := request.Registry
	if err := deliveryContext(ctx); err != nil {
		return Inspection{}, err
	}
	if err := options.Validate(); err != nil {
		return Inspection{}, err
	}
	if _, bounded := ctx.Deadline(); !bounded {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Hour)
		defer cancel()
	}
	parse := []name.Option{name.StrictValidation}
	if options.PlainHTTP {
		parse = append(parse, name.Insecure)
	}
	ref, err := name.NewDigest(reference, parse...)
	if err != nil {
		return Inspection{}, e.Wrap(e.CodeUnpinnedSource, err, "parse metadata reference")
	}
	remoteOptions := registryOptions(ctx, options)
	// Reuse repository authentication only within this complete metadata pull.
	// Independent calls retain independent credentials, contexts and admission.
	puller, err := remote.NewPuller(remoteOptions...)
	if err != nil {
		return Inspection{}, metadataFetchError(ctx, err, "create metadata puller")
	}
	fetched, err := puller.Get(ctx, ref)
	if err != nil {
		return Inspection{}, metadataFetchError(ctx, err, "fetch metadata index")
	}
	if len(fetched.Manifest) > 8<<20 || digestBytes(fetched.Manifest) != ref.DigestStr() {
		return Inspection{}, e.New(e.CodeVerifyFailed, "metadata index identity/size differs")
	}
	var index ociIndex
	if err := json.Unmarshal(fetched.Manifest, &index); err != nil || index.artifactType() != MediaPublicationRoot || len(index.Manifests) != 1 {
		return Inspection{}, e.New(e.CodeVerifyFailed, "metadata index must contain one root")
	}
	stage, commit, cleanup, err := stageLayout(out)
	if err != nil {
		return Inspection{}, err
	}
	defer cleanup()
	writer := layoutWriter{root: stage, plain: true}
	boundedWriter := metadataBlobWriter{writer: writer, limit: maxMetadataBytes, inflight: semaphore.NewWeighted(maxMetadataReadBytes)}
	put := boundedWriter.put
	manifest := func(ctx context.Context, repo name.Repository, d Descriptor) (ociManifest, error) {
		got, err := puller.Get(ctx, repo.Digest(d.Digest))
		if err != nil {
			return ociManifest{}, metadataFetchError(ctx, err, "fetch metadata manifest")
		}
		if err := put(got.Manifest, d, 8<<20); err != nil {
			return ociManifest{}, err
		}
		var m ociManifest
		if err := json.Unmarshal(got.Manifest, &m); err != nil {
			return m, e.Wrap(e.CodeVerifyFailed, err, "decode metadata manifest")
		}
		return m, nil
	}
	blob := func(ctx context.Context, repo name.Repository, d Descriptor, max int64) error {
		return boundedWriter.copyBlob(ctx, d, max, func() (io.ReadCloser, error) {
			layer, err := puller.Layer(ctx, repo.Digest(d.Digest))
			if err != nil {
				return nil, metadataFetchError(ctx, err, "fetch metadata blob")
			}
			reader, err := layer.Compressed()
			if err != nil {
				return nil, metadataFetchError(ctx, err, "open metadata blob")
			}
			return reader, nil
		})
	}
	m, err := manifest(ctx, ref.Context(), index.Manifests[0])
	if err != nil {
		return Inspection{}, err
	}
	if m.artifactType() != MediaPublicationRoot || len(m.Layers) != 0 || !publicationConfigProfile(m) {
		return Inspection{}, e.New(e.CodeVerifyFailed, "invalid metadata root")
	}
	if err := blob(ctx, ref.Context(), m.Config, 8<<20); err != nil {
		return Inspection{}, err
	}
	config, err := readBlob(ctx, stage, m.Config, 8<<20)
	if err != nil {
		return Inspection{}, err
	}
	var root PublicationRoot
	if err := canonical.UnmarshalExact(config, &root); err != nil {
		return Inspection{}, e.Wrap(e.CodeVerifyFailed, err, "decode metadata root")
	}
	if err := root.Validate(); err != nil {
		return Inspection{}, err
	}
	if err := selection.requireOutputs(root); err != nil {
		return Inspection{}, err
	}
	if root.Release == nil {
		return Inspection{}, e.New(e.CodeVerifyFailed, "metadata release context missing")
	}
	refs, err := publicationReferences(ref, root, options.PlainHTTP)
	if err != nil {
		return Inspection{}, err
	}
	var progressMu sync.Mutex
	done := 0
	report := func(object *PublishedObject) {
		if request.Progress == nil {
			return
		}
		progressMu.Lock()
		defer progressMu.Unlock()
		if object != nil {
			done++
		}
		update := metadataProgressUpdate(ref.DigestStr(), done, len(root.Objects), object)
		request.Progress(update)
	}
	report(nil)
	fetchObject := func(ctx context.Context, o PublishedObject) error {
		child, ok := refs[o.Name]
		if !ok {
			return e.New(e.CodeVerifyFailed, "metadata member has no repository")
		}
		d := Descriptor{MediaType: publishedManifestMediaType(o), Digest: o.DescriptorDigest, Size: o.Size, ArtifactType: o.ArtifactType}
		m, err := manifest(ctx, child.Context(), d)
		if err != nil {
			return err
		}
		if o.Output != nil && o.Output.ImageIndex != nil {
			// Fetch only the bounded children named by the release binding.
			// The binding pins bytes, not media types. InspectMetadata matches
			// each child's native media type to the exact index bytes.
			for _, native := range o.Output.ImageIndex.Children {
				descriptor := Descriptor{Digest: native.ManifestDigest, Size: native.Size}
				image, err := manifest(ctx, child.Context(), descriptor)
				if err != nil {
					return err
				}
				if err := blob(ctx, child.Context(), image.Config, 8<<20); err != nil {
					return err
				}
			}
			return nil
		}
		if err := blob(ctx, child.Context(), m.Config, 8<<20); err != nil {
			return err
		}
		if o.Evidence != nil {
			if len(m.Layers) != 1 {
				return e.New(e.CodeVerifyFailed, "evidence requires one bounded layer")
			}
			if err := blob(ctx, child.Context(), m.Layers[0], sbom.MaxBundleBytes); err != nil {
				return err
			}
		}
		return nil
	}
	objects := make([]PublishedObject, 0, len(root.Objects))
	for _, object := range root.Objects {
		if selection.includes(object) {
			objects = append(objects, object)
		}
	}
	if err := fetchMetadataObjects(ctx, objects, func(ctx context.Context, object PublishedObject) error {
		if err := fetchObject(ctx, object); err != nil {
			return err
		}
		report(&object)
		return nil
	}); err != nil {
		return Inspection{}, err
	}

	got, err := writer.writeIndex(index)
	if err != nil {
		return Inspection{}, err
	}
	if got != ref.DigestStr() {
		return Inspection{}, e.New(e.CodeVerifyFailed, "noncanonical metadata index")
	}
	inspection, err := inspectSelectedMetadata(ctx, stage, false, ref.DigestStr(), nil, selection)
	if err != nil {
		return Inspection{}, err
	}
	if err := commit(); err != nil {
		return Inspection{}, err
	}
	return inspection, nil
}

// metadataFetchError preserves ADR-03 retryability without treating certificate
// or checksum/size verification errors or definitive registry rejections as outages.
func metadataFetchError(ctx context.Context, err error, operation string) error {
	if ctx.Err() != nil {
		return e.Wrap(e.CodeTimeout, ctx.Err(), "%s", operation)
	}
	// url.Error reports net.Error even for permanent protocol or request-policy
	// failures. Classify its underlying network cause, retaining the full error
	// chain for all other checks and for the returned diagnostic.
	networkCause := err
	var requestErr *url.Error
	for errors.As(networkCause, &requestErr) {
		networkCause = requestErr.Err
	}
	code := e.CodeFetchFailed
	var coded *e.Error
	var registryErr *transport.Error
	var certificateErr *tls.CertificateVerificationError
	var invalidCertificateErr x509.CertificateInvalidError
	var hostnameErr x509.HostnameError
	var unknownAuthorityErr x509.UnknownAuthorityError
	var systemRootsErr x509.SystemRootsError
	var networkErr net.Error
	switch {
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		code = e.CodeTimeout
	case errors.As(err, &coded):
		code = coded.Code
	case errors.As(err, &certificateErr), errors.As(err, &invalidCertificateErr),
		errors.As(err, &hostnameErr), errors.As(err, &unknownAuthorityErr), errors.As(err, &systemRootsErr):
		// HTTP's url.Error also implements net.Error for deterministic trust
		// failures. Keep these nonretryable, including direct X.509 errors
		// returned by TLS verification callbacks.
		code = e.CodeFetchFailed
	case errors.As(err, &registryErr):
		if registryErr.StatusCode >= 500 && registryErr.StatusCode < 600 ||
			registryErr.StatusCode == http.StatusRequestTimeout || registryErr.StatusCode == http.StatusTooManyRequests {
			code = e.CodeUnavailable
		}
	case errors.As(networkCause, &networkErr):
		code = e.CodeUnavailable
		if networkErr.Timeout() {
			code = e.CodeTimeout
		}
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		code = e.CodeUnavailable
	}
	return e.Wrap(code, err, "%s", operation)
}

// PushMetadata publishes only the release index/config after checking every
// referenced manifest exists. Caller-owned signature/provenance gates authorize
// release assembly; manifest existence alone is not acceptance.
func PushMetadata(ctx context.Context, source, repository string, options RegistryOptions) (string, error) {
	return PushMetadataWithOptions(ctx, source, repository, PushOptions{Registry: options})
}

// PushMetadataWithOptions binds optional prior metadata admission to the exact
// root being published. Metadata publication cannot advance payload aliases.
func PushMetadataWithOptions(ctx context.Context, source, repository string, request PushOptions) (published string, resultErr error) {
	ctx, observer := observeRegistry(ctx)
	observer.readOnly = true // Member admission precedes every metadata upload.
	defer func(observedCtx context.Context) { resultErr = observer.explain(observedCtx, resultErr) }(ctx)
	options := request.Registry
	if err := deliveryContext(ctx); err != nil {
		return "", err
	}
	if err := request.Validate(); err != nil {
		return "", err
	}
	if len(request.ImageTags) != 0 {
		return "", e.New(e.CodeUsage, "metadata publication cannot advance image tags")
	}
	ctx, cancel := registryPublicationContext(ctx, 20*time.Minute)
	defer cancel()
	inspection, err := InspectMetadata(ctx, source)
	if err != nil {
		return "", err
	}
	if request.ExpectedRootDigest != "" && inspection.RootDigest != request.ExpectedRootDigest {
		return "", e.New(e.CodeVerifyFailed, "publication root changed after metadata admission")
	}
	parse := []name.Option{name.StrictValidation}
	if options.PlainHTTP {
		parse = append(parse, name.Insecure)
	}
	repo, err := name.NewRepository(repository, parse...)
	if err != nil || repo.Name() != repository {
		return "", e.New(e.CodeUsage, "metadata publication requires canonical repository")
	}
	ref := repo.Digest(inspection.RootDigest)
	refs, err := publicationReferences(ref, inspection.Root, options.PlainHTTP)
	if err != nil {
		return "", err
	}
	for _, o := range inspection.Root.Objects {
		child, ok := refs[o.Name]
		if !ok {
			return "", e.New(e.CodeVerifyFailed, "metadata member lacks repository")
		}
		if _, err := ResolveDigest(ctx, child.Name(), options); err != nil {
			var coded *e.Error
			if errors.As(err, &coded) && coded.Code == e.CodeTimeout {
				return "", e.Wrap(e.CodeTimeout, err, "reading back metadata member %q", o.Name)
			}
			return "", registryReadbackError(ctx, err, "reading back metadata member %q", o.Name)
		}
	}
	path, err := layout.FromPath(source)
	if err != nil {
		return "", e.Wrap(e.CodeVerifyFailed, err, "open metadata layout")
	}
	index, err := path.ImageIndex()
	if err != nil {
		return "", e.Wrap(e.CodeVerifyFailed, err, "open metadata index")
	}
	digest, err := index.Digest()
	if err != nil {
		return "", e.Wrap(e.CodeVerifyFailed, err, "digest metadata index")
	}
	if digest.String() != inspection.RootDigest {
		return "", e.New(e.CodeVerifyFailed, "metadata index changed after membership inspection")
	}
	observer.readOnly = false
	if err := remote.WriteIndex(ref, index, registryOptions(ctx, options)...); err != nil {
		return "", registryPublishError(ctx, err, "publishing release metadata root")
	}
	return ref.Name(), nil
}
