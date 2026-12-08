// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package heldfile

import (
	"errors"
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
				held, err = FromReaderContext(t.Context(), strings.NewReader(strings.Repeat("x", tc.size)), options)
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
