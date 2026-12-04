// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A generation that writes the private key and then fails leaves no private key.
func TestGenerateKeyPairRemovesThePrivateKeyOnFailure(t *testing.T) {
	work := t.TempDir()
	if err := os.Mkdir(filepath.Join(work, "logs"), 0o755); err != nil {
		t.Fatal(err)
	}
	// The fake cosign writes only the private half and then a marker, so the
	// public-key read fails after the private key exists.
	cosign := filepath.Join(t.TempDir(), "cosign")
	if err := os.WriteFile(cosign, []byte("#!/bin/sh\n: > \"$3.key\"\n: > \"$3.reached\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	_, _, err := generateKeyPair(t.Context(), work, cosign, "signer", "local")
	var pathErr *fs.PathError
	if !errors.As(err, &pathErr) || pathErr.Path != filepath.Join(work, "signer", "local.pub") {
		t.Fatalf("generation without a public key returned %v", err)
	}
	if _, err := os.Stat(filepath.Join(work, "signer", "local.reached")); err != nil {
		t.Fatalf("fake cosign did not run: %v", err)
	}
	if _, err := os.Stat(filepath.Join(work, "signer", "local.key")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("private key remains after failed generation: %v", err)
	}
}

// download installs only a complete, digest-matching asset within the limit,
// and a refused download leaves neither the executable nor its partial file.
func TestDownloadInstallsOnlyAVerifiedBoundedAsset(t *testing.T) {
	body := []byte("pinned cosign bytes")
	sum := sha256.Sum256(body)
	digest := "sha256:" + hex.EncodeToString(sum[:])
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(body) }))
	defer server.Close()
	for _, tc := range []struct {
		name, digest, refusal string
		limit                 int64
	}{
		{name: "verified", digest: digest, limit: int64(len(body))},
		{name: "wrong digest", digest: "sha256:" + strings.Repeat("0", 64), limit: int64(len(body)), refusal: "pinned digest"},
		{name: "oversized", digest: digest, limit: int64(len(body)) - 1, refusal: "exceeds"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			previous := downloadLimit
			downloadLimit = tc.limit
			defer func() { downloadLimit = previous }()
			path := filepath.Join(t.TempDir(), "cosign")
			err := download(t.Context(), server.URL, tc.digest, path)
			if _, partialErr := os.Stat(path + ".partial"); !errors.Is(partialErr, fs.ErrNotExist) {
				t.Fatalf("partial file remains: %v", partialErr)
			}
			if tc.refusal == "" {
				info, statErr := os.Stat(path)
				if err != nil || statErr != nil || info.Mode().Perm() != 0o700 {
					t.Fatalf("verified download: %v, %v", err, statErr)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.refusal) {
				t.Fatalf("download returned %v, want %q", err, tc.refusal)
			}
			if _, statErr := os.Stat(path); !errors.Is(statErr, fs.ErrNotExist) {
				t.Fatalf("refused download installed the executable: %v", statErr)
			}
		})
	}
}
