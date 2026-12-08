// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package transportarchive

import (
	"archive/tar"
	"os"
	"path/filepath"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestUnpackSourceLinkTextAdmission(t *testing.T) {
	for _, row := range []struct {
		name, target string
		valid        bool
	}{
		{"relative", "missing/target", true},
		{"absolute UTF8", "/未作成/é", true},
		{"invalid UTF8", "a\xffb", false},
	} {
		t.Run(row.name, func(t *testing.T) {
			carrier := filepath.Join(t.TempDir(), "source.tar")
			// GNU tar can encode arbitrary link bytes; Pack cannot produce the
			// invalid case, so exercise an independently authored carrier.
			// Darwin enforces link permissions, so retain a readable recorded mode.
			writeTestTar(t, carrier, []*tar.Header{
				{Name: "source/", Typeflag: tar.TypeDir, Mode: 0o755},
				{Name: "source/link", Typeflag: tar.TypeSymlink, Mode: 0o755, Linkname: row.target, Format: tar.FormatGNU},
			})
			restored := t.TempDir()
			err := Unpack(t.Context(), carrier, restored, []string{"source"})
			if !row.valid {
				if transportCode(err) != e.CodeVerifyFailed {
					t.Fatalf("invalid link admitted at restore: %v", err)
				}
				if _, err := os.Lstat(filepath.Join(restored, "source")); !os.IsNotExist(err) {
					t.Fatalf("invalid carrier published a partial root: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			got, err := os.Readlink(filepath.Join(restored, "source", "link"))
			if err != nil || got != row.target {
				t.Fatalf("restored text=%q, want %q: %v", got, row.target, err)
			}
			if err := Pack(t.Context(), filepath.Join(restored, "repacked.tar"), restored, []string{"source"}); err != nil {
				t.Fatalf("restored valid link could not be repacked: %v", err)
			}
		})
	}
}
