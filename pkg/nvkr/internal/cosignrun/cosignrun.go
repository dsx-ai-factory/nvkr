// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package cosignrun is the only home of the pinned cosign subprocess seam shared
// by sign and the release-export signer. It is importable only inside pkg/nvkr.
package cosignrun

import (
	"context"
	"debug/elf"
	"io"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/heldfile"
)

// MaxExecutableBytes bounds the pinned cosign executable snapshot.
const MaxExecutableBytes int64 = 256 << 20

// Executable captures the exact pinned static ELF bytes as an anonymous,
// read-only executable capability. The caller must invoke the returned cleanup.
func Executable(ctx context.Context, binary, want string) (*heldfile.File, func(), error) {
	if err := contextError(ctx); err != nil {
		return nil, func() {}, err
	}
	resolved, err := exec.LookPath(binary)
	if err != nil {
		return nil, func() {}, e.Wrap(e.CodeEngineCapability, err,
			"resolving pinned cosign executable %q", binary)
	}
	target, err := filepath.EvalSymlinks(resolved)
	if err != nil {
		return nil, func() {}, e.Wrap(e.CodeEngineCapability, err,
			"resolving pinned cosign executable target %q", resolved)
	}
	held, err := heldfile.OpenContext(ctx, target, heldfile.Options{
		Label: "cosign-executable", Executable: true, MaxBytes: MaxExecutableBytes,
	})
	if err != nil {
		if ctxErr := contextError(ctx); ctxErr != nil {
			return nil, func() {}, ctxErr
		}
		return nil, func() {}, e.Wrap(e.CodeEngineCapability, err,
			"holding pinned cosign executable %q", target)
	}
	if held.Digest() != want {
		_ = held.Close()
		return nil, func() {}, e.New(e.CodeUnpinnedInput,
			"cosign executable digest %s does not match pinned %s", held.Digest(), want)
	}
	if err := RequireStaticELFCosign(held); err != nil {
		_ = held.Close()
		return nil, func() {}, err
	}
	cleanup := func() { _ = held.Close() }
	return held, cleanup, nil
}

// RequireStaticELFCosign rejects filesystem-selected ELF interpreters and dynamic
// libraries, which would allow runtime bytes outside the pinned executable.
func RequireStaticELFCosign(held *heldfile.File) error {
	parsed, err := elf.NewFile(held)
	if err != nil {
		return e.Wrap(e.CodeEngineCapability, err,
			"qualified cosign executable is not a supported static ELF binary")
	}
	defer func() { _ = parsed.Close() }()
	for _, program := range parsed.Progs {
		if program.Type == elf.PT_INTERP {
			return e.New(e.CodeEngineCapability,
				"qualified cosign executable has a filesystem-selected dynamic loader; use a static cosign binary")
		}
	}
	libraries, err := parsed.ImportedLibraries()
	if err != nil {
		return e.Wrap(e.CodeEngineCapability, err,
			"inspecting qualified cosign runtime closure")
	}
	if len(libraries) != 0 {
		return e.New(e.CodeEngineCapability,
			"qualified cosign executable has dynamic library dependencies %q; use a static cosign binary",
			strings.Join(libraries, ", "))
	}
	return nil
}

// RunPinned admits and runs the exact pinned cosign capability on Linux, failing
// closed on other platforms before resolving the configured executable.
func RunPinned(ctx context.Context, binary, digest string, args, environment []string, stdout, stderr io.Writer) error {
	if err := heldfile.RequireExecutableSupport(); err != nil {
		return e.Wrap(e.CodeEngineCapability, err,
			"qualified OCI cosign execution requires Linux anonymous descriptor execution")
	}
	if !canonical.IsDigest(digest) {
		return e.New(e.CodeUnpinnedInput,
			"qualified OCI cosign execution refuses an ambient unpinned executable; configure its exact sha256 digest")
	}
	executable, cleanup, err := Executable(ctx, binary, digest)
	if err != nil {
		return err
	}
	defer cleanup()
	return heldfile.RunContext(ctx, executable, args, heldfile.RunOptions{
		Stdout: stdout, Stderr: stderr, Env: environment,
	})
}

func contextError(ctx context.Context) error {
	if ctx == nil {
		return e.New(e.CodeUsage, "qualified signing requires a context")
	}
	if err := ctx.Err(); err != nil {
		return e.Wrap(e.CodeTimeout, err, "qualified signing canceled")
	}
	return nil
}
