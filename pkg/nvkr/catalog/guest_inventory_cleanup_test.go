// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package catalog

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestGuestInventoryCleanupRejectsReplacedStage(t *testing.T) {
	for _, kind := range []string{"symlink", "regular file"} {
		t.Run(kind, func(t *testing.T) {
			_, script := guestInventoryPatchScript(t)
			root := t.TempDir()
			stage, target, upload := filepath.Join(root, "stage"), filepath.Join(root, "target"), filepath.Join(root, "upload")
			if err := os.Mkdir(target, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(target, "keep"), []byte("unrelated"), 0600); err != nil {
				t.Fatal(err)
			}
			if kind == "symlink" {
				if err := os.Symlink(target, stage); err != nil {
					t.Fatal(err)
				}
			} else if err := os.WriteFile(stage, []byte("replacement"), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(upload, []byte("scanner"), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(root, "sudo"), []byte("#!/bin/sh\nexec \"$@\"\n"), 0700); err != nil {
				t.Fatal(err)
			}
			script = strings.NewReplacer("/var/tmp/nvkr-guest-scan", stage, "/var/tmp/nvkr-syft", upload).Replace(script)
			command := exec.CommandContext(t.Context(), "sh", "-ec", script)
			command.Env = []string{"PATH=" + root + ":/usr/bin:/bin", "NVKR_GUEST_ACTION=cleanup"}
			if raw, err := command.CombinedOutput(); err == nil {
				t.Fatalf("replaced staging was accepted: %s", raw)
			}
			for path, want := range map[string]string{filepath.Join(target, "keep"): "unrelated", upload: "scanner"} {
				if raw, err := os.ReadFile(path); err != nil || string(raw) != want {
					t.Fatalf("cleanup touched %s: %v", path, err)
				}
			}
		})
	}
}
