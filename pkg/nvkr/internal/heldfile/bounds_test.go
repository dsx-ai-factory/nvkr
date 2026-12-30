// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package heldfile

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSnapshotBoundError(t *testing.T) {
	for _, tc := range []struct {
		name   string
		stream bool
		size   int
	}{
		{"file at limit", false, 4}, {"file over limit", false, 5},
		{"stream at limit", true, 4}, {"stream over limit", true, 5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			options := Options{Label: "bound-test", MaxBytes: 4}
			var held *File
			var err error
			if tc.stream {
				raw := strings.Repeat("x", tc.size)
				// A second read crosses the bound, as when a file grows after Stat.
				source := io.MultiReader(strings.NewReader(raw[:4]), strings.NewReader(raw[4:]))
				held, err = FromReaderContext(t.Context(), source, options)
			} else {
				path := filepath.Join(t.TempDir(), "input")
				if err := os.WriteFile(path, []byte(strings.Repeat("x", tc.size)), 0o600); err != nil {
					t.Fatal(err)
				}
				held, err = OpenContext(t.Context(), path, options)
			}
			if tc.size > int(options.MaxBytes) {
				if !errors.Is(err, ErrTooLarge) || held != nil {
					t.Fatalf("held=%v error=%v, want ErrTooLarge and no capability", held, err)
				}
				want := "size 5 bytes exceeds its 4-byte bound"
				if tc.stream {
					want = "input size is at least 5 bytes, exceeds 4-byte bound"
				}
				if !strings.Contains(err.Error(), want) {
					t.Fatalf("size refusal %v does not contain %q", err, want)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := held.Close(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
