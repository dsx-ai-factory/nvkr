// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/internal/cosignpin"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/factory"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/lifecycle"
	"sigs.k8s.io/yaml"
)

func TestLocalCosignPin(t *testing.T) {
	amd64 := catalog.ToolPin{
		Format:           "raw",
		Platform:         "linux/amd64",
		URL:              "https://github.com/sigstore/cosign/releases/download/v1.2.3/cosign-linux-amd64",
		ExecutablePath:   "cosign-linux-amd64",
		ArchiveDigest:    "sha256:" + strings.Repeat("a", 64),
		ExecutableDigest: "sha256:" + strings.Repeat("a", 64),
	}
	arm64 := amd64
	arm64.Platform = "linux/arm64"
	arm64.URL = strings.ReplaceAll(amd64.URL, "amd64", "arm64")
	arm64.ExecutablePath = "cosign-linux-arm64"
	arm64.ArchiveDigest = "sha256:" + strings.Repeat("b", 64)
	arm64.ExecutableDigest = arm64.ArchiveDigest
	otherURL := amd64
	otherURL.URL = "https://example.invalid/cosign-linux-amd64"
	tar := amd64
	tar.Format = "tar-gzip"
	zip := amd64
	zip.Format = "zip"
	missingDigest := amd64
	missingDigest.ArchiveDigest = ""
	invalidDigest := amd64
	invalidDigest.ArchiveDigest = "sha256:invalid"
	mismatchedDigest := amd64
	mismatchedDigest.ExecutableDigest = arm64.ExecutableDigest
	for _, tc := range []struct {
		name string
		pin  catalog.Pin
		raw  string
		code e.Code
	}{
		{name: "legacy single pin", pin: catalog.Pin{Tool: &amd64}},
		{name: "per-platform pins", pin: catalog.Pin{Tools: []catalog.ToolPin{amd64, arm64}}},
		{name: "arm64 only", pin: catalog.Pin{Tools: []catalog.ToolPin{arm64}}, code: e.CodeEngineCapability},
		{name: "missing pin", code: e.CodeUnpinnedSource},
		{name: "competing forms", pin: catalog.Pin{Tool: &amd64, Tools: []catalog.ToolPin{amd64}}, code: e.CodeInvalidCatalog},
		{name: "duplicate platform", pin: catalog.Pin{Tools: []catalog.ToolPin{amd64, amd64}}, code: e.CodeInvalidCatalog},
		{name: "unordered platforms", pin: catalog.Pin{Tools: []catalog.ToolPin{arm64, amd64}}, code: e.CodeInvalidCatalog},
		{name: "other release URL", pin: catalog.Pin{Tool: &otherURL}, code: e.CodeInvalidCatalog},
		{name: "legacy tar archive", pin: catalog.Pin{Tool: &tar}, code: e.CodeInvalidCatalog},
		{name: "platform tar archive", pin: catalog.Pin{Tools: []catalog.ToolPin{tar}}, code: e.CodeInvalidCatalog},
		{name: "legacy zip archive", pin: catalog.Pin{Tool: &zip}, code: e.CodeInvalidCatalog},
		{name: "platform zip archive", pin: catalog.Pin{Tools: []catalog.ToolPin{zip}}, code: e.CodeInvalidCatalog},
		{name: "legacy missing digest", pin: catalog.Pin{Tool: &missingDigest}, code: e.CodeUnpinnedSource},
		{name: "legacy invalid digest", pin: catalog.Pin{Tool: &invalidDigest}, code: e.CodeUnpinnedSource},
		{name: "legacy mismatched digest", pin: catalog.Pin{Tool: &mismatchedDigest}, code: e.CodeUnpinnedSource},
		{name: "empty platform pins", raw: "pins:\n  cosign-module-tags:\n    tools: []\n", code: e.CodeInvalidCatalog},
		{name: "invalid YAML", raw: "pins: [", code: e.CodeInvalidCatalog},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := []byte(tc.raw)
			if tc.raw == "" {
				var err error
				raw, err = yaml.Marshal(catalog.PinLock{Pins: map[string]catalog.Pin{"cosign-module-tags": tc.pin}})
				if err != nil {
					t.Fatal(err)
				}
			}
			got, err := cosignpin.LinuxAMD64(raw)
			if tc.code != "" {
				var coded *e.Error
				if !errors.As(err, &coded) || coded.Code != tc.code {
					t.Fatalf("localCosignPin error = %v, want %s", err, tc.code)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got.Platform != amd64.Platform || got.URL != amd64.URL || got.ArchiveDigest != amd64.ArchiveDigest {
				t.Fatalf("selected pin = %+v, want AMD64 release bytes", got)
			}
		})
	}
}

