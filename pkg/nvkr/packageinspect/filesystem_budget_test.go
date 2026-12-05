// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package packageinspect

import (
	"archive/tar"
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

// A PAX sparse member stores one physical byte and synthesizes its remaining
// logical bytes. Go's writer deliberately does not emit local sparse records;
// encode a global PAX record, then change only its type and checksum to local.
func sparseFilesystemArchive(t *testing.T, sizes ...int64) []byte {
	t.Helper()
	var archive bytes.Buffer
	for i, size := range sizes {
		var member bytes.Buffer
		writer := tar.NewWriter(&member)
		if err := writer.WriteHeader(&tar.Header{Typeflag: tar.TypeXGlobalHeader, PAXRecords: map[string]string{
			"GNU.sparse.size": strconv.FormatInt(size, 10), "GNU.sparse.numblocks": "1", "GNU.sparse.map": "0,1",
		}}); err != nil {
			t.Fatal(err)
		}
		if err := writer.WriteHeader(&tar.Header{Name: fmt.Sprintf("file-%d", i), Typeflag: tar.TypeReg, Mode: 0600, Size: 1}); err != nil {
			t.Fatal(err)
		}
		if _, err := writer.Write([]byte{'x'}); err != nil {
			t.Fatal(err)
		}
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
		raw := member.Bytes()
		raw[156] = tar.TypeXHeader
		copy(raw[148:156], []byte("        "))
		sum := 0
		for _, b := range raw[:512] {
			sum += int(b)
		}
		copy(raw[148:156], []byte(fmt.Sprintf("%06o\x00 ", sum)))
		archive.Write(raw[:len(raw)-1024])
	}
	archive.Write(make([]byte, 1024))
	return archive.Bytes()
}

func TestFilesystemInventoryBoundsLogicalSparseExpansion(t *testing.T) {
	for _, tc := range []struct {
		name  string
		sizes []int64
		bound int64
		code  e.Code
	}{
		{"exact bound", []int64{64 << 10}, 64 << 10, ""},
		{"single member overflow", []int64{64 << 10}, (64 << 10) - 1, e.CodeEngineCapability},
		{"aggregate exact bound", []int64{32 << 10, 32 << 10}, 64 << 10, ""},
		{"aggregate overflow", []int64{32 << 10, 32 << 10}, (64 << 10) - 1, e.CodeEngineCapability},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := sparseFilesystemArchive(t, tc.sizes...)
			if int64(len(raw)) >= tc.bound {
				t.Fatal("fixture does not isolate logical expansion")
			}
			name := filepath.Join(t.TempDir(), "filesystem.tar")
			if err := os.WriteFile(name, raw, 0600); err != nil {
				t.Fatal(err)
			}
			file, err := os.Open(name)
			if err != nil {
				t.Fatal(err)
			}
			defer file.Close()
			files, err := filesystemFileInventory(t.Context(), file, tc.bound)
			if tc.code != "" {
				assertDependencyCode(t, err, tc.code)
				if files != nil {
					t.Fatal("overflow returned partial inventory")
				}
				return
			}
			if err != nil || len(files) != len(tc.sizes) {
				t.Fatalf("inventory/error = %v/%v", files, err)
			}
			for i, entry := range files {
				content := make([]byte, tc.sizes[i])
				content[0] = 'x'
				if entry.Size != tc.sizes[i] || entry.Digest != rawDigest(content) {
					t.Fatalf("sparse member observation = %+v", entry)
				}
			}
		})
	}
}

type cancelInventoryContext struct {
	context.Context
	remaining int
	cancel    context.CancelFunc
}

func (ctx *cancelInventoryContext) Err() error {
	ctx.remaining--
	if ctx.remaining == 0 {
		ctx.cancel()
	}
	return ctx.Context.Err()
}

func TestFilesystemInventoryCancellationDuringSparseExpansion(t *testing.T) {
	raw := sparseFilesystemArchive(t, 16<<20)
	// Verify the fixture really produces logical bytes before testing cancellation.
	reader := tar.NewReader(bytes.NewReader(raw))
	header, err := reader.Next()
	if err != nil || header.Size != 16<<20 {
		t.Fatalf("sparse fixture = %v/%v", header, err)
	}
	if count, err := io.Copy(io.Discard, reader); err != nil || count != header.Size {
		t.Fatalf("expanded bytes/error = %d/%v", count, err)
	}
	name := filepath.Join(t.TempDir(), "filesystem.tar")
	if err := os.WriteFile(name, raw, 0600); err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(name)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	parent, cancel := context.WithCancel(t.Context())
	defer cancel()
	// Cancellation becomes visible during chunked hashing, after the tiny physical
	// archive has been read. A context guard below tar alone cannot observe this.
	ctx := &cancelInventoryContext{Context: parent, remaining: 20, cancel: cancel}
	files, err := filesystemFileInventory(ctx, file, 16<<20)
	assertDependencyCode(t, err, e.CodeTimeout)
	if files != nil || parent.Err() != context.Canceled {
		t.Fatal("cancellation returned inventory or did not fire")
	}
}
