// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package delivery

import (
	"context"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/heldfile"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/v1/remote"
)

// fetchRegistryIndexForObject selects semantics from complete output metadata,
// never from an annotation or media type. Both owners retain the exact closure.
func fetchRegistryIndexForObject(ctx context.Context, ref name.Digest, object PublishedObject, options []remote.Option) (*ImageIndex, error) {
	if err := validateImageIndexObject(object); err != nil {
		return nil, err
	}
	if ref.DigestStr() != object.DescriptorDigest {
		return nil, e.New(e.CodeVerifyFailed, "registry reference differs from index output")
	}
	if object.Output.ExecutableIndex == nil {
		return fetchRegistryImageIndex(ctx, ref, object.Size, object.Output.ImageIndex.RequiredPlatforms, options)
	}
	closure := &imageIndexClosure{blobs: map[string]*heldfile.File{}}
	complete := false
	defer func() {
		if !complete {
			closure.close()
		}
	}()
	children, err := populatePublishedExecutableIndex(ctx, object, closure, func(descriptor Descriptor, maximum int64) (*heldfile.File, error) {
		if descriptor.MediaType == MediaOCIIndex || descriptor.MediaType == MediaOCIManifest {
			raw, err := registryManifest(ctx, ref.Context().Digest(descriptor.Digest), descriptor, options)
			if err != nil {
				return nil, err
			}
			file, err := heldfile.FromBytesContext(ctx, raw, heldfile.Options{Label: "registry executable control", MaxBytes: maximum, ExpectedDigest: descriptor.Digest})
			if err != nil {
				return nil, classifyContext(ctx, e.Wrap(e.CodeVerifyFailed, err, "holding registry executable control"))
			}
			return file, nil
		}
		// Reuse the bounded network reader and its interruption classification.
		// Ownership of the single held file transfers directly to the closure.
		captured := &imageIndexClosure{blobs: map[string]*heldfile.File{}}
		if err := captureRegistryBlob(ctx, captured, ref.Context(), descriptor, maximum, options); err != nil {
			captured.close()
			return nil, err
		}
		return captured.blobs[descriptor.Digest], nil
	})
	if err != nil {
		return nil, err
	}
	complete = true
	return newImageIndex(closure, children), nil
}
