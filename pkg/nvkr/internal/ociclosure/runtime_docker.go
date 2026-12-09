// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ociclosure

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"strings"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/google/go-containerregistry/pkg/v1/tarball"
	"github.com/google/go-containerregistry/pkg/v1/types"
)

// DockerRuntimeArchive derives a Docker load transport only after authenticating
// the complete bounded OCI runtime and each layer's uncompressed identity.
// Config and layer bytes are preserved; the original OCI identity is returned
// separately. This transport grants no production or execution authority.
func DockerRuntimeArchive(ctx context.Context, input io.Reader, platform string) ([]byte, RuntimeArchive, error) {
	image, err := inspectRuntimeArchive(ctx, input, platform)
	if err != nil {
		return nil, RuntimeArchive{}, err
	}
	var output bytes.Buffer
	writer := tar.NewWriter(&output)
	write := func(name, digest string) error {
		if err := ctx.Err(); err != nil {
			return e.Wrap(e.CodeTimeout, err, "converting runtime archive canceled")
		}
		raw := image.source["blobs/sha256/"+strings.TrimPrefix(digest, "sha256:")]
		if err := writer.WriteHeader(&tar.Header{Name: name, Mode: 0600, Size: int64(len(raw)), Typeflag: tar.TypeReg}); err != nil {
			return err
		}
		_, err := writer.Write(raw)
		return err
	}
	configName := strings.TrimPrefix(image.Config, "sha256:") + ".json"
	manifest := tarball.Manifest{{Config: configName, RepoTags: []string{}}}
	if err := write(configName, image.Config); err != nil {
		return nil, RuntimeArchive{}, runtimeArchiveReadError(ctx, err, "writing runtime config")
	}
	seen := map[string]bool{}
	for _, layer := range image.manifest.Layers {
		extension := ".tar"
		if types.MediaType(layer.MediaType) == types.OCILayer || types.MediaType(layer.MediaType) == types.DockerLayer {
			extension += ".gz"
		}
		name := strings.TrimPrefix(layer.Digest, "sha256:") + extension
		manifest[0].Layers = append(manifest[0].Layers, name)
		if seen[name] {
			continue
		}
		seen[name] = true
		if err := write(name, layer.Digest); err != nil {
			return nil, RuntimeArchive{}, runtimeArchiveReadError(ctx, err, "writing runtime layer")
		}
	}
	raw, err := json.Marshal(manifest)
	if err == nil {
		err = writer.WriteHeader(&tar.Header{Name: "manifest.json", Mode: 0600, Size: int64(len(raw)), Typeflag: tar.TypeReg})
	}
	if err == nil {
		_, err = writer.Write(raw)
	}
	if err == nil {
		err = writer.Close()
	}
	if err != nil {
		return nil, RuntimeArchive{}, runtimeArchiveReadError(ctx, err, "writing runtime load archive")
	}
	if err := ctx.Err(); err != nil {
		return nil, RuntimeArchive{}, e.Wrap(e.CodeTimeout, err, "converting runtime archive canceled")
	}
	return output.Bytes(), image.RuntimeArchive, nil
}
