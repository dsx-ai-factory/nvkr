// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/execution"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/material"
)

func testPackerAcquisitionBytes(t *testing.T, architecture string) []byte {
	t.Helper()
	packageBytes := []byte("captured bytes, not authenticated Debian metadata")
	hash := sha256.Sum256(packageBytes)
	digest := hex.EncodeToString(hash[:])
	manifest := material.AcquisitionManifest{SchemaVersion: material.AcquisitionSchemaVersion,
		Architecture: architecture, Scope: "apt-pre-install-pkgs",
		Packages: []material.AcquiredPackage{{Name: "fixture", Version: "1:2.0-1", Architecture: architecture,
			Digest: "sha256:" + digest, Size: int64(len(packageBytes)), Path: "packages/" + digest + ".deb",
			RepositoryURIs: []string{"https://example.invalid/pool/fixture.deb"}}}}
	raw, err := canonical.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	var buffer bytes.Buffer
	writer := tar.NewWriter(&buffer)
	for _, entry := range []struct {
		name    string
		content []byte
	}{{"manifest.json", raw}, {manifest.Packages[0].Path, packageBytes}} {
		if err := writer.WriteHeader(&tar.Header{Name: entry.name, Size: int64(len(entry.content)), Mode: 0o444, Typeflag: tar.TypeReg, Format: tar.FormatUSTAR}); err != nil {
			t.Fatal(err)
		}
		if _, err := writer.Write(entry.content); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func TestCollectPackerAcquisitionsHoldsSameArtifactAndRevokesOnClose(t *testing.T) {
	for _, architecture := range []string{"amd64", "arm64"} {
		t.Run(architecture, func(t *testing.T) {
			captureBytes := testPackerAcquisitionBytes(t, architecture)
			carrier := testPackerArtifactCarrier(t, "capture.tar", captureBytes)
			runtime := &recordingPackerRuntime{run: func(_ io.Reader, stdout, _ io.Writer, args []string) error {
				if !reflect.DeepEqual(args, []string{"cp", "build:/nvkr/work/output/capture.tar", "-"}) {
					t.Fatalf("unexpected runtime operation: %v", args)
				}
				_, err := stdout.Write(carrier)
				return err
			}}
			capture, err := collectPackerContainerAcquisitions(t.Context(), runtime, "build", "/nvkr/work/output/capture.tar", t.TempDir(), execution.ResourceRequest{MemoryMiB: 128, EphemeralStorageMiB: 4}, execution.ResourceCapacity{MemoryMiB: 128, EphemeralStorageMiB: 4}, 1024)
			if err != nil {
				t.Fatal(err)
			}
			file, err := os.OpenFile(filepath.Join(t.TempDir(), "disk"), os.O_CREATE|os.O_RDWR, 0o600)
			if err != nil {
				t.Fatal(err)
			}
			artifact := &PackerArtifact{file: file, acquisitions: capture}
			t.Cleanup(func() { _ = artifact.Close() })
			observation, err := material.ObserveAcquisitionArchive(t.Context(), artifact.acquisitions)
			if err != nil || observation.Description().Architecture != architecture {
				t.Fatalf("capture = %v, %v", observation, err)
			}
			if err := artifact.Close(); err != nil {
				t.Fatal(err)
			}
			if _, err := material.ObserveAcquisitionArchive(t.Context(), artifact.acquisitions); code(err) != e.CodeVerifyFailed {
				t.Fatalf("closed artifact retained acquisition authority: %v", err)
			}
		})
	}
}

func TestCollectPackerAcquisitionsFailsClosed(t *testing.T) {
	for _, tt := range []struct {
		name    string
		payload []byte
		storage uint64
		cancel  bool
	}{
		{name: "invalid capture", payload: []byte("not a capture"), storage: 4},
		{name: "wrong member", payload: testPackerAcquisitionBytes(t, "amd64"), storage: 4},
		{name: "absent capacity", storage: 1},
		{name: "canceled", storage: 4, cancel: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tt.cancel {
				cancel()
			}
			name := "capture.tar"
			if tt.name == "wrong member" {
				name = "sibling.tar"
			}
			runtime := &recordingPackerRuntime{run: func(_ io.Reader, stdout, _ io.Writer, _ []string) error {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				_, err := stdout.Write(testPackerArtifactCarrier(t, name, tt.payload))
				return err
			}}
			capture, err := collectPackerContainerAcquisitions(ctx, runtime, "build", "/nvkr/work/output/capture.tar", t.TempDir(), execution.ResourceRequest{MemoryMiB: 128, EphemeralStorageMiB: tt.storage}, execution.ResourceCapacity{MemoryMiB: 128, EphemeralStorageMiB: tt.storage}, 1024)
			want := e.CodeVerifyFailed
			if tt.name == "absent capacity" {
				want = e.CodeEngineCapability
			}
			if tt.cancel {
				want = e.CodeTimeout
			}
			if capture != nil || code(err) != want {
				t.Fatalf("invalid capture = %v, %v, want %s", capture, err, want)
			}
		})
	}
}

func TestPackerAcquisitionCollectionBudgetsMemoryAndAllConcurrentCopies(t *testing.T) {
	for _, tt := range []struct {
		name            string
		memory, storage uint64
		disk            int64
		want            int64
		reject          bool
	}{
		{name: "low memory high storage", memory: 64, storage: 32768, disk: 1 << 20, reject: true},
		{name: "two sealed RAM copies", memory: 66, storage: 32768, disk: 1 << 20, want: 1 << 20},
		{name: "disk backed output exceeds RAM", memory: 66, storage: 32768, disk: 8 << 30, want: 1 << 20},
		{name: "scratch includes held disk plus three carrier copies", memory: 128, storage: 4, disk: 1 << 20, want: 1 << 20},
		{name: "no scratch after disk", memory: 128, storage: 1, disk: 1 << 20, reject: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := packerAcquisitionCollectionLimit(execution.ResourceRequest{MemoryMiB: tt.memory, EphemeralStorageMiB: tt.storage}, execution.ResourceCapacity{MemoryMiB: tt.memory, EphemeralStorageMiB: tt.storage}, tt.disk)
			if tt.reject {
				if code(err) != e.CodeEngineCapability {
					t.Fatalf("missing admission: %v", err)
				}
				return
			}
			if err != nil || got != tt.want {
				t.Fatalf("limit=%d,err=%v,want%d", got, err, tt.want)
			}
		})
	}
	called := false
	runtime := &recordingPackerRuntime{run: func(io.Reader, io.Writer, io.Writer, []string) error { called = true; return nil }}
	_, err := collectPackerContainerAcquisitions(t.Context(), runtime, "build", "/nvkr/work/output/capture.tar", t.TempDir(), execution.ResourceRequest{MemoryMiB: 64, EphemeralStorageMiB: 32768}, execution.ResourceCapacity{MemoryMiB: 64, EphemeralStorageMiB: 32768}, 1024)
	if called || code(err) != e.CodeEngineCapability {
		t.Fatalf("low-memory collector started runtime: %t,%v", called, err)
	}
}

