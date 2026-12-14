// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package delivery

import (
	"context"
	"io"
	"maps"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func verifyExecutableIndex(ctx context.Context, closure *imageIndexClosure, expected ExecutableIndexDescription) error {
	if err := expected.validate(); err != nil {
		return err
	}
	if closure.index.Digest() != expected.Digest || closure.index.Size() != expected.Size {
		return e.New(e.CodeVerifyFailed, "executable index differs from its expected digest or size")
	}
	raw, err := closure.index.ReadAllContext(ctx, 8<<20)
	if err != nil {
		return classifyContext(ctx, e.Wrap(e.CodeVerifyFailed, err, "reading executable index"))
	}
	var index runnableIndex
	if err := canonical.UnmarshalExact(raw, &index); err != nil {
		return e.Wrap(e.CodeVerifyFailed, err, "decoding executable index")
	}
	annotations, _ := expected.Identity.annotations()
	if index.SchemaVersion != 2 || index.MediaType != MediaOCIIndex || index.ArtifactType != "" ||
		!maps.Equal(index.Annotations, annotations) || len(index.Manifests) != len(expected.Children) {
		return e.New(e.CodeVerifyFailed, "executable index has invalid media, annotations or child membership")
	}
	visited := make(map[string]bool)
	for i, descriptor := range index.Manifests {
		child := expected.Children[i]
		semantic, _ := child.Record.Digest()
		childAnnotations := maps.Clone(annotations)
		descriptorAnnotations := map[string]string{"dev.nvkr.semantic.digest": semantic, executableTypeAnnotation: "binary"}
		if len(child.Executables) == 1 {
			childAnnotations[executablePathAnnotation] = "/" + child.Executables[0]
			descriptorAnnotations[executablePathAnnotation] = "/" + child.Executables[0]
		}
		if descriptor.MediaType != MediaOCIManifest || descriptor.ArtifactType != "" || descriptor.Digest != child.ManifestDigest ||
			descriptor.Size != child.Size || !maps.Equal(descriptor.Annotations, descriptorAnnotations) ||
			descriptor.Platform == nil || *descriptor.Platform != (runnablePlatform{OS: child.Record.OS, Architecture: child.Record.Arch}) {
			return e.New(e.CodeVerifyFailed, "executable child descriptor differs from its platform, record or annotations")
		}
		var manifest ociManifest
		if err := decodeExecutableBlob(ctx, closure, descriptor.Descriptor, &manifest); err != nil {
			return err
		}
		if manifest.SchemaVersion != 2 || manifest.MediaType != MediaOCIManifest || manifest.ArtifactType != "" ||
			manifest.Subject != nil || !maps.Equal(manifest.Annotations, childAnnotations) || len(manifest.Layers) != 1 ||
			manifest.Config.MediaType != MediaImageConfig || manifest.Config.ArtifactType != "" || len(manifest.Config.Annotations) != 0 {
			return e.New(e.CodeVerifyFailed, "executable child must have standard image media and exact annotations")
		}
		var config executableImageConfig
		if err := decodeExecutableBlob(ctx, closure, manifest.Config, &config); err != nil {
			return err
		}
		if config.OS != child.Record.OS || config.Architecture != child.Record.Arch ||
			config.RootFS.Type != "layers" || len(config.RootFS.DiffIDs) != 1 || !isDigest(config.RootFS.DiffIDs[0]) {
			return e.New(e.CodeVerifyFailed, "executable image config differs from its platform or rootfs")
		}
		layer := manifest.Layers[0]
		if layer.MediaType != MediaImageLayerGzip || layer.ArtifactType != "" ||
			!maps.Equal(layer.Annotations, map[string]string{ociIdentityPrefix + "title": "bundle.tar.gz"}) {
			return e.New(e.CodeVerifyFailed, "executable image requires one standard titled gzip layer")
		}
		file, _, err := closure.open(ctx, layer, maxDeliveryFileBytes)
		if err != nil {
			return err
		}
		// Check the finite file set before diffID traversal so the stronger bound
		// from the semantic record applies to decompression first.
		if err := walkBinaryLayer(ctx, file, child.Record, "", func(_ BinaryEntry, reader io.Reader) error {
			_, err := io.Copy(io.Discard, reader)
			return err
		}); err != nil {
			return classifyContext(ctx, e.Wrap(e.CodeVerifyFailed, err, "checking executable image files"))
		}
		if err := verifyImageLayerFrom(ctx, layer, config.RootFS.DiffIDs[0], closure.open); err != nil {
			return err
		}
		for _, digest := range []string{descriptor.Digest, manifest.Config.Digest, layer.Digest} {
			visited[digest] = true
		}
	}
	if len(visited) != len(closure.blobs) {
		return e.New(e.CodeVerifyFailed, "executable index closure contains unreachable blobs")
	}
	return deliveryContext(ctx)
}

func decodeExecutableBlob(ctx context.Context, closure *imageIndexClosure, descriptor Descriptor, value any) error {
	file, _, err := closure.open(ctx, descriptor, 8<<20)
	if err != nil {
		return err
	}
	raw, err := file.ReadAllContext(ctx, 8<<20)
	if err != nil {
		return classifyContext(ctx, e.Wrap(e.CodeVerifyFailed, err, "reading executable metadata blob"))
	}
	if err := canonical.UnmarshalExact(raw, value); err != nil {
		return e.Wrap(e.CodeVerifyFailed, err, "decoding executable metadata")
	}
	return nil
}
