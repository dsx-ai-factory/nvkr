// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package packageinspect

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/tarball"
)

func assertDependencyCode(t *testing.T, err error, want e.Code) {
	t.Helper()
	var coded *e.Error
	if !errors.As(err, &coded) || coded.Code != want {
		t.Fatalf("got %v, want %s", err, want)
	}
}

func rawDigest(raw []byte) string { return fmt.Sprintf("sha256:%x", sha256.Sum256(raw)) }

func inspectCompressedImages(ctx context.Context, subject inspectionArchive, platform string, scanner Scanner, bound int64, depth int) (*Inspection, error) {
	return inspectNestedImagesBudget(ctx, subject, platform, scanner, bound, depth, &materialInspectionBudget{remaining: bound})
}

func compressedMaterialFixture(t *testing.T, members map[string]string) *generatedInspectionFile {
	t.Helper()
	var raw bytes.Buffer
	archive := tar.NewWriter(&raw)
	for _, name := range slices.Sorted(maps.Keys(members)) {
		data := members[name]
		if err := archive.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(data))}); err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(archive, data); err != nil {
			t.Fatal(err)
		}
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	return compressedMaterialBytes(t, raw.Bytes())
}

func compressedMaterialBytes(t *testing.T, archive []byte) *generatedInspectionFile {
	t.Helper()
	var raw bytes.Buffer
	compressed := gzip.NewWriter(&raw)
	if _, err := compressed.Write(archive); err != nil {
		t.Fatal(err)
	}
	if err := compressed.Close(); err != nil {
		t.Fatal(err)
	}
	subject, err := createGeneratedInspectionFile(t.Context(), 1<<20, func(destination io.Writer) error { _, err := destination.Write(raw.Bytes()); return err })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = subject.Close() })
	return subject
}

func compressedDockerFixture(t *testing.T) *generatedInspectionFile {
	t.Helper()
	configuration, err := empty.Image.ConfigFile()
	if err != nil {
		t.Fatal(err)
	}
	configuration.OS, configuration.Architecture = "linux", "amd64"
	image, err := mutate.ConfigFile(empty.Image, configuration)
	if err != nil {
		t.Fatal(err)
	}
	var archive bytes.Buffer
	if err := tarball.Write(name.MustParseReference("nvkr.invalid/material:fixture"), image, &archive); err != nil {
		t.Fatal(err)
	}
	return compressedMaterialBytes(t, archive.Bytes())
}
