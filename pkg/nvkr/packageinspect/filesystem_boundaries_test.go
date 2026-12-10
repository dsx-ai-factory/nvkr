// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package packageinspect

import (
	"archive/tar"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func filesystemBoundaryTar(t *testing.T, headers ...tar.Header) []byte {
	t.Helper()
	var raw bytes.Buffer
	w := tar.NewWriter(&raw)
	for _, h := range headers {
		if err := w.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		if h.Size > 0 {
			if _, err := w.Write(make([]byte, h.Size)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return raw.Bytes()
}

func TestFilesystemMemberBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name    string
		headers []tar.Header
		limit   int
		code    e.Code
	}{
		{"regular", []tar.Header{{Name: "file", Typeflag: tar.TypeReg, Size: 3}}, 2, ""},
		{"parent", []tar.Header{{Name: "../x", Typeflag: tar.TypeReg}}, 2, e.CodeVerifyFailed},
		{"absolute", []tar.Header{{Name: "/x", Typeflag: tar.TypeReg}}, 2, e.CodeVerifyFailed},
		{"newline", []tar.Header{{Name: "x\ny", Typeflag: tar.TypeReg}}, 2, e.CodeVerifyFailed},
		{"duplicate", []tar.Header{{Name: "x", Typeflag: tar.TypeReg}, {Name: "./x", Typeflag: tar.TypeReg}}, 2, e.CodeVerifyFailed},
		{"file limit exact", []tar.Header{{Name: "x", Typeflag: tar.TypeReg}, {Name: "y", Typeflag: tar.TypeReg}}, 2, ""},
		{"file limit exceeded", []tar.Header{{Name: "x", Typeflag: tar.TypeReg}, {Name: "y", Typeflag: tar.TypeReg}}, 1, e.CodeEngineCapability},
		{"symlink target is metadata", []tar.Header{{Name: "link", Typeflag: tar.TypeSymlink, Linkname: "/unreadable/../outside"}}, 2, ""},
		{"hardlink target is metadata", []tar.Header{{Name: "link", Typeflag: tar.TypeLink, Linkname: "../outside"}}, 2, ""},
		{"fifo is metadata", []tar.Header{{Name: "pipe", Typeflag: tar.TypeFifo}}, 2, ""},
		{"character device is metadata", []tar.Header{{Name: "device", Typeflag: tar.TypeChar, Devmajor: 1, Devminor: 3}}, 2, ""},
		{"block device is metadata", []tar.Header{{Name: "device", Typeflag: tar.TypeBlock, Devmajor: 8, Devminor: 0}}, 2, ""},
		{"unknown special", []tar.Header{{Name: "unknown", Typeflag: 'Z'}}, 2, e.CodeEngineCapability},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "archive.tar")
			if err := os.WriteFile(path, filesystemBoundaryTar(t, tc.headers...), 0600); err != nil {
				t.Fatal(err)
			}
			f, err := os.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			count, err := validateFilesystemMembers(t.Context(), f, 1<<20, tc.limit)
			if tc.code != "" {
				assertDependencyCode(t, err, tc.code)
				if count != 0 {
					t.Fatal("partial inventory returned")
				}
				return
			}
			if err != nil || count != len(tc.headers) {
				t.Fatalf("count=%d err=%v", count, err)
			}
		})
	}
}

func TestFilesystemDecodedMemberBudget(t *testing.T) {
	file := tar.Header{Name: "file", Typeflag: tar.TypeReg}
	other := tar.Header{Name: "other", Typeflag: tar.TypeReg}
	dir := tar.Header{Name: "directory/", Typeflag: tar.TypeDir}
	pax := tar.Header{Name: "pax-file", Typeflag: tar.TypeReg, Format: tar.FormatPAX, PAXRecords: map[string]string{"NVKR.fixture": "decoded-member"}}
	for _, tc := range []struct {
		name    string
		headers []tar.Header
		count   int
		code    e.Code
	}{
		{"directories at limit", []tar.Header{dir, dir}, 0, ""},
		{"directories exceed limit", []tar.Header{dir, dir, dir}, 0, e.CodeEngineCapability},
		{"directory then file at limit", []tar.Header{dir, file}, 1, ""},
		{"file then directory at limit", []tar.Header{file, dir}, 1, ""},
		{"directory then files exceed limit", []tar.Header{dir, file, other}, 0, e.CodeEngineCapability},
		{"files then directory exceed limit", []tar.Header{file, other, dir}, 0, e.CodeEngineCapability},
		{"PAX member and directory at limit", []tar.Header{pax, dir}, 1, ""},
		{"PAX member and directory exceed limit", []tar.Header{pax, dir, other}, 0, e.CodeEngineCapability},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "archive.tar")
			if err := os.WriteFile(path, filesystemBoundaryTar(t, tc.headers...), 0600); err != nil {
				t.Fatal(err)
			}
			file, err := os.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer file.Close()
			count, err := validateFilesystemMembers(t.Context(), file, 1<<20, 2)
			if tc.code != "" {
				assertDependencyCode(t, err, tc.code)
			} else if err != nil {
				t.Fatal(err)
			}
			if count != tc.count {
				t.Fatalf("payload member count=%d; want %d", count, tc.count)
			}
		})
	}
}

