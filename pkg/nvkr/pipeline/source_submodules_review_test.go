// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/internal/transportarchive"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
)

func TestSubmoduleTransportedOmissions(t *testing.T) {
	for _, state := range []string{"unused", "used", "missing descriptor", "changed paths", "malformed descriptor", "empty directory", "populated directory", "symlink"} {
		for _, cached := range []bool{false, true} {
			t.Run(state+"/cached="+strconv.FormatBool(cached), func(t *testing.T) {
				fetch, dir, opts := submoduleClosureFixture(t)
				if err := ensureSourceClosure(fetch, dir, opts, nil); err != nil {
					t.Fatal(err)
				}
				original := filepath.Dir(opts.SourceRoot)
				archive := filepath.Join(original, "source.tar")
				member := filepath.Join("src", fetch.Dest)
				if err := transportarchive.Pack(t.Context(), archive, original, []string{member}); err != nil {
					t.Fatal(err)
				}
				if err := os.Rename(dir, filepath.Join(t.TempDir(), "original")); err != nil {
					t.Fatal(err)
				}
				if err := transportarchive.Unpack(t.Context(), archive, original, []string{member}); err != nil {
					t.Fatal(err)
				}
				if _, err := os.Lstat(filepath.Join(dir, ".git")); !os.IsNotExist(err) {
					t.Fatalf("ordinary carrier retained Git: %v", err)
				}
				if cached {
					opts.sources = newPreparedSourceCache()
					defer opts.sources.close()
				}
				build := completeTestBuild(ir.Node{ID: "build", Kind: ir.KindBuild, Component: "fixture"}, fetch)
				var warning bytes.Buffer
				opts.Stderr = &warning
				for attempt := range 2 {
					warning.Reset()
					if attempt == 1 {
						switch state {
						case "used":
							build.Command = []string{"cat", "third-party/a/input"}
						case "missing descriptor":
							if err := os.Rename(filepath.Join(dir, ".gitmodules"), filepath.Join(t.TempDir(), "descriptor")); err != nil {
								t.Fatal(err)
							}
						case "changed paths", "malformed descriptor":
							raw := "[submodule \"z\"]\npath = third-party/z\n"
							if state == "malformed descriptor" {
								raw = "[invalid\n"
							}
							if err := os.WriteFile(filepath.Join(dir, ".gitmodules"), []byte(raw), 0644); err != nil {
								t.Fatal(err)
							}
						case "empty directory", "populated directory", "symlink":
							if err := os.MkdirAll(filepath.Join(dir, "third-party"), 0755); err != nil {
								t.Fatal(err)
							}
							if state == "symlink" {
								if err := os.Symlink("../input", filepath.Join(dir, "third-party/a")); err != nil {
									t.Fatal(err)
								}
							} else {
								if err := os.Mkdir(filepath.Join(dir, "third-party/a"), 0755); err != nil {
									t.Fatal(err)
								}
								if state == "populated directory" {
									if err := os.WriteFile(filepath.Join(dir, "third-party/a/input"), []byte("untrusted"), 0644); err != nil {
										t.Fatal(err)
									}
								}
							}
						}
					}
					snapshot, err := materializeSource(build, opts)
					if attempt == 0 || state == "unused" || state == "used" {
						if err != nil || snapshot == nil {
							t.Fatalf("transported omissions require a snapshot: %v / %v", snapshot, err)
						}
						defer snapshot.cleanup()
						for _, path := range []string{"third-party/a", "third-party/z"} {
							if _, err := os.Lstat(filepath.Join(snapshot.Dir, path)); !os.IsNotExist(err) {
								t.Fatalf("snapshot retained %s: %v", path, err)
							}
						}
						want := "source source@" + fetch.Commit + " has submodules third-party/a,third-party/z that are not fetched; their paths are omitted from the build\n"
						if warning.String() != want {
							t.Fatalf("warning = %q, want %q", warning.String(), want)
						}
					} else if code(err) != e.CodeEngineCapability || !strings.Contains(err.Error(), "third-party/a") || snapshot != nil || warning.Len() != 0 {
						t.Fatalf("invalid closure admission: snapshot=%v err=%v warning=%q", snapshot, err, warning.String())
					}
				}
			})
		}
	}
}

