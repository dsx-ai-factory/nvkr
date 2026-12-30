// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package securepath

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInspectChildSymlinkText(t *testing.T) {
	for _, row := range []struct {
		name, target string
		valid        bool
	}{
		{"absolute", "/etc/systemd/system/forge-scout.service", true},
		{"multibyte", "../未作成/é", true},
		{"exceeds first buffer", strings.Repeat("a/", 128) + "b", true},
		{"invalid byte", "\xff", false},
		{"mixed invalid", "../valid/\xff/end", false},
	} {
		t.Run(row.name, func(t *testing.T) {
			directory := t.TempDir()
			if err := os.Symlink(row.target, filepath.Join(directory, "link")); err != nil {
				t.Fatal(err)
			}
			root, _, err := OpenDirectory(directory)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			entry, err := InspectChild(root, "link", "source/link")
			if row.valid {
				if err != nil || entry.Kind != "symlink" || entry.Target != row.target || entry.File != nil {
					t.Fatalf("entry=%+v error=%v", entry, err)
				}
			} else if err == nil || !strings.Contains(err.Error(), "source/link has invalid link text") {
				t.Fatalf("invalid UTF-8 not rejected at link admission: %v", err)
			}
		})
	}
}
