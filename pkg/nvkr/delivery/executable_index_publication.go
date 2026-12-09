// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package delivery

import (
	"context"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/heldfile"
)

func hasIndexOutput(output *OutputBinding) bool {
	return output != nil && (output.ImageIndex != nil || output.ExecutableIndex != nil)
}

func outputIndexDescriptors(output *OutputBinding) []Descriptor {
	var descriptors []Descriptor
	if output.ExecutableIndex != nil {
		for _, child := range output.ExecutableIndex.Description.Children {
			descriptors = append(descriptors, Descriptor{MediaType: MediaOCIManifest, Digest: child.ManifestDigest, Size: child.Size})
		}
	} else {
		for _, child := range output.ImageIndex.Children {
			descriptors = append(descriptors, Descriptor{Digest: child.ManifestDigest, Size: child.Size})
		}
	}
	return descriptors
}

func admitExecutableIndexInput(input ObjectInput) error {
	if input.Output == nil || input.Output.ExecutableIndex == nil || !input.Layout || input.Evidence != nil {
		return e.New(e.CodeVerifyFailed, "executable index requires a layout and exact output binding")
	}
	return validateExecutableIndexObject(PublishedObject{Name: input.Name, Kind: input.Kind, ArtifactType: input.ArtifactType, Output: input.Output,
		DescriptorDigest: input.BlobDigest, Size: input.Output.ExecutableIndex.Description.Size, BlobDigest: input.BlobDigest, SemanticDigest: input.SemanticDigest, OS: input.OS, Arch: input.Arch})
}

// This projection is used only by shared OCI transport. It does not choose a
// verifier: the explicit executable binding selects its separate byte contract.
func executableTransportDescription(description ExecutableIndexDescription) ImageIndexDescription {
	result := ImageIndexDescription{Digest: description.Digest, Size: description.Size}
	for _, child := range description.Children {
		result.Children = append(result.Children, ImageIndexChild{Platform: child.Platform, MediaType: MediaOCIManifest, ManifestDigest: child.ManifestDigest, Size: child.Size})
	}
	return result
}

func (writer layoutWriter) importExecutableIndexLayout(ctx context.Context, input ObjectInput) (Descriptor, string, error) {
	if err := admitExecutableIndexInput(input); err != nil {
		return Descriptor{}, "", err
	}
	description := input.Output.ExecutableIndex.Description
	object := PublishedObject{Name: input.Name, Kind: input.Kind, ArtifactType: input.ArtifactType, Output: input.Output,
		DescriptorDigest: input.BlobDigest, Size: description.Size, BlobDigest: input.BlobDigest, SemanticDigest: input.SemanticDigest, OS: input.OS, Arch: input.Arch}
	if err := validateExecutableIndexObject(object); err != nil {
		return Descriptor{}, "", err
	}
	index, err := OpenExecutableIndex(ctx, input.Path, description)
	if err != nil {
		return Descriptor{}, "", err
	}
	defer func() { _ = index.Close() }()
	return writer.importHeldImageIndex(ctx, object, index.storage)
}

// captureExecutableControls follows the frozen native descriptors and checks all
// control bytes. No layer is opened here; metadata transport has no payload claim.
func captureExecutableControls(ctx context.Context, object PublishedObject, closure *imageIndexClosure,
	open func(Descriptor, int64) (*heldfile.File, error),
) ([]ociManifest, error) {
	if err := validateExecutableIndexObject(object); err != nil {
		return nil, err
	}
	var err error
	closure.index, err = open(Descriptor{MediaType: MediaOCIIndex, Digest: object.DescriptorDigest, Size: object.Size}, 8<<20)
	if err != nil {
		return nil, err
	}
	for _, child := range object.Output.ExecutableIndex.Description.Children {
		descriptor := Descriptor{MediaType: MediaOCIManifest, Digest: child.ManifestDigest, Size: child.Size}
		if err := captureExecutableBlob(ctx, closure, descriptor, 8<<20, open); err != nil {
			return nil, err
		}
		var manifest ociManifest
		if err := decodeExecutableBlob(ctx, closure, descriptor, &manifest); err != nil {
			return nil, err
		}
		if err := captureExecutableBlob(ctx, closure, manifest.Config, 8<<20, open); err != nil {
			return nil, err
		}
	}
	return executableIndexControls(ctx, closure, object.Output.ExecutableIndex.Description)
}

func captureExecutableBlob(ctx context.Context, closure *imageIndexClosure, descriptor Descriptor, maximum int64,
	open func(Descriptor, int64) (*heldfile.File, error),
) error {
	if err := deliveryContext(ctx); err != nil {
		return err
	}
	if !isDigest(descriptor.Digest) || descriptor.Size < 0 || descriptor.Size > maximum || descriptor.Size > maxDeliveryFileBytes-closure.bytes {
		return e.New(e.CodeVerifyFailed, "executable blob exceeds descriptor bounds")
	}
	if file := closure.blobs[descriptor.Digest]; file != nil {
		if file.Size() != descriptor.Size {
			return e.New(e.CodeVerifyFailed, "executable blob repeats with a different size")
		}
		return nil
	}
	if len(closure.blobs) >= maxDeliveryObjects*8 {
		return e.New(e.CodeVerifyFailed, "executable closure exceeds object bound")
	}
	file, err := open(descriptor, maximum)
	if err != nil {
		return err
	}
	if file.Digest() != descriptor.Digest || file.Size() != descriptor.Size {
		_ = file.Close()
		return e.New(e.CodeVerifyFailed, "captured executable blob differs from its descriptor")
	}
	closure.blobs[descriptor.Digest] = file
	closure.bytes += file.Size()
	return nil
}

func populatePublishedExecutableIndex(ctx context.Context, object PublishedObject, closure *imageIndexClosure,
	open func(Descriptor, int64) (*heldfile.File, error),
) ([]ImageIndexChild, error) {
	manifests, err := captureExecutableControls(ctx, object, closure, open)
	if err != nil {
		return nil, err
	}
	for _, manifest := range manifests {
		if err := captureExecutableBlob(ctx, closure, manifest.Layers[0], maxDeliveryFileBytes, open); err != nil {
			return nil, err
		}
	}
	if err := verifyExecutableIndex(ctx, closure, object.Output.ExecutableIndex.Description); err != nil {
		return nil, err
	}
	return executableTransportDescription(object.Output.ExecutableIndex.Description).Children, nil
}

func executableIndexMetadata(ctx context.Context, root string, object PublishedObject) ([]Descriptor, []Descriptor, error) {
	closure := &imageIndexClosure{blobs: map[string]*heldfile.File{}}
	defer closure.close()
	manifests, err := captureExecutableControls(ctx, object, closure, func(descriptor Descriptor, maximum int64) (*heldfile.File, error) {
		return holdBlob(ctx, root, descriptor, maximum)
	})
	if err != nil {
		return nil, nil, err
	}
	controls := []Descriptor{{MediaType: MediaOCIIndex, Digest: object.DescriptorDigest, Size: object.Size}}
	var payloads []Descriptor
	for i, manifest := range manifests {
		child := object.Output.ExecutableIndex.Description.Children[i]
		controls = append(controls, Descriptor{MediaType: MediaOCIManifest, Digest: child.ManifestDigest, Size: child.Size}, manifest.Config)
		payloads = append(payloads, manifest.Layers[0])
	}
	return controls, payloads, nil
}
