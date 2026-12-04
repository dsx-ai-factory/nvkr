// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

// A generation that writes the private key and then fails leaves no private key.
func TestGenerateKeyPairRemovesThePrivateKeyOnFailure(t *testing.T) {
	work := t.TempDir()
	if err := os.Mkdir(filepath.Join(work, "logs"), 0o755); err != nil {
		t.Fatal(err)
	}
	// The fake cosign writes only the private half, so reading the public key fails.
	cosign := filepath.Join(t.TempDir(), "cosign")
	if err := os.WriteFile(cosign, []byte("#!/bin/sh\n: > \"$3.key\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, _, err := generateKeyPair(t.Context(), work, cosign, "signer", "local"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("generation without a public key returned %v", err)
	}
	if _, err := os.Stat(filepath.Join(work, "signer", "local.key")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("private key remains after failed generation: %v", err)
	}
}