func TestLocalCosignPinFromMaintainedCatalog(t *testing.T) {
	raw, err := os.ReadFile("../../inputs/catalogs/nvke/pins.lock.yaml")
	if err != nil {
		t.Fatal(err)
	}
	tool, err := cosignpin.LinuxAMD64(raw)
	if err != nil {
		t.Fatal(err)
	}
	if tool.Platform != "linux/amd64" || !strings.HasSuffix(tool.URL, "/cosign-linux-amd64") || tool.ArchiveDigest == "" {
		t.Fatalf("maintained catalog did not select the AMD64 executable: %+v", tool)
	}
}

// A generation that writes the private key and then fails leaves no private key,
// whether cosign itself fails or the public-key read fails afterwards.
func TestGenerateKeyPairRemovesThePrivateKeyOnFailure(t *testing.T) {
	for _, tc := range []struct {
		name, exit string
		failed     func(error, string) bool
	}{
		{name: "command failure", exit: "exit 1\n", failed: func(err error, _ string) bool {
			var exitErr *exec.ExitError
			return errors.As(err, &exitErr)
		}},
		{name: "missing public key", failed: func(err error, directory string) bool {
			var pathErr *fs.PathError
			return errors.As(err, &pathErr) && pathErr.Path == filepath.Join(directory, "local.pub")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			work := t.TempDir()
			if err := os.Mkdir(filepath.Join(work, "logs"), 0o755); err != nil {
				t.Fatal(err)
			}
			// The fake cosign writes only the private half and then a marker.
			cosign := filepath.Join(t.TempDir(), "cosign")
			if err := os.WriteFile(cosign, []byte("#!/bin/sh\n: > \"$3.key\"\n: > \"$3.reached\"\n"+tc.exit), 0o700); err != nil {
				t.Fatal(err)
			}
			directory := filepath.Join(work, "signer")
			_, _, err := generateKeyPair(t.Context(), work, cosign, "signer", "local")
			if !tc.failed(err, directory) {
				t.Fatalf("failed generation returned %v", err)
			}
			if _, err := os.Stat(filepath.Join(directory, "local.reached")); err != nil {
				t.Fatalf("fake cosign did not run: %v", err)
			}
			if _, err := os.Stat(filepath.Join(directory, "local.key")); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("private key remains after failed generation: %v", err)
			}
		})
	}
}