func TestFilesystemPAXPhysicalByteBudget(t *testing.T) {
	raw := filesystemBoundaryTar(t, tar.Header{
		Name: "pax-file", Typeflag: tar.TypeReg, Size: 3, Format: tar.FormatPAX,
		PAXRecords: map[string]string{"NVKR.fixture": "physical-byte-budget"},
	})
	for _, tc := range []struct {
		name  string
		limit int64
		count int
		code  e.Code
	}{
		{"exact encoded length", int64(len(raw)), 1, ""},
		{"one byte below encoded length", int64(len(raw)) - 1, 0, e.CodeVerifyFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "archive.tar")
			if err := os.WriteFile(path, raw, 0600); err != nil {
				t.Fatal(err)
			}
			file, err := os.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer file.Close()
			count, err := validateFilesystemMembers(t.Context(), file, tc.limit, 1)
			if tc.code != "" {
				assertDependencyCode(t, err, tc.code)
				if !strings.Contains(err.Error(), "filesystem export is absent or oversized") {
					t.Fatalf("expected physical size refusal: %v", err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			if count != tc.count {
				t.Fatalf("payload member count=%d; want %d", count, tc.count)
			}
		})
	}
}

func TestFilesystemScannerLocationAndSchemaBoundaries(t *testing.T) {
	for _, schema := range []string{"16.1.10", "16.1.13"} {
		for _, field := range []string{"path", "accessPath", "fullPath"} {
			for _, tc := range []struct {
				path   string
				nested bool
			}{
				{"/var/lib/dpkg/status", false}, {"/var/lib/dpkg/status.d/fixture", false},
				{"/usr/lib/dpkg/status", false}, {"/lib/dpkg/status", false}, {"/cache/package.deb", false},
				{"/var/lib/containerd/snapshots/1/fs/var/lib/dpkg/status", true},
				{"/opt/root/var/lib/dpkg/status.d/fixture", true}, {"/usr/lib/images/root/var/lib/dpkg/status", true},
				{"/lib/images/root/var/lib/dpkg/status", true}, {"/nested/lib/dpkg/status", true},
				{"/var/lib/images/root/var/lib/opkg/status", true}, {"/nested/lib/opkg/info/pkg", true},
				{"/cache/root.tar!/var/lib/dpkg/status", true}, {"/cache/root.tar!/usr/lib/dpkg/status.d/fixture", true},
				{"/cache/root.tar!/../../var/lib/dpkg/status", true}, {"/cache/packages.tar!/sample.deb", false},
			} {
				t.Run(schema+"/"+field+"/"+tc.path, func(t *testing.T) {
					locations := map[string]string{"path": "/var/lib/dpkg/status", "accessPath": "/var/lib/dpkg/status"}
					locations[field] = tc.path
					raw, err := json.Marshal(map[string]any{"schema": map[string]string{"version": schema}, "artifacts": []any{map[string]any{"name": "sample", "version": "1", "type": "deb", "metadata": map[string]string{"architecture": "all"}, "locations": []any{locations}}}})
					if err != nil {
						t.Fatal(err)
					}
					inventory, err := filesystemDependenciesFromJSON(raw, "sha256:"+strings.Repeat("a", 64))
					if tc.nested {
						assertDependencyCode(t, err, e.CodeEngineCapability)
						if len(inventory.Components) != 0 || !strings.Contains(err.Error(), "nested package database") {
							t.Fatalf("partial inventory: %+v %v", inventory, err)
						}
						return
					}
					if err != nil || len(inventory.Components) != 1 {
						t.Fatalf("inventory=%+v err=%v", inventory, err)
					}
				})
			}
		}
	}
	for _, schema := range []string{"", "16.1.12", "future"} {
		t.Run("unsupported/"+schema, func(t *testing.T) {
			_, err := filesystemDependenciesFromJSON([]byte(`{"schema":{"version":"`+schema+`"},"artifacts":[]}`), "sha256:"+strings.Repeat("a", 64))
			assertDependencyCode(t, err, e.CodeProvenanceMissing)
		})
	}
}
