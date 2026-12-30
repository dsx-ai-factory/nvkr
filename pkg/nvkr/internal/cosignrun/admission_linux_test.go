// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build linux

package cosignrun

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestPinnedAdmission(t *testing.T) {
	fixture := filepath.Join(t.TempDir(), "cosign")
	if err := os.WriteFile(fixture, []byte("synthetic executable bytes"), 0o700); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(t.TempDir(), "missing-cosign")
	for _, tc := range []struct {
		name, binary, digest string
		executable           bool
		code                 e.Code
	}{
		{name: "run unpinned", binary: missing, code: e.CodeUnpinnedInput},
		{name: "run malformed pin", binary: missing, digest: "sha256:bad", code: e.CodeUnpinnedInput},
		{name: "run missing binary", binary: missing, digest: "sha256:" + strings.Repeat("a", 64), code: e.CodeEngineCapability},
		{name: "executable unpinned", binary: fixture, executable: true, code: e.CodeUnpinnedInput},
		{name: "executable missing binary", binary: missing, executable: true, code: e.CodeEngineCapability},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.executable {
				held, cleanup, err := Executable(t.Context(), tc.binary, tc.digest)
				if cleanup == nil {
					t.Fatal("missing cleanup on admission failure")
				}
				defer cleanup()
				requireCode(t, err, tc.code)
				if held != nil {
					t.Fatal("failed admission returned executable authority")
				}
			} else {
				err := RunPinned(t.Context(), tc.binary, tc.digest, nil, nil, io.Discard, io.Discard)
				requireCode(t, err, tc.code)
			}
		})
	}
}
