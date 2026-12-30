// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/dsx-ai-factory/nvkr/internal/transportarchive"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
)

// Reuse the real pinned-child fetch fixture, including its authenticated patch,
// so admission, carrier round-trip and build consumption exercise one closure.
func checkPreparedSubmoduleBoundaries(t *testing.T, fetch ir.Node, directory string, opts RunOptions) {
	t.Helper()
	path, err := sourceReceiptPath(opts.SourceRoot, fetch.Dest)
	if err != nil {
		t.Fatal(err)
	}
	receipt, exists, err := readSourceReceiptContext(t.Context(), path)
	if err != nil || !exists || len(receipt.IgnoredSubmodules) != 0 {
		t.Fatalf("prepared receipt: %+v %v", receipt, err)
	}
	raw, err := canonical.Marshal(receipt)
	if err != nil {
		t.Fatal(err)
	}
	if err := ValidateSourceReceiptMetadata(raw); err != nil {
		t.Fatal(err)
	}

	t.Run("ordinary admission still refuses populated child", func(t *testing.T) {
		ordinary := fetch
		ordinary.SourcePreparation, ordinary.SourcePreparationDigest = nil, ""
		if err := ensureSourceClosure(ordinary, directory, opts, nil); code(err) != e.CodeEngineCapability {
			t.Fatalf("ordinary source admitted populated child: %v", err)
		}
		archive := filepath.Join(opts.SourceRoot, "ordinary.tar")
		if err := transportarchive.PackSource(t.Context(), archive, opts.SourceRoot, []string{fetch.Dest}); err == nil {
			t.Fatal("ordinary carrier admitted populated child")
		}
		if _, err := os.Stat(archive); !os.IsNotExist(err) {
			t.Fatalf("refused carrier left output: %v", err)
		}
	})
	t.Run("preparation cannot hide children as omissions", func(t *testing.T) {
		changed := receipt
		changed.IgnoredSubmodules = []string{"deps/child"}
		if err := verifyRestoredClosure(t.Context(), fetch, directory, receipt.VendorSpecDigest, changed); code(err) != e.CodeFetchFailed {
			t.Fatalf("mixed receipt policy: %v", err)
		}
		raw, err := canonical.Marshal(changed)
		if err != nil {
			t.Fatal(err)
		}
		if err := ValidateSourceReceiptMetadata(raw); code(err) != e.CodeVerifyFailed {
			t.Fatalf("mixed transport policy: %v", err)
		}
	})

	// The factory selects exact transport only after this same reconstruction.
	if _, err := InspectRestoredSource(t.Context(), fetch, opts.SourceRoot); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(opts.SourceRoot, "prepared.tar")
	if err := transportarchive.Pack(t.Context(), archive, opts.SourceRoot, []string{fetch.Dest}); err != nil {
		t.Fatal(err)
	}
	restored := t.TempDir()
	if err := transportarchive.Unpack(t.Context(), archive, restored, []string{fetch.Dest}); err != nil {
		t.Fatal(err)
	}
	restoredReceipt, err := sourceReceiptPath(restored, fetch.Dest)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeSourceReceiptContext(t.Context(), restoredReceipt, receipt); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(restored, fetch.Dest, ".git")); !os.IsNotExist(err) {
		t.Fatalf("carrier retained Git metadata: %v", err)
	}

	build := completeTestBuild(ir.Node{ID: "build", Kind: ir.KindBuild, Component: "fixture"}, fetch)
	build.SourcePreparationDigest = fetch.SourcePreparationDigest
	for _, route := range []struct{ name, root string }{{"checkout", opts.SourceRoot}, {"carrier", restored}} {
		t.Run(route.name, func(t *testing.T) {
			var warning bytes.Buffer
			selected := opts
			selected.SourceRoot, selected.Stderr = route.root, &warning
			snapshot, err := materializeSource(build, selected)
			if err != nil {
				t.Fatal(err)
			}
			defer snapshot.cleanup()
			if raw, err := os.ReadFile(filepath.Join(snapshot.Dir, "deps/child/child.txt")); err != nil || string(raw) != "pinned child\n" {
				t.Fatalf("child omitted from snapshot: %q %v", raw, err)
			}
			if warning.Len() != 0 {
				t.Fatalf("included child reported as omitted: %s", warning.String())
			}
		})
	}
	if err := os.WriteFile(filepath.Join(restored, fetch.Dest, "deps/child/child.txt"), []byte("tampered\n"), 0644); err != nil {
		t.Fatal(err)
	}
	selected := opts
	selected.SourceRoot = restored
	if snapshot, err := materializeSource(build, selected); code(err) != e.CodeBuildFailed {
		if snapshot != nil {
			snapshot.cleanup()
		}
		t.Fatalf("altered transported child admitted: %v", err)
	}
}
