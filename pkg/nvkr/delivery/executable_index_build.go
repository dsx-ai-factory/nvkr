// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package delivery

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"time"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/heldfile"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/target"
)

type executableImageConfig struct {
	OS           string           `json:"os"`
	Architecture string           `json:"architecture"`
	RootFS       executableRootFS `json:"rootfs"`
}

type executableRootFS struct {
	Type    string   `json:"type"`
	DiffIDs []string `json:"diff_ids"`
}

func buildExecutableChild(ctx context.Context, closure *imageIndexClosure, identity ExecutableIndexIdentity, epoch int64, input ExecutableIndexChildInput) (ExecutableIndexChildRecord, runnableDescriptor, error) {
	child := ExecutableIndexChildRecord{Platform: input.Platform, Executables: input.Executables, Record: BinaryBundle{
		SchemaVersion: BinaryBundleSchemaVersion, OS: "linux", Arch: target.Arch(input.Platform), Purpose: identity.Purpose,
	}}
	captures := make([]capturedBinary, 0, len(input.Files))
	defer func() {
		for _, capture := range captures {
			_ = capture.file.Close()
		}
	}()
	var total int64
	for _, inputFile := range input.Files {
		file, err := heldfile.OpenContext(ctx, inputFile.Path, heldfile.Options{Label: "executable-index:" + inputFile.Name, MaxBytes: maxDeliveryFileBytes - total})
		if err != nil {
			return child, runnableDescriptor{}, classifyContext(ctx, e.Wrap(e.CodeVerifyFailed, err, "capturing executable index file"))
		}
		total += file.Size()
		captures = append(captures, capturedBinary{input: inputFile, file: file})
		child.Record.Entries = append(child.Record.Entries, BinaryEntry{Name: inputFile.Name, InstallPath: inputFile.InstallPath,
			Mode: inputFile.Mode, SHA256: file.Digest(), Size: file.Size()})
	}
	layerFile, diffID, err := buildExecutableLayer(ctx, captures, epoch)
	if err != nil {
		return child, runnableDescriptor{}, err
	}
	layer, err := addExecutableBlob(closure, layerFile, MediaImageLayerGzip)
	if err != nil {
		return child, runnableDescriptor{}, err
	}
	layer.Annotations = map[string]string{ociIdentityPrefix + "title": "bundle.tar.gz"}
	configFile, err := holdExecutableJSON(ctx, executableImageConfig{OS: "linux", Architecture: child.Record.Arch,
		RootFS: executableRootFS{Type: "layers", DiffIDs: []string{diffID}}})
	if err != nil {
		return child, runnableDescriptor{}, err
	}
	config, err := addExecutableBlob(closure, configFile, MediaImageConfig)
	if err != nil {
		return child, runnableDescriptor{}, err
	}
	annotations, _ := identity.annotations()
	if len(child.Executables) == 1 {
		annotations[executablePathAnnotation] = "/" + child.Executables[0]
	}
	manifestFile, err := holdExecutableJSON(ctx, ociManifest{SchemaVersion: 2, MediaType: MediaOCIManifest,
		Config: config, Layers: []Descriptor{layer}, Annotations: annotations})
	if err != nil {
		return child, runnableDescriptor{}, err
	}
	manifest, err := addExecutableBlob(closure, manifestFile, MediaOCIManifest)
	if err != nil {
		return child, runnableDescriptor{}, err
	}
	child.ManifestDigest, child.Size = manifest.Digest, manifest.Size
	semantic, err := child.Record.Digest()
	if err != nil {
		return child, runnableDescriptor{}, err
	}
	manifest.Annotations = map[string]string{"dev.nvkr.semantic.digest": semantic, executableTypeAnnotation: "binary"}
	if len(child.Executables) == 1 {
		manifest.Annotations[executablePathAnnotation] = "/" + child.Executables[0]
	}
	return child, runnableDescriptor{Descriptor: manifest, Platform: &runnablePlatform{OS: "linux", Architecture: child.Record.Arch}}, nil
}

