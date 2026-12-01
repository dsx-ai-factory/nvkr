// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

import (
	"archive/tar"
	"context"
	"errors"
	"io"
	"os"
	"path"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/heldfile"
)

const maxGuestSBOMBytes int64 = 16 << 20

// GuestSBOMContext returns the report collected from this exact Packer attempt.
// It is guest-reported inventory before shutdown, never independent inspection.
func (artifact *PackerArtifact) GuestSBOMContext(ctx context.Context) ([]byte, string, error) {
	if err := requireRunContext(ctx, "guest inventory observation"); err != nil {
		return nil, "", err
	}
	if artifact == nil {
		return nil, "", e.New(e.CodeGateUnmet, "guest inventory has no original disk owner")
	}
	if err := lockDiskInspection(ctx, &artifact.mu); err != nil {
		return nil, "", err
	}
	defer artifact.mu.Unlock()
	if artifact.file == nil || artifact.guestSBOM == nil || !canonical.IsDigest(artifact.guestScanner) {
		return nil, "", e.New(e.CodeGateUnmet, "disk has no open producer-owned guest inventory")
	}
	raw, err := artifact.guestSBOM.ReadAllContext(ctx, maxGuestSBOMBytes)
	if err != nil {
		return nil, "", e.Wrap(e.CodeVerifyFailed, err, "reading held guest inventory")
	}
	if err := artifact.guestSBOM.AssertUnchangedContext(ctx); err != nil {
		return nil, "", e.Wrap(e.CodeVerifyFailed, err, "rechecking held guest inventory")
	}
	return raw, artifact.guestScanner, nil
}

func collectPackerGuestSBOM(ctx context.Context, runtime packerContainerRuntime, container, source, root string) (*heldfile.File, error) {
	file, err := os.CreateTemp(root, "guest-sbom-transport-")
	if err != nil {
		return nil, e.Wrap(e.CodeVerifyFailed, err, "creating guest inventory transport")
	}
	defer file.Close()
	if err := os.Remove(file.Name()); err != nil {
		return nil, e.Wrap(e.CodeVerifyFailed, err, "unlinking guest inventory transport")
	}
	diagnostic := newPackerValidationOutput(nil)
	if err := runtime.Run(ctx, nil, &packerContainerLimitWriter{writer: file, remaining: maxGuestSBOMBytes + (1 << 20)}, diagnostic, "cp", container+":"+source, "-"); err != nil {
		return nil, runtimeCommandError(ctx, err, diagnostic.buffer.String(), e.CodeVerifyFailed, "collecting final guest inventory")
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return nil, e.Wrap(e.CodeVerifyFailed, err, "rewinding guest inventory transport")
	}
	reader := tar.NewReader(file)
	header, err := reader.Next()
	if err != nil || header.Typeflag != tar.TypeReg || header.Name != path.Base(source) || header.Size <= 0 || header.Size > maxGuestSBOMBytes {
		return nil, e.New(e.CodeVerifyFailed, "guest inventory transport must contain its one declared regular report")
	}
	report, err := heldfile.FromReaderContext(ctx, reader, heldfile.Options{Label: "producer-guest-sbom", MaxBytes: maxGuestSBOMBytes})
	if err != nil {
		return nil, e.Wrap(e.CodeVerifyFailed, err, "holding final guest inventory")
	}
	if _, err := reader.Next(); err != io.EOF {
		return nil, errors.Join(e.New(e.CodeVerifyFailed, "guest inventory transport has extra members"), report.Close())
	}
	return report, nil
}