// A key that cannot be removed leaves no passing report; a removed key does.
func TestWriteReportRemovesTheKeyFirst(t *testing.T) {
	for _, tc := range []struct {
		name  string
		stuck bool
	}{{name: "removed"}, {name: "cleanup failure", stuck: true}} {
		t.Run(tc.name, func(t *testing.T) {
			work := t.TempDir()
			key := filepath.Join(work, "local.key")
			if err := os.WriteFile(key, []byte("synthetic"), 0o600); err != nil {
				t.Fatal(err)
			}
			if tc.stuck {
				// A non-empty directory in the key's place cannot be removed.
				key = filepath.Join(work, "stuck")
				if err := os.MkdirAll(filepath.Join(key, "child"), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			err := writeReport(work, "PASS: synthetic\n", &localSigner{privateKey: key})
			_, reportErr := os.Stat(filepath.Join(work, "qualification.txt"))
			if tc.stuck {
				if err == nil || !errors.Is(reportErr, fs.ErrNotExist) {
					t.Fatalf("cleanup failure returned %v and left a report: %v", err, reportErr)
				}
				return
			}
			if _, keyErr := os.Stat(key); err != nil || reportErr != nil || !errors.Is(keyErr, fs.ErrNotExist) {
				t.Fatalf("report written %v, %v; key %v", err, reportErr, keyErr)
			}
		})
	}
}

// Only the publishing Run's environment names the session key; the shared
// runner keeps neither the key, the S3 identity nor the hosted marker.
func TestOnlyThePublishingRunReceivesTheKey(t *testing.T) {
	key := factory.LocalSigningKeyVariable
	r := &runner{env: []string{"PATH=/bin", "GITHUB_ACTIONS=true", key + "=/stale.key", "NVKR_LOCAL_S3_SECRET_ACCESS_KEY=stale"}}
	signer := &localSigner{privateKey: "/session/signer.key"}
	var input definition.Definition
	environment := definition.Environment{Publication: &definition.Publication{}}
	signer.applyLocalPublication(r, &input, &environment, &localS3{}, false)
	if !slices.Equal(r.env, []string{"PATH=/bin"}) {
		t.Fatalf("shared runner environment is %q", r.env)
	}
	publish := signer.publishing(r, "NVKR_LOCAL_S3_ACCESS_KEY_ID=synthetic")
	if !slices.Equal(publish.env, []string{"PATH=/bin", key + "=/session/signer.key", "NVKR_LOCAL_S3_ACCESS_KEY_ID=synthetic"}) {
		t.Fatalf("publishing environment is %q", publish.env)
	}
	if !slices.Equal(r.env, []string{"PATH=/bin"}) {
		t.Fatalf("publishing changed the shared runner environment to %q", r.env)
	}
}

// The verified view must itself be the local-lane artifact publication of the
// reference and contain the hello output.
func TestCheckLocalDescriptionRequiresTheHelloPublication(t *testing.T) {
	reference := "127.0.0.1:5000/quick/releases@sha256:" + strings.Repeat("a", 64)
	valid := lifecycle.Release{Subject: reference, Lane: lifecycle.LaneLocalExecution, Scope: lifecycle.ScopeArtifactPublication,
		Artifacts: []lifecycle.Artifact{{Name: "hello"}}}
	for _, tc := range []struct {
		name string
		edit func(*lifecycle.Release)
		// failed names each binding the error must report; empty means valid.
		failed []string
	}{
		{name: "hello publication", edit: func(*lifecycle.Release) {}},
		{name: "other scope", edit: func(r *lifecycle.Release) { r.Scope = lifecycle.ScopeSelectedBootArtifacts }, failed: []string{"scope"}},
		{name: "other lane", edit: func(r *lifecycle.Release) { r.Lane = lifecycle.LanePipeline }, failed: []string{"lane"}},
		{name: "other subject", edit: func(r *lifecycle.Release) { r.Subject += "b" }, failed: []string{"subject"}},
		{name: "no hello", edit: func(r *lifecycle.Release) { r.Artifacts = []lifecycle.Artifact{{Name: "other"}} }, failed: []string{"no hello output among 1"}},
		{name: "no artifacts", edit: func(r *lifecycle.Release) { r.Artifacts = nil }, failed: []string{"no hello output among 0"}},
		{name: "lane and subject", edit: func(r *lifecycle.Release) { r.Lane, r.Subject = lifecycle.LanePipeline, "" }, failed: []string{"lane", "subject"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			description := valid
			description.Artifacts = slices.Clone(valid.Artifacts)
			tc.edit(&description)
			err := checkLocalDescription(description, reference)
			if (err == nil) != (len(tc.failed) == 0) {
				t.Fatalf("checkLocalDescription = %v, want failures %q", err, tc.failed)
			}
			if err == nil {
				return
			}
			for _, binding := range []string{"lane", "scope", "subject", "no hello output"} {
				reported := strings.Contains(err.Error(), binding)
				wanted := slices.ContainsFunc(tc.failed, func(f string) bool { return strings.HasPrefix(f, binding) })
				if reported != wanted {
					t.Errorf("error %q reports %s=%v, want %v", err, binding, reported, wanted)
				}
			}
			for _, f := range tc.failed {
				if !strings.Contains(err.Error(), f) {
					t.Errorf("error %q does not report %q", err, f)
				}
			}
		})
	}
}

func TestCheckBootAssetsRequiresEachSelectedBinding(t *testing.T) {
	selection := definition.BootSelection{Disks: []definition.BootDisk{{Output: mockDiskOutput, Platform: "linux/amd64"}},
		Imagers: []definition.BootImager{{Output: "hello", Member: "hello", Platform: "linux/amd64", Profile: "mock-v1"}}}
	asset := func(binding delivery.BootAssetBinding) lifecycle.PreparedBootAsset {
		binding.SHA256, binding.Size = "sha256:"+strings.Repeat("b", 64), 1
		return lifecycle.PreparedBootAsset{BootStoredAsset: delivery.BootStoredAsset{Binding: binding}}
	}
	disk := delivery.BootAssetBinding{Output: mockDiskOutput, Kind: definition.OutputDiskImage, Platform: "linux/amd64"}
	imager := delivery.BootAssetBinding{Output: "hello", Kind: definition.OutputExecutable, Platform: "linux/amd64", Member: "hello", Profile: "mock-v1"}
	edit := func(binding delivery.BootAssetBinding, change func(*delivery.BootAssetBinding)) delivery.BootAssetBinding {
		change(&binding)
		return binding
	}
	for _, tc := range []struct {
		name   string
		assets []delivery.BootAssetBinding
		valid  bool
	}{
		{"disk and imager", []delivery.BootAssetBinding{disk, imager}, true},
		{"imager first", []delivery.BootAssetBinding{imager, disk}, true},
		{"duplicated disk", []delivery.BootAssetBinding{disk, disk}, false},
		{"duplicated imager", []delivery.BootAssetBinding{imager, imager}, false},
		{"imager only", []delivery.BootAssetBinding{imager}, false},
		{"extra asset", []delivery.BootAssetBinding{disk, imager, imager}, false},
		{"other disk platform", []delivery.BootAssetBinding{edit(disk, func(b *delivery.BootAssetBinding) { b.Platform = "linux/arm64" }), imager}, false},
		{"other imager platform", []delivery.BootAssetBinding{disk, edit(imager, func(b *delivery.BootAssetBinding) { b.Platform = "linux/arm64" })}, false},
		{"other member", []delivery.BootAssetBinding{disk, edit(imager, func(b *delivery.BootAssetBinding) { b.Member = "other" })}, false},
		{"other profile", []delivery.BootAssetBinding{disk, edit(imager, func(b *delivery.BootAssetBinding) { b.Profile = "other-v1" })}, false},
		{"other kind", []delivery.BootAssetBinding{edit(disk, func(b *delivery.BootAssetBinding) { b.Kind = definition.OutputExecutable }), imager}, false},
		{"other output", []delivery.BootAssetBinding{disk, edit(imager, func(b *delivery.BootAssetBinding) { b.Output = "other" })}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var assets []lifecycle.PreparedBootAsset
			for _, binding := range tc.assets {
				assets = append(assets, asset(binding))
			}
			if err := checkBootAssets(assets, selection); (err == nil) != tc.valid {
				t.Fatalf("checkBootAssets = %v, want valid=%v", err, tc.valid)
			}
		})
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
				if installed, readErr := os.ReadFile(path); readErr != nil || !bytes.Equal(installed, body) {
					t.Fatalf("installed %q, %v; want the response bytes", installed, readErr)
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
