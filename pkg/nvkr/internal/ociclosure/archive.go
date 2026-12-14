// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ociclosure

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"path"
	"strings"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/types"
)

// RuntimeArchive identifies a single native image in a bounded OCI archive.
// These are verified descriptions, never production or execution receipts.
type RuntimeArchive struct{ Manifest, Config string }

// MaxRuntimeArchiveBytes bounds encoded runtime archives, individual decoded
// members, and their decoded total. Holders must use the same input bound.
const MaxRuntimeArchiveBytes int64 = 64 << 20

const maxRuntimeLayerBytes int64 = 256 << 20

const maxRuntimeMemberNameBytes = 256

func runtimeArchiveMemberName(name string) string {
	if len(name) > maxRuntimeMemberNameBytes {
		return fmt.Sprintf("%q (truncated)", name[:maxRuntimeMemberNameBytes])
	}
	return fmt.Sprintf("%q", name)
}

type runtimeArchiveImage struct {
	RuntimeArchive
	source   archiveSource
	manifest ManifestDocument
}

type archiveSource map[string][]byte

func (source archiveSource) ReadRegular(ctx context.Context, name string, limit int64) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	raw, exists := source[name]
	if !exists || int64(len(raw)) > limit {
		return nil, fmt.Errorf("missing or oversized OCI member %q", name)
	}
	return bytes.Clone(raw), nil
}

func (source archiveSource) BlobInventory(ctx context.Context) (map[string]int64, error) {
	result := map[string]int64{}
	for name, raw := range source {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !strings.HasPrefix(name, "blobs/sha256/") {
			continue
		}
		digest := "sha256:" + strings.TrimPrefix(name, "blobs/sha256/")
		if digestBytes(raw) != digest {
			return nil, e.New(e.CodeVerifyFailed, "OCI archive blob differs from its name")
		}
		result[digest] = int64(len(raw))
	}
	return result, nil
}

// InspectRuntimeArchive admits small execution runtimes: at most 64 MiB each for
// encoded input, each decoded member and total decoded members, and 256 MiB expanded per layer.
// It never extracts or executes layer entries.
// Complete descriptor closure uses the same verifier as ordinary OCI transport.
func InspectRuntimeArchive(ctx context.Context, input io.Reader, platform string) (RuntimeArchive, error) {
	image, err := inspectRuntimeArchive(ctx, input, platform)
	return image.RuntimeArchive, err
}

