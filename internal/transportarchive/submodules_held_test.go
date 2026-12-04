// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package transportarchive

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/dsx-ai-factory/nvkr/internal/securepath"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestTransportSubmodulesStayBoundToHeldCheckout(t *testing.T) {
	for _, descriptor := range []bool{false, true} {
		name := "without descriptor"
		if descriptor {
			name = "with descriptor"
		}
		t.Run(name, func(t *testing.T) {
			parent := t.TempDir()
			rootPath := filepath.Join(parent, "workspace")
			replacement := filepath.Join(parent, "replacement")
			git := func(dir string, args ...string) {
				t.Helper()
				command := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir}, args...)...)
				command.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull)
				if output, err := command.CombinedOutput(); err != nil {
					t.Fatalf("fixture Git: %v\n%s", err, output)
				}
			}
			for _, root := range []string{rootPath, replacement} {
				dir := filepath.Join(root, "source")
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatal(err)
				}
				git(dir, "init", "-q")
				if root == rootPath {
					if err := os.WriteFile(filepath.Join(dir, "payload"), []byte("held checkout"), 0o644); err != nil {
						t.Fatal(err)
					}
					if descriptor {
						if err := os.WriteFile(filepath.Join(dir, ".gitmodules"), nil, 0o644); err != nil {
							t.Fatal(err)
						}
					}
				} else {
					if err := os.WriteFile(filepath.Join(dir, ".gitmodules"), []byte("[submodule \"payload\"]\n path = payload\n"), 0o644); err != nil {
						t.Fatal(err)
					}
				}
				git(dir, "add", ".")
				if root == replacement {
					git(dir, "update-index", "--add", "--cacheinfo", "160000,1111111111111111111111111111111111111111,payload")
				}
				git(dir, "-c", "user.name=Test", "-c", "user.email=test@example.test", "-c", "commit.gpgsign=false", "commit", "-qm", "fixture")
			}
			root, _, err := securepath.OpenDirectory(rootPath)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			if err := os.Rename(rootPath, filepath.Join(parent, "held")); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(replacement, rootPath); err != nil {
				t.Fatal(err)
			}
			entries, err := enumerateTransportEntries(t.Context(), root, []string{"source"}, maxTransportEntries)
			if err != nil {
				if transportCode(err) != e.CodeEngineCapability {
					t.Fatalf("uncoded checkout replacement failure: %v", err)
				}
				return
			}
			for _, entry := range entries {
				if entry.relative == "source/payload" && entry.kind == "file" {
					return
				}
			}
			t.Fatal("replacement checkout omitted the held checkout's payload")
		})
	}
}
