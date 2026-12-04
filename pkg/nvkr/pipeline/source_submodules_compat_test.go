// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

import (
	"os"
	"path/filepath"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestSourceClosureWithoutSubmodulesAdmission(t *testing.T) {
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
			err = verifyRestoredClosure(t.Context(), node, dir, receipt.VendorSpecDigest, receipt)
			want := e.Code("")
			if state == "closure drift" {
				want = e.CodeFetchFailed
			}
			if state == "object alternates" {
				want = e.CodeEngineCapability
			}
			if (want == "" && err != nil) || code(err) != want {
				t.Fatalf("restored closure: %v, want code %s", err, want)
			}
			copyErr := copySourceTreeContext(t.Context(), dir, t.TempDir(), 0, receipt.IgnoredSubmodules)
			if state == "object alternates" {
				if code(copyErr) != e.CodeEngineCapability {
					t.Fatalf("copy accepted unsupported Git metadata: %v", copyErr)
				}
			} else if copyErr != nil {
				t.Fatalf("copy closure: %v", copyErr)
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
