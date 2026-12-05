// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build nvkrbootmock

package pipeline

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

// MockPackerArtifact holds an existing file as a disk producer's collected
// artifact. Only the test-only nvkrbootmock binary contains it; it stands in
// for a KVM Packer build so selective boot can be exercised locally.
func MockPackerArtifact(path string) (*PackerArtifact, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, e.Wrap(e.CodeVerifyFailed, err, "opening mock disk artifact")
	}
	hash := sha256.New()
	size, err := io.Copy(hash, file)
	if err == nil {
		_, err = file.Seek(0, io.SeekStart)
	}
	if err != nil {
		_ = file.Close()
		return nil, e.Wrap(e.CodeVerifyFailed, err, "hashing mock disk artifact")
	}
	return &PackerArtifact{file: file, digest: "sha256:" + hex.EncodeToString(hash.Sum(nil)), size: size}, nil
}
