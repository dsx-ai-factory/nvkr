// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package packageinspect

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"io"
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestImageFormatProbeBounds(t *testing.T) {
	markers := filesystemBoundaryTar(t, tar.Header{Name: "manifest.json", Typeflag: tar.TypeReg, Size: 2})
	dirs := filesystemBoundaryTar(t, tar.Header{Name: "one", Typeflag: tar.TypeDir}, tar.Header{Name: "two", Typeflag: tar.TypeDir}, tar.Header{Name: "three", Typeflag: tar.TypeDir}, tar.Header{Name: "manifest.json", Typeflag: tar.TypeReg})
	var compressed bytes.Buffer
	zip := gzip.NewWriter(&compressed)
	if _, err := zip.Write(dirs); err != nil {
		t.Fatal(err)
	}
	if err := zip.Close(); err != nil {
		t.Fatal(err)
	}
	var longHeader bytes.Buffer
	zip = gzip.NewWriter(&longHeader)
	zip.Name = strings.Repeat("a", 4096)
	if _, err := zip.Write(markers); err != nil {
		t.Fatal(err)
	}
	if err := zip.Close(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name    string
		raw     []byte
		bound   int64
		headers int
		image   bool
		code    e.Code
	}{
		{"image marker", markers, 1 << 20, 10, true, ""},
		{"ordinary bytes", []byte("ordinary file"), 1 << 20, 10, false, ""},
		{"header budget", dirs, 1 << 20, 2, false, e.CodeEngineCapability},
		{"decoded gzip budget", compressed.Bytes(), 1024, 10, false, e.CodeEngineCapability},
		{"encoded budget", dirs, 1024, 10, false, e.CodeEngineCapability},
		{"gzip header budget", longHeader.Bytes(), 1024, 10, false, e.CodeEngineCapability},
		{"sparse logical budget", sparseFilesystemArchive(t, 64<<10), 8192, 10, false, e.CodeEngineCapability},
	} {
		t.Run(tc.name, func(t *testing.T) {
			image, err := probeImageArchive(t.Context(), bytes.NewReader(tc.raw), tc.bound, tc.headers)
			if tc.code != "" {
				assertDependencyCode(t, err, tc.code)
				if image {
					t.Fatal("failed probe selected image")
				}
				return
			}
			if err != nil || image != tc.image {
				t.Fatalf("image=%t err=%v", image, err)
			}
		})
	}
}

func TestMaterialProbeRejectsSparsePhysicalOffsets(t *testing.T) {
	raw := sparseFilesystemArchive(t, 64<<10)
	subject := bytes.NewReader(raw)
	section := io.NewSectionReader(subject, 0, int64(len(raw)))
	reader := tar.NewReader(section)
	header, err := reader.Next()
	if err != nil {
		t.Fatal(err)
	}
	if header.Size != 64<<10 {
		t.Fatal("fixture has no logical sparse expansion")
	}
	_, err = probeMaterialMember(t.Context(), subject, section, header, 1<<20)
	assertDependencyCode(t, err, e.CodeEngineCapability)
}

// Siblings share the expansion budget, but recognizing an ordinary archive does
// not expand an image. Even a preceding image that consumed the whole allowance
// must not make the acceptance of these bytes depend on member order.
func TestOrdinaryMaterialProbeIgnoresRemainingExpansion(t *testing.T) {
	subject := compressedMaterialFixture(t, map[string]string{"docs": "ordinary"})
	for _, remaining := range []int64{0, 1, 1 << 20} {
		budget := &materialInspectionBudget{remaining: remaining}
		inspection, err := inspectNestedImagesBudget(t.Context(), subject, "linux/amd64", Scanner{}, 1<<20, 0, budget)
		if err != nil || inspection != nil || budget.remaining != remaining || budget.members != 0 || budget.images != 0 {
			t.Fatalf("ordinary archive with remaining=%d: inspection=%v budget=%+v err=%v", remaining, inspection, budget, err)
		}
	}
	inspection, err := inspectNestedImagesBudget(t.Context(), compressedDockerFixture(t), "linux/amd64", Scanner{}, 1<<20, 0, &materialInspectionBudget{})
	assertDependencyCode(t, err, e.CodeEngineCapability)
	if inspection != nil || !strings.Contains(err.Error(), "cumulative expansion budget") {
		t.Fatalf("image expansion escaped the exhausted budget: %v", err)
	}
}