func inspectRuntimeArchive(ctx context.Context, input io.Reader, platform string) (runtimeArchiveImage, error) {
	var zero runtimeArchiveImage
	if ctx == nil {
		return zero, e.New(e.CodeUsage, "runtime archive requires a context")
	}
	if platform != "linux/amd64" && platform != "linux/arm64" {
		return zero, e.New(e.CodeEngineCapability, "unsupported runtime platform")
	}
	bounded := &io.LimitedReader{R: contextArchiveReader{ctx, input}, N: MaxRuntimeArchiveBytes + 1}
	checkRead := func(err error, operation string) error {
		if ctx.Err() != nil {
			return runtimeArchiveReadError(ctx, ctx.Err(), operation)
		}
		if bounded.N <= 0 {
			return e.New(e.CodeVerifyFailed, "runtime archive encoded size is at least %d bytes, exceeds %d-byte limit", MaxRuntimeArchiveBytes+1, MaxRuntimeArchiveBytes)
		}
		if err != nil {
			return runtimeArchiveReadError(ctx, err, operation)
		}
		return nil
	}
	reader := tar.NewReader(bounded)
	source := archiveSource{}
	seen := map[string]bool{}
	var decodedSize int64
	for {
		header, err := reader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return zero, checkRead(err, "reading runtime archive")
		}
		name := strings.TrimSuffix(strings.TrimPrefix(header.Name, "./"), "/")
		if name != path.Clean(name) || header.Size < 0 {
			return zero, e.New(e.CodeVerifyFailed, "unsafe runtime archive member %s", runtimeArchiveMemberName(name))
		}
		if seen[name] {
			return zero, e.New(e.CodeVerifyFailed, "repeated runtime archive member %s", runtimeArchiveMemberName(name))
		}
		if len(seen) >= 1024 {
			return zero, e.New(e.CodeVerifyFailed, "runtime archive member count %d exceeds 1024-member limit", len(seen)+1)
		}
		if header.Size > MaxRuntimeArchiveBytes {
			return zero, e.New(e.CodeVerifyFailed, "runtime archive member %s decoded size %d bytes exceeds %d-byte limit", runtimeArchiveMemberName(name), header.Size, MaxRuntimeArchiveBytes)
		}
		seen[name] = true
		if header.Typeflag == tar.TypeDir && header.Size == 0 && (name == "blobs" || name == "blobs/sha256") {
			continue
		}
		blob := strings.TrimPrefix(name, "blobs/sha256/")
		if header.Typeflag != tar.TypeReg || (name != "index.json" && name != "oci-layout" &&
			(!strings.HasPrefix(name, "blobs/sha256/") || validateSHA256("sha256:"+blob) != nil)) {
			return zero, e.New(e.CodeVerifyFailed, "unexpected runtime archive member")
		}
		// PAX sparse members can expand beyond their encoded bytes. Reserve the
		// logical size before allocating or retaining another member's payload.
		if header.Size > MaxRuntimeArchiveBytes-decodedSize {
			return zero, e.New(e.CodeVerifyFailed, "runtime archive decoded member total %d bytes exceeds %d-byte limit", decodedSize+header.Size, MaxRuntimeArchiveBytes)
		}
		decodedSize += header.Size
		raw, err := io.ReadAll(reader)
		if err := checkRead(err, "reading runtime archive member"); err != nil {
			return zero, err
		}
		source[name] = raw
	}
	// Consume and bound padding; nonzero trailing bytes cannot hide another archive.
	tail, err := io.ReadAll(bounded)
	if err := checkRead(err, "reading runtime archive padding"); err != nil {
		return zero, err
	}
	if len(bytes.Trim(tail, "\x00")) != 0 {
		return zero, e.New(e.CodeVerifyFailed, "nonzero trailing runtime archive data")
	}
	var index IndexDocument
	if err := DecodeJSON(source["index.json"], &index); err != nil || len(index.Manifests) != 1 || !types.MediaType(index.Manifests[0].MediaType).IsImage() {
		return zero, e.New(e.CodeVerifyFailed, "runtime archive requires exactly one native image")
	}
	manifestDigest := index.Manifests[0].Digest
	if err := VerifySource(ctx, source, manifestDigest); err != nil {
		return zero, err
	}
	var manifest ManifestDocument
	if err := DecodeJSON(source["blobs/sha256/"+strings.TrimPrefix(manifestDigest, "sha256:")], &manifest); err != nil {
		return zero, e.Wrap(e.CodeVerifyFailed, err, "decoding runtime manifest")
	}
	if manifest.Config.MediaType != string(types.OCIConfigJSON) && manifest.Config.MediaType != string(types.DockerConfigJSON) {
		return zero, e.New(e.CodeVerifyFailed, "runtime requires an image config descriptor")
	}
	var config v1.ConfigFile
	if err := DecodeJSON(source["blobs/sha256/"+strings.TrimPrefix(manifest.Config.Digest, "sha256:")], &config); err != nil {
		return zero, e.Wrap(e.CodeVerifyFailed, err, "decoding runtime config")
	}
	if config.OS+"/"+config.Architecture != platform || (config.Variant != "" && (config.Architecture != "arm64" || config.Variant != "v8")) || config.RootFS.Type != "layers" || len(config.RootFS.DiffIDs) != len(manifest.Layers) || len(manifest.Layers) == 0 {
		return zero, e.New(e.CodeVerifyFailed, "runtime config has a different platform or invalid layer identities")
	}
	for i, layer := range manifest.Layers {
		raw := source["blobs/sha256/"+strings.TrimPrefix(layer.Digest, "sha256:")]
		var payload io.Reader = bytes.NewReader(raw)
		var compressed *gzip.Reader
		switch types.MediaType(layer.MediaType) {
		case types.OCILayer, types.DockerLayer:
			compressed, err = gzip.NewReader(payload)
			if err != nil {
				return zero, e.Wrap(e.CodeVerifyFailed, err, "decoding runtime layer")
			}
			payload = compressed
		case types.OCIUncompressedLayer, types.DockerUncompressedLayer:
		default:
			return zero, e.New(e.CodeEngineCapability, "runtime layer compression is unsupported")
		}
		err = verifyRuntimeLayerIdentity(ctx, payload, config.RootFS.DiffIDs[i].String())
		if compressed != nil {
			_ = compressed.Close()
		}
		if err != nil {
			return zero, err
		}
	}
	return runtimeArchiveImage{RuntimeArchive: RuntimeArchive{Manifest: manifestDigest, Config: manifest.Config.Digest},
		source: source, manifest: manifest}, nil
}

func verifyRuntimeLayerIdentity(ctx context.Context, payload io.Reader, want string) error {
	hash := sha256.New()
	count, err := io.Copy(hash, io.LimitReader(contextArchiveReader{ctx, payload}, maxRuntimeLayerBytes+1))
	if err != nil {
		return runtimeArchiveReadError(ctx, err, "reading runtime layer")
	}
	if count > maxRuntimeLayerBytes {
		return e.New(e.CodeVerifyFailed, "runtime layer expanded size is at least %d bytes, exceeds %d-byte limit", count, maxRuntimeLayerBytes)
	}
	if fmt.Sprintf("sha256:%x", hash.Sum(nil)) != want {
		return e.New(e.CodeVerifyFailed, "runtime layer differs from its uncompressed identity")
	}
	return nil
}

func runtimeArchiveReadError(ctx context.Context, err error, operation string) error {
	if cause := ctx.Err(); cause != nil {
		return e.Wrap(e.CodeTimeout, cause, "%s", operation)
	}
	return e.Wrap(e.CodeVerifyFailed, err, "%s", operation)
}

type contextArchiveReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r contextArchiveReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(p)
}
