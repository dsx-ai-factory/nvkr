// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/heldfile"
)

const maxGuestSBOMBytes int64 = 32 << 20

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
	copyErr := runtime.Run(ctx, nil, &packerContainerLimitWriter{writer: file, remaining: maxGuestSBOMBytes + (1 << 20)}, diagnostic, "cp", container+":"+source, "-")
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return nil, e.Wrap(e.CodeVerifyFailed, err, "rewinding guest inventory transport")
	}
	reader := tar.NewReader(file)
	header, err := reader.Next()
	if copyErr != nil {
		reason := "copy failed"
		if header != nil && header.Size > maxGuestSBOMBytes {
			reason = "report exceeds byte cap"
		}
		cause := runtimeCommandError(ctx, copyErr, diagnostic.buffer.String(), e.CodeVerifyFailed, "collecting final guest inventory")
		return nil, guestReportTransportError(reason, cause, header)
	}
	if err == io.EOF {
		return nil, guestReportTransportError("report count is zero; want one", nil, header)
	}
	if err != nil {
		return nil, guestReportTransportError("tar header read failed", err, header)
	}
	if header.Typeflag != tar.TypeReg {
		return nil, guestReportTransportError("entry type is not a regular file", nil, header)
	}
	if header.Name != path.Base(source) {
		return nil, guestReportTransportError("entry name differs from declared report", nil, header)
	}
	if header.Size == 0 {
		return nil, guestReportTransportError("report is empty", nil, header)
	}
	if header.Size > maxGuestSBOMBytes {
		return nil, guestReportTransportError("report exceeds byte cap", nil, header)
	}
	report, err := heldfile.FromReaderContext(ctx, reader, heldfile.Options{Label: "producer-guest-sbom", MaxBytes: maxGuestSBOMBytes})
	if err != nil {
		return nil, guestReportTransportError("tar report read failed", err, header)
	}
	next, err := reader.Next()
	if err == nil {
		return nil, errors.Join(guestReportTransportError("report count exceeds one", nil, next), report.Close())
	}
	if err != io.EOF {
		return nil, errors.Join(guestReportTransportError("tar trailing header read failed", err, next), report.Close())
	}
	// archive/tar stops at the end markers. Docker may append zero padding,
	// but no additional payload may hide beyond those markers.
	var padding [4096]byte
	for {
		if err := ctx.Err(); err != nil {
			return nil, errors.Join(guestReportTransportError("tar padding read canceled", e.Wrap(e.CodeTimeout, err, "guest inventory transport canceled"), nil), report.Close())
		}
		n, err := file.Read(padding[:])
		for _, b := range padding[:n] {
			if b != 0 {
				return nil, errors.Join(guestReportTransportError("nonzero bytes after tar end", nil, nil), report.Close())
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, errors.Join(guestReportTransportError("tar padding read failed", err, nil), report.Close())
		}
	}
	return report, nil
}

// The returned coded error is logged by the caller. Quote and bound the header
// name so an untrusted report cannot inject log lines or flood diagnostics.
func guestReportTransportError(reason string, cause error, header *tar.Header) error {
	summary := fmt.Sprintf("header=unavailable cap=%d", maxGuestSBOMBytes)
	if header != nil {
		name := header.Name
		truncated := len(name) > 128
		if truncated {
			name = name[:128]
		}
		summary = fmt.Sprintf("name=%q nameTruncated=%t type=0x%02x size=%d cap=%d", name, truncated, header.Typeflag, header.Size, maxGuestSBOMBytes)
	}
	if cause != nil {
		code := e.CodeVerifyFailed
		var coded *e.Error
		if errors.As(cause, &coded) && coded.Code == e.CodeTimeout {
			code = e.CodeTimeout
		}
		return e.Wrap(code, cause, "guest inventory transport: %s (%s)", reason, summary)
	}
	return e.New(e.CodeVerifyFailed, "guest inventory transport: %s (%s)", reason, summary)
}