func TestPackerAcquisitionFreeCapacityDoesNotChargeHeldDiskTwice(t *testing.T) {
	for _, test := range []struct {
		name                    string
		declared, free, diskMiB uint64
		want                    int64
	}{
		{"measured free already excludes disk", 10, 6, 4, 2 << 20},
		{"declaration remains tighter", 10, 20, 4, 2 << 20},
		{"observed shortage remains tighter", 10, 3, 4, 1 << 20},
	} {
		t.Run(test.name, func(t *testing.T) {
			budget := execution.ResourceRequest{MemoryMiB: 128, EphemeralStorageMiB: test.declared}
			observed := execution.ResourceCapacity{MemoryMiB: 128, EphemeralStorageMiB: test.free}
			got, err := packerAcquisitionCollectionLimit(budget, observed, int64(test.diskMiB<<20))
			if err != nil || got != test.want {
				t.Fatalf("limit=%d, error=%v; want%d without charging observed free for the held disk again", got, err, test.want)
			}
		})
	}
}

func TestPackerAcquisitionObservedCapacityCannotRelaxDeclaredLimits(t *testing.T) {
	for _, test := range []struct {
		name                                 string
		declaredMemory, observedMemory, free uint64
		want                                 int64
		code                                 e.Code
	}{
		{"observed memory tighter", 128, 66, 32768, 1 << 20, ""},
		{"declared memory tighter", 66, 128, 32768, 1 << 20, ""},
		{"observed metadata shortage", 128, 64, 32768, 0, e.CodeEngineCapability},
		{"observed scratch shortage", 128, 128, 0, 0, e.CodeEngineCapability},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := packerAcquisitionCollectionLimit(
				execution.ResourceRequest{MemoryMiB: test.declaredMemory, EphemeralStorageMiB: 32768},
				execution.ResourceCapacity{MemoryMiB: test.observedMemory, EphemeralStorageMiB: test.free}, 1<<20)
			if code(err) != test.code || got != test.want {
				t.Fatalf("limit=%d,error=%v; want%d,%s", got, err, test.want, test.code)
			}
		})
	}
}
