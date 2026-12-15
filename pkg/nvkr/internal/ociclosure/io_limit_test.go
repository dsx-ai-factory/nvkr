// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ociclosure

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHashOpenRegularLimit(t *testing.T) {
	for _, scenario := range []string{"at limit", "oversized", "grown after stat", "changed within limit"} {
		t.Run(scenario, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "input")
			if err := os.WriteFile(path, []byte("data"), 0600); err != nil {
				t.Fatal(err)
			}
			f, err := os.OpenFile(path, os.O_RDWR, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			if scenario == "oversized" {
				if err := f.Truncate(7); err != nil {
					t.Fatal(err)
				}
			}
			before, err := f.Stat()
			if err != nil {
				t.Fatal(err)
			}
			if scenario == "grown after stat" || scenario == "changed within limit" {
				size := int64(7)
				if scenario == "changed within limit" {
					size = 3
				}
				if err := f.Truncate(size); err != nil {
					t.Fatal(err)
				}
			}
			digest, size, info, err := HashOpenRegularLimitContext(t.Context(), f, before, 4)
			if scenario == "at limit" {
				if err != nil || digest != digestBytes([]byte("data")) || size != 4 || info == nil {
					t.Fatalf("exact limit: digest=%s size=%d info=%v error=%v", digest, size, info, err)
				}
				return
			}
			want := "file size 7 bytes exceeds 4-byte limit"
			wantPosition := int64(0)
			switch scenario {
			case "grown after stat":
				want = "file size is at least 5 bytes, exceeds 4-byte limit"
				wantPosition = 5
			case "changed within limit":
				want = "file changed while hashing"
				wantPosition = 3
			}
			if err == nil || !strings.Contains(err.Error(), want) || digest != "" || size != 0 || info != nil {
				t.Fatalf("failed hash returned identity or wrong refusal: %s %d %v %v", digest, size, info, err)
			}
			position, err := f.Seek(0, io.SeekCurrent)
			if err != nil || position != wantPosition {
				t.Fatalf("read position=%d error=%v, want %d", position, err, wantPosition)
			}
		})
	}
}
