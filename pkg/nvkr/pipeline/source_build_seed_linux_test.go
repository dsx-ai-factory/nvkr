// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build linux

package pipeline

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/internal/transportarchive"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
)

func TestSourceSeedOwnerBuild(t *testing.T) {
	for _, submodules := range []bool{false, true} {
		for _, scenario := range []string{"valid", "cached", "cached carrier drift", "closure drift", "tree mismatch", "pinned tree mismatch", "descriptor drift", "populated gitlink", "ordinary corrupt HEAD", "corrupt object", "object alternates", "no git", "canceled"} {
			name := scenario + "/plain"
			if submodules {
				name = scenario + "/submodules"
			}
			t.Run(name, func(t *testing.T) {
				fetch, dir, opts := pristineClosureFixture(t)
				if submodules {
					fetch, dir, opts = submoduleClosureFixture(t)
				}
				fetch.VendorSpecDigest, _ = fetchVendorSpecDigest(fetch)
				if err := ensureSourceClosure(fetch, dir, opts, nil); err != nil {
					t.Fatal(err)
				}
				build := completeTestBuild(ir.Node{ID: "build", Kind: ir.KindBuild, Component: "fixture", Platform: "linux/" + runtime.GOARCH}, fetch)
				before, err := materializeSource(build, opts)
				if err != nil {
					t.Fatal(err)
				}
				defer before.cleanup()
				t.Chdir(filepath.Dir(opts.SourceRoot))
				member := filepath.Join("src", fetch.Dest)
				if err := transportarchive.PackSourceSeed(t.Context(), "seed.tar", ".", member); err != nil {
					t.Fatal(err)
				}
				if err := os.Rename(member, filepath.Join(t.TempDir(), "original")); err != nil {
					t.Fatal(err)
				}
				if err := transportarchive.Unpack(t.Context(), "seed.tar", ".", []string{member}); err != nil {
					t.Fatal(err)
				}
				write := func(path, content string) {
					t.Helper()
					if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, path)), 0755); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(filepath.Join(dir, path), []byte(content), 0644); err != nil {
						t.Fatal(err)
					}
				}
				want := e.CodeBuildFailed
				var progress bytes.Buffer
				switch scenario {
				case "valid":
					want = ""
				case "cached", "cached carrier drift":
					want = ""
					opts.sources = newPreparedSourceCache()
					opts.progress = &progressSink{w: &progress}
					defer opts.sources.close()
					build.SourceReadOnly, build.WriteDir = true, "out"
				case "closure drift":
					write("input", "changed")
				case "tree mismatch":
					build.SourceTreeHash = "1111111111111111111111111111111111111111"
				case "pinned tree mismatch":
					build.SourceTreeHash = "1111111111111111111111111111111111111111"
					path, err := sourceReceiptPath(opts.SourceRoot, fetch.Dest)
					if err != nil {
						t.Fatal(err)
					}
					receipt, _, err := readSourceReceiptContext(t.Context(), path)
					if err != nil {
						t.Fatal(err)
					}
					receipt.TreeHash = build.SourceTreeHash
					if err := writeSourceReceiptContext(t.Context(), path, receipt); err != nil {
						t.Fatal(err)
					}
				case "descriptor drift":
					write(".gitmodules", "[submodule \"evil\"]\n path = evil\n")
					want = e.CodeEngineCapability
				case "populated gitlink":
					write("third-party/a/unexpected", "not omitted")
					if submodules {
						want = e.CodeEngineCapability
					}
				case "ordinary corrupt HEAD":
					write(".git/HEAD", "invalid HEAD\n")
					want = e.CodeEngineCapability
				case "object alternates":
					write(".git/objects/info/alternates", "/untrusted\n")
				case "no git":
					t.Setenv("PATH", t.TempDir())
					want = e.CodeEngineCapability
				case "corrupt object":
					object := filepath.Join(".git/objects", fetch.Commit[:2], fetch.Commit[2:])
					// Git objects retain their read-only mode through seed transport.
					if err := os.Chmod(filepath.Join(dir, object), 0644); err != nil {
						t.Fatal(err)
					}
					write(object, "corrupt")
				case "canceled":
					ctx, cancel := context.WithCancel(t.Context())
					cancel()
					opts.Ctx = ctx
					want = e.CodeTimeout
				}
				for range 2 {
					after, err := materializeSource(build, opts)
					if want != "" {
						if after != nil || code(err) != want {
							t.Fatalf("snapshot=%v error=%v, want %s", after, err, want)
						}
						break
					}
					if err != nil {
						t.Fatal(err)
					}
					if before.InputDigest != after.InputDigest {
						t.Fatalf("transport changed source identity: %s != %s", before.InputDigest, after.InputDigest)
					}
					if _, err := os.Lstat(filepath.Join(after.Dir, ".git")); !os.IsNotExist(err) {
						t.Fatalf("private build snapshot exposes Git metadata: %v", err)
					}
					after.cleanup()
					if scenario == "cached carrier drift" {
						write("input", "changed after cache admission")
						want = e.CodeBuildFailed
					}
					if _, err := os.Lstat(filepath.Join(dir, ".git/HEAD")); !os.IsNotExist(err) {
						t.Fatalf("build modified shared seed metadata: %v", err)
					}
				}
				if scenario == "cached" && strings.Count(progress.String(), "source preparation complete in ") != 2 {
					t.Fatalf("each materialization must report its total, including cache reuse: %s", progress.String())
				}
			})
		}
	}
}
