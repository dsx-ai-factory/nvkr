// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package delivery

import (
	"compress/gzip"
	"io"
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestBinaryLayerExpandedBound(t *testing.T) {
	for _, test := range []struct {
		name  string
		sizes []int64
		want  int64
		code  e.Code
	}{
		{"empty payload", nil, 8 << 20, ""},
		{"full payload", []int64{64 << 30}, (64 << 30) + (8 << 20), ""},
		{"split full payload", []int64{32 << 30, 32 << 30}, (64 << 30) + (8 << 20), ""},
		{"oversized member", []int64{(64 << 30) + 1}, 0, e.CodeEngineCapability},
		{"oversized total", []int64{64 << 30, 1}, 0, e.CodeVerifyFailed},
		{"negative size", []int64{-1}, 0, e.CodeVerifyFailed},
		{"overflow size", []int64{1<<63 - 1}, 0, e.CodeEngineCapability},
	} {
		t.Run(test.name, func(t *testing.T) {
			var entries []BinaryEntry
			for _, size := range test.sizes {
				entries = append(entries, BinaryEntry{Size: size})
			}
			got, err := binaryLayerExpandedBound(entries)
			if test.code != "" {
				requireExecutableCode(t, err, test.code)
			} else if err != nil || got != test.want {
				t.Fatalf("expanded bound = %d, %v; want %d", got, err, test.want)
			}
		})
	}
}

func TestExecutableLayerExpandedBoundAndDiffID(t *testing.T) {
	index, description := builtExecutableIndex(t, executableRequest(t))
	closure := index.storage.closure
	controls, err := executableIndexControls(t.Context(), closure, description)
	if err != nil {
		t.Fatal(err)
	}
	manifest := controls[0]
	layer := manifest.Layers[0]
	file, release, err := closure.open(t.Context(), layer, maxDeliveryFileBytes)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	gz, err := gzip.NewReader(io.NewSectionReader(file, 0, file.Size()))
	if err != nil {
		t.Fatal(err)
	}
	expandedSize, err := io.Copy(io.Discard, gz)
	if err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	var payloadSize int64
	entries := description.Children[0].Record.Entries
	for _, entry := range entries {
		payloadSize += entry.Size
	}
	bound, err := binaryLayerExpandedBound(entries)
	if err != nil || expandedSize <= payloadSize || expandedSize > bound {
		t.Fatalf("invalid framing fixture: payload=%d expanded=%d bound=%d error=%v", payloadSize, expandedSize, bound, err)
	}
	for _, test := range []struct {
		name           string
		bound          int64
		diffID         string
		compressedSize int64
		failure        string
	}{
		{"payload-only limit", payloadSize, manifest.diffID, layer.Size, "expanded container image layer exceeds byte bound"},
		{"exact expanded limit", expandedSize, manifest.diffID, layer.Size, ""},
		{"one byte over limit", expandedSize - 1, manifest.diffID, layer.Size, "expanded container image layer exceeds byte bound"},
		{"payload and metadata allowance", bound, manifest.diffID, layer.Size, ""},
		{"wrong DiffID", bound, digestBytes([]byte("wrong")), layer.Size, "does not match its uncompressed identity"},
		{"compressed limit unchanged", bound, manifest.diffID, maxDeliveryFileBytes + 1, "invalid identity, size or media type"},
	} {
		t.Run(test.name, func(t *testing.T) {
			descriptor := layer
			descriptor.Size = test.compressedSize
			err := verifyImageLayerWithin(t.Context(), descriptor, test.diffID, closure.open, test.bound)
			if test.failure == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			requireExecutableCode(t, err, e.CodeVerifyFailed)
			if !strings.Contains(err.Error(), test.failure) {
				t.Fatalf("error = %v, want %q", err, test.failure)
			}
		})
	}
}