func TestSeedCarrierDescriptorPolicy(t *testing.T) {
	for _, state := range []string{"empty", "inert", "changed descriptor", "missing descriptor", "recorded paths changed", "populated gitlink", "closure drift"} {
		t.Run(state, func(t *testing.T) {
			fetch, dir, opts := submoduleClosureFixture(t)
			if state == "empty" {
				if err := os.WriteFile(filepath.Join(dir, ".gitmodules"), nil, 0644); err != nil {
					t.Fatal(err)
				}
				for _, args := range [][]string{{"update-index", "--force-remove", "third-party/a", "third-party/z"}, {"add", ".gitmodules"}, {"-c", "user.name=Test", "-c", "user.email=test@example.test", "-c", "commit.gpgsign=false", "commit", "-qm", "empty descriptor"}} {
					sourceFixtureGit(t, dir, args...)
				}
				var err error
				fetch.Commit, err = gitOut(t.Context(), dir, "rev-parse", "HEAD")
				if err != nil {
					t.Fatal(err)
				}
				fetch.TreeHash, err = gitOut(t.Context(), dir, "rev-parse", "HEAD^{tree}")
				if err != nil {
					t.Fatal(err)
				}
			}
			if err := ensureSourceClosure(fetch, dir, opts, nil); err != nil {
				t.Fatal(err)
			}
			receiptPath, _ := sourceReceiptPath(opts.SourceRoot, fetch.Dest)
			receipt, exists, err := readSourceReceiptContext(t.Context(), receiptPath)
			if err != nil || !exists {
				t.Fatalf("receipt: %t / %v", exists, err)
			}
			original := filepath.Dir(opts.SourceRoot)
			archive := filepath.Join(original, "seed.tar")
			member := filepath.Join("src", fetch.Dest)
			if err := transportarchive.PackSourceSeed(t.Context(), archive, original, member); err != nil {
				t.Fatal(err)
			}
			metadataRoot := filepath.Join(t.TempDir(), "pinned")
			if err := os.Rename(dir, metadataRoot); err != nil {
				t.Fatal(err)
			}
			if err := transportarchive.Unpack(t.Context(), archive, original, []string{member}); err != nil {
				t.Fatal(err)
			}
			for _, path := range []string{"HEAD", "index"} {
				if _, err := os.Lstat(filepath.Join(dir, ".git", path)); !os.IsNotExist(err) {
					t.Fatalf("carrier retained %s: %v", path, err)
				}
			}
			// Ordinary reuse must still refuse this incomplete checkout.
			if err := verifyRestoredClosure(t.Context(), fetch, dir, receipt.VendorSpecDigest, receipt); code(err) != e.CodeEngineCapability {
				t.Fatalf("ordinary reuse accepted seed metadata: %v", err)
			}
			want, named := e.Code(""), ""
			switch state {
			case "changed descriptor":
				if err := os.WriteFile(filepath.Join(dir, ".gitmodules"), nil, 0644); err != nil {
					t.Fatal(err)
				}
				want, named = e.CodeEngineCapability, ".gitmodules"
			case "missing descriptor":
				if err := os.Rename(filepath.Join(dir, ".gitmodules"), filepath.Join(t.TempDir(), "descriptor")); err != nil {
					t.Fatal(err)
				}
				want, named = e.CodeEngineCapability, ".gitmodules"
			case "recorded paths changed":
				receipt.IgnoredSubmodules = nil
				want, named = e.CodeEngineCapability, "third-party/a"
			case "populated gitlink":
				if err := os.MkdirAll(filepath.Join(dir, "third-party/a"), 0755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "third-party/a/input"), []byte("untrusted"), 0644); err != nil {
					t.Fatal(err)
				}
				want, named = e.CodeEngineCapability, "third-party/a"
			case "closure drift":
				if err := os.WriteFile(filepath.Join(dir, "input"), []byte("changed"), 0644); err != nil {
					t.Fatal(err)
				}
				want, named = e.CodeFetchFailed, fetch.Dest
			}
			err = verifySeedClosure(t.Context(), fetch, dir, receipt.VendorSpecDigest, receipt, filepath.Join(metadataRoot, ".git"))
			if want == "" {
				if err != nil {
					t.Fatal(err)
				}
			} else if code(err) != want || !strings.Contains(err.Error(), named) {
				t.Fatalf("seed policy: %v, want %s naming %s", err, want, named)
			}
		})
	}
}
