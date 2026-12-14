// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package delivery

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"reflect"

	"github.com/dsx-ai-factory/nvkr/internal/bundlearchive"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/derivedoutput"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/heldfile"
)

const (
	MediaBundle        = "application/vnd.nvkr.bundle.v1"
	MediaBundleLayer   = "application/vnd.nvkr.bundle.layer.v1.tar+gzip"
	outputFormatBundle = "bundle-oci"
)

func validateBundleManifestDocument(raw []byte) error {
	if err := validateImageSchemaNames(raw, reflect.TypeFor[ociManifest]()); err != nil {
		return err
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var manifest ociManifest
	if err := decoder.Decode(&manifest); err != nil {
		return e.Wrap(e.CodeVerifyFailed, err, "decoding bundle OCI manifest")
	}
	return nil
}

// BuildBundleArtifact preserves an observed gzip tar archive as one OCI artifact
// layer. The archive is validated and held before output work; expectedDigest
// must identify its exact bytes. This format is neither a native Helm chart nor
// a runnable image, and validation makes no deployment compatibility claim.
func BuildBundleArtifact(ctx context.Context, out, name, archivePath, expectedDigest string) (Result, error) {
	return BuildBundleArtifactWithRepresentation(ctx, out, name, archivePath, expectedDigest, "")
}

// BuildBundleArtifactWithRepresentation selects the wrapper before artifact I/O.
func BuildBundleArtifactWithRepresentation(ctx context.Context, out, name, archivePath, expectedDigest string, representation OCIRepresentation) (Result, error) {
	return buildBundleArtifact(ctx, out, name, archivePath, expectedDigest, representation, false)
}

// BuildInventoryArtifactWithRepresentation binds the preserved inventory file's
// digest into its manifest so JSON-only metadata can verify the producer subject.
// The binding is derived from the held archive, never supplied by the caller.
func BuildInventoryArtifactWithRepresentation(ctx context.Context, out, name, archivePath, expectedDigest string, representation OCIRepresentation) (Result, error) {
	return buildBundleArtifact(ctx, out, name, archivePath, expectedDigest, representation, true)
}

func buildBundleArtifact(ctx context.Context, out, name, archivePath, expectedDigest string, representation OCIRepresentation, inventory bool) (Result, error) {
	if err := deliveryContext(ctx); err != nil {
		return Result{}, err
	}
	if err := admitOCIRepresentation(representation); err != nil {
		return Result{}, err
	}
	if !outputNamePattern.MatchString(name) || !isDigest(expectedDigest) {
		return Result{}, e.New(e.CodeVerifyFailed, "bundle requires a canonical name and exact archive digest")
	}
	maxBytes := int64(bundlearchive.MaxArchiveBytes)
	if inventory {
		maxBytes = maxDerivedInventoryArchiveBytes
	}
	held, err := heldfile.OpenContext(ctx, archivePath, heldfile.Options{Label: "bundle archive", MaxBytes: maxBytes, ExpectedDigest: expectedDigest})
	if err != nil {
		return Result{}, classifyContext(ctx, e.Wrap(e.CodeVerifyFailed, err, "capturing bundle archive"))
	}
	defer func() { _ = held.Close() }()
	if _, err := bundlearchive.Inspect(ctx, io.NewSectionReader(held, 0, held.Size())); err != nil {
		return Result{}, err
	}
	var annotations map[string]string
	if inventory {
		digest, err := inventoryArchiveFileDigest(ctx, held)
		if err != nil {
			return Result{}, err
		}
		annotations = map[string]string{inventoryFileDigestAnnotation: digest}
	}
	stage, commit, cleanup, err := stageLayout(out)
	if err != nil {
		return Result{}, err
	}
	defer cleanup()
	writer := layoutWriter{root: stage, plain: true, compatible: representation == OCINVKRCompatibleV1}
	descriptor, _, err := writer.addHeldObject(ctx, ObjectInput{Name: name, Kind: outputFormatBundle,
		ArtifactType: MediaBundle, LayerMediaType: MediaBundleLayer, SemanticDigest: held.Digest(), BlobDigest: held.Digest(), annotations: annotations}, held)
	if err != nil {
		return Result{}, err
	}
	index := ociIndex{SchemaVersion: 2, MediaType: MediaOCIIndex, ArtifactType: MediaBundle, Manifests: []Descriptor{descriptor}}
	if writer.compatible {
		index.ArtifactType = ""
		index.Annotations = artifactAnnotations(MediaBundle, nil)
	}
	rootDigest, err := writer.writeIndex(index)
	if err != nil {
		return Result{}, err
	}
	if _, err := PayloadDescriptor(ctx, stage); err != nil {
		return Result{}, err
	}
	if err := deliveryContext(ctx); err != nil {
		return Result{}, err
	}
	if err := commit(); err != nil {
		return Result{}, err
	}
	return Result{LayoutPath: out, RootDigest: rootDigest, SemanticDigest: held.Digest()}, nil
}

// inspectBundleMetadata checks the fixed wrapper and optional release binding
// without downloading or claiming to inspect its archive payload.
func inspectBundleMetadata(ctx context.Context, root string, manifest ociManifest, object *PublishedObject) error {
	if manifest.ArtifactType == MediaAICRArtifact {
		if manifest.SchemaVersion != 2 || manifest.MediaType != MediaOCIManifest || manifest.Subject != nil ||
			manifest.Config.MediaType != MediaEmptyConfig || manifest.Config.Digest != digestBytes([]byte("{}")) || manifest.Config.Size != 2 ||
			len(manifest.Layers) != 1 || manifest.Layers[0].MediaType != MediaImageLayerGzip || !isDigest(manifest.Layers[0].Digest) || manifest.Layers[0].Size <= 0 || manifest.Layers[0].Size > bundlearchive.MaxArchiveBytes {
			return e.New(e.CodeVerifyFailed, "imported bundle has an invalid OCI wrapper")
		}
	} else {
		if manifest.SchemaVersion != 2 || manifest.MediaType != MediaOCIManifest || manifest.artifactType() != MediaBundle ||
			!manifest.plainConfig() || manifest.Subject != nil || len(manifest.Layers) != 1 ||
			manifest.Layers[0].MediaType != MediaBundleLayer || !isDigest(manifest.Layers[0].Digest) ||
			manifest.Layers[0].Size <= 0 || manifest.Layers[0].Size > bundlearchive.MaxArchiveBytes {
			return e.New(e.CodeVerifyFailed, "bundle has an invalid OCI wrapper")
		}
	}
	config, err := readBlob(ctx, root, manifest.Config, 2)
	if err != nil {
		return err
	}
	if string(config) != "{}" {
		return e.New(e.CodeVerifyFailed, "bundle OCI config must be empty")
	}
	if object != nil && (object.Kind != outputFormatBundle || object.ArtifactType != manifest.artifactType() ||
		object.BlobDigest != manifest.Layers[0].Digest || object.SemanticDigest != manifest.Layers[0].Digest ||
		object.Output == nil || object.Output.Format != outputFormatBundle || object.Output.TransportPath != "") {
		return e.New(e.CodeVerifyFailed, "bundle differs from its release binding")
	}
	return nil
}

func inspectBundlePayload(ctx context.Context, root string, manifest ociManifest) error {
	if err := inspectBundleMetadata(ctx, root, manifest, nil); err != nil {
		return err
	}
	held, err := holdBlob(ctx, root, manifest.Layers[0], bundlearchive.MaxArchiveBytes)
	if err != nil {
		return err
	}
	defer func() { _ = held.Close() }()
	return inspectBundleHeldPayload(ctx, manifest, held)
}

func inspectBundleHeldPayload(ctx context.Context, manifest ociManifest, held *heldfile.File) error {
	if subject, present := manifest.Annotations[inventoryFileDigestAnnotation]; present {
		digest, err := inventoryArchiveFileDigest(ctx, held)
		if err != nil {
			return err
		}
		if digest != subject {
			return e.New(e.CodeVerifyFailed, "inventory manifest subject differs from the preserved file")
		}
	}
	_, err := bundlearchive.Inspect(ctx, io.NewSectionReader(held, 0, held.Size()))
	return err
}

func inventoryArchiveFileDigest(ctx context.Context, held *heldfile.File) (string, error) {
	raw, err := held.ReadAllContext(ctx, maxDerivedInventoryArchiveBytes)
	if err != nil {
		return "", classifyContext(ctx, e.Wrap(e.CodeVerifyFailed, err, "reading inventory archive"))
	}
	document, err := derivedoutput.ReadInventoryArchive(ctx, raw)
	if err != nil {
		return "", err
	}
	return digestBytes(document), nil
}

func pullBundleOutput(ctx context.Context, reference, out, metadataRoot, workspace string, object PublishedObject, options RegistryOptions) (PulledFile, error) {
	manifest, err := flatManifest(ctx, metadataRoot, object)
	if err != nil {
		return PulledFile{}, err
	}
	if err := inspectBundleMetadata(ctx, metadataRoot, manifest, &object); err != nil {
		return PulledFile{}, err
	}
	layer := manifest.Layers[0]
	file, err := fetchPullLayer(ctx, reference, layer, workspace, options)
	if err != nil {
		return PulledFile{}, err
	}
	defer func() { _ = file.Close() }()
	held, err := heldfile.FromReaderContext(ctx, io.NewSectionReader(file, 0, layer.Size), heldfile.Options{
		Label: "downloaded bundle", ExpectedDigest: layer.Digest, MaxBytes: bundlearchive.MaxArchiveBytes,
	})
	if err != nil {
		return PulledFile{}, classifyContext(ctx, e.Wrap(e.CodeVerifyFailed, err, "capturing downloaded bundle"))
	}
	defer func() { _ = held.Close() }()
	if held.Size() != layer.Size {
		return PulledFile{}, e.New(e.CodeVerifyFailed, "downloaded bundle differs from its exact size")
	}
	if err := inspectBundleHeldPayload(ctx, manifest, held); err != nil {
		return PulledFile{}, err
	}
	err = publishPullDirectory(ctx, out, func(stage *os.File) error {
		return writeImageIndexFile(ctx, stage, object.Name+".tar.gz", func(destination io.Writer) error {
			_, err := held.WriteToContext(ctx, destination)
			return classifyContext(ctx, err)
		})
	})
	if err != nil {
		return PulledFile{}, err
	}
	return PulledFile{Path: object.Name + ".tar.gz", SHA256: layer.Digest, Size: layer.Size}, nil
}