func holdExecutableJSON(ctx context.Context, value any) (*heldfile.File, error) {
	raw, err := canonical.Marshal(value)
	if err != nil {
		return nil, e.Wrap(e.CodeVerifyFailed, err, "encoding executable index metadata")
	}
	file, err := heldfile.FromBytesContext(ctx, raw, heldfile.Options{Label: "executable-index-metadata", MaxBytes: 8 << 20})
	if err != nil {
		return nil, classifyContext(ctx, e.Wrap(e.CodeVerifyFailed, err, "holding executable index metadata"))
	}
	return file, nil
}

// Takes ownership of file on both success and failure.
func addExecutableBlob(closure *imageIndexClosure, file *heldfile.File, media string) (Descriptor, error) {
	descriptor := Descriptor{MediaType: media, Digest: file.Digest(), Size: file.Size()}
	if previous := closure.blobs[descriptor.Digest]; previous != nil {
		_ = file.Close()
		if previous.Size() != descriptor.Size {
			return Descriptor{}, e.New(e.CodeVerifyFailed, "executable index has conflicting blob sizes")
		}
		return descriptor, nil
	}
	if len(closure.blobs) >= maxDeliveryObjects*8 || descriptor.Size > maxDeliveryFileBytes-closure.bytes {
		_ = file.Close()
		return Descriptor{}, e.New(e.CodeVerifyFailed, "executable index closure exceeds bounds")
	}
	closure.blobs[descriptor.Digest] = file
	closure.bytes += descriptor.Size
	return descriptor, nil
}

func buildExecutableLayer(ctx context.Context, captures []capturedBinary, epoch int64) (*heldfile.File, string, error) {
	if err := deliveryContext(ctx); err != nil {
		return nil, "", err
	}
	output, err := heldfile.NewOutput("executable-index-layer", maxDeliveryFileBytes)
	if err != nil {
		return nil, "", e.Wrap(e.CodeInternal, err, "creating held executable layer")
	}
	defer func() { _ = output.Close() }()
	compressed := &executableLayerWriter{writer: output.OSFile(), remaining: maxDeliveryFileBytes}
	gz, err := gzip.NewWriterLevel(compressed, gzip.BestCompression)
	if err != nil {
		return nil, "", e.Wrap(e.CodeInternal, err, "creating executable layer compressor")
	}
	gz.OS = 255
	defer func() { _ = gz.Close() }()
	diff := sha256.New()
	tw := tar.NewWriter(io.MultiWriter(gz, diff))
	defer func() { _ = tw.Close() }()
	for _, capture := range captures {
		if err := deliveryContext(ctx); err != nil {
			return nil, "", err
		}
		header := &tar.Header{Name: capture.input.Name, Mode: int64(capture.input.Mode), Size: capture.file.Size(),
			ModTime: time.Unix(epoch, 0).UTC(), Typeflag: tar.TypeReg, Format: tar.FormatPAX}
		if err := tw.WriteHeader(header); err != nil {
			return nil, "", e.Wrap(e.CodeVerifyFailed, err, "writing executable layer header")
		}
		if _, err := capture.file.WriteToContext(ctx, tw); err != nil {
			return nil, "", classifyContext(ctx, e.Wrap(e.CodeVerifyFailed, err, "writing executable layer file"))
		}
	}
	if err := tw.Close(); err != nil {
		return nil, "", e.Wrap(e.CodeVerifyFailed, err, "closing executable tar layer")
	}
	if err := gz.Close(); err != nil {
		return nil, "", e.Wrap(e.CodeVerifyFailed, err, "closing executable gzip layer")
	}
	file, err := output.SealContext(ctx)
	if err != nil {
		return nil, "", classifyContext(ctx, e.Wrap(e.CodeVerifyFailed, err, "sealing executable layer"))
	}
	return file, "sha256:" + hex.EncodeToString(diff.Sum(nil)), nil
}

type executableLayerWriter struct {
	writer    io.Writer
	remaining int64
}

func (writer *executableLayerWriter) Write(raw []byte) (int, error) {
	if int64(len(raw)) > writer.remaining {
		return 0, e.New(e.CodeVerifyFailed, "compressed executable layer exceeds byte bound")
	}
	n, err := writer.writer.Write(raw)
	writer.remaining -= int64(n)
	return n, err
}
