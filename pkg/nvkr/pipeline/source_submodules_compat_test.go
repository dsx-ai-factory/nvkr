// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestSourceClosureWithoutSubmodulesDoesNotQueryGit(t *testing.T) {
	for _, state := range []string{"checkout", "carrier without index", "object alternates", "closure drift"} {
		t.Run(state, func(t *testing.T) {
			node, dir, opts := pristineClosureFixture(t)
			if err := ensureSourceClosure(node, dir, opts, nil); err != nil {
				t.Fatal(err)
			}
			path, err := sourceReceiptPath(opts.SourceRoot, node.Dest)
			if err != nil {
				t.Fatal(err)
			}
			receipt, exists, err := readSourceReceiptContext(t.Context(), path)
			if err != nil || !exists {
				t.Fatalf("source receipt exists=%t: %v", exists, err)
			}
			switch state {
			case "carrier without index":
				if err := os.Rename(filepath.Join(dir, ".git/index"), filepath.Join(t.TempDir(), "index")); err != nil {
					t.Fatal(err)
				}
			case "object alternates":
				if err := os.WriteFile(filepath.Join(dir, ".git/objects/info/alternates"), []byte("/absent-objects\n"), 0600); err != nil {
					t.Fatal(err)
				}
			case "closure drift":
				if err := os.WriteFile(filepath.Join(dir, "input"), []byte("tampered"), 0644); err != nil {
					t.Fatal(err)
				}
			}
			tools := t.TempDir()
			marker := filepath.Join(tools, "queried")
			if err := os.WriteFile(filepath.Join(tools, "git"), fmt.Appendf(nil, "#!/bin/sh\nprintf queried > %q\nexit 128\n", marker), 0700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", tools)
			for _, expected := range [][]string{nil, {}} {
				paths, err := sourceSubmodules(t.Context(), dir, expected)
				if err != nil || len(paths) != 0 {
					t.Fatalf("ordinary checkout gained submodule inspection: %v / %v", paths, err)
				}
			}
			err = verifyRestoredClosure(t.Context(), node, dir, receipt.VendorSpecDigest, receipt)
			want := e.Code("")
			if state == "closure drift" {
				want = e.CodeFetchFailed
			}
			if (want == "" && err != nil) || code(err) != want {
				t.Fatalf("restored closure: %v, want code %s", err, want)
			}
			if err := copySourceTreeContext(t.Context(), dir, t.TempDir(), 0, receipt.IgnoredSubmodules); err != nil {
				t.Fatalf("copy gained Git inspection: %v", err)
			}
			if _, err := os.Lstat(marker); !os.IsNotExist(err) {
				t.Fatalf("descriptor-free closure invoked Git: %v", err)
			}
		})
	}
}

func TestSourceRecordedSubmodulesRequireDescriptor(t *testing.T) {
	_, dir, _ := submoduleClosureFixture(t)
	if err := os.Rename(filepath.Join(dir, ".gitmodules"), filepath.Join(t.TempDir(), "descriptor")); err != nil {
		t.Fatal(err)
	}
	if _, err := sourceSubmodules(t.Context(), dir, []string{"third-party/a", "third-party/z"}); code(err) != e.CodeEngineCapability {
		t.Fatalf("recorded omissions admitted without their descriptor: %v", err)
	}
}
