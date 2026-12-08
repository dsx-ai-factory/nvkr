// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build !linux

package cosignrun

import (
	"io"
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestRunPinnedUnsupportedPlatform(t *testing.T) {
	for _, digest := range []string{"", "sha256:" + strings.Repeat("a", 64)} {
		t.Run(digest, func(t *testing.T) {
			err := RunPinned(t.Context(), "missing-cosign", digest, nil, nil, io.Discard, io.Discard)
			requireCode(t, err, e.CodeEngineCapability)
			if got, want := err.Error(), "[NVKR-E-ENGINE-CAPABILITY] qualified OCI cosign execution requires Linux anonymous descriptor execution: anonymous held files are unsupported on this platform"; got != want {
				t.Fatalf("error = %q, want %q", got, want)
			}
		})
	}
}
