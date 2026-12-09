// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build linux

package pipeline

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dsx-ai-factory/nvkr/internal/transportarchive"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
	"golang.org/x/sys/unix"
)

func TestSourceSeedOwnerBuild(t *testing.T) {
	for _, submodules := range []bool{false, true} {
		for _, scenario := range []string{"valid", "cached", "cached carrier drift", "closure drift", "tree mismatch", "pinned tree mismatch", "descriptor drift", "populated gitlink", "ordinary corrupt HEAD", "corrupt object", "object alternates", "no git", "stalled git", "canceled"} {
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
				var stalledParent context.Context
				var stalledPID string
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
				case "stalled git":
					original := sourceFetchAttemptTimeout
					sourceFetchAttemptTimeout = 2 * time.Second
					t.Cleanup(func() { sourceFetchAttemptTimeout = original })
					tools := t.TempDir()
					stalledPID = filepath.Join(tools, "pid")
					script := fmt.Sprintf("#!/bin/sh\nprintf '%%s' \"$$\" > %q\nexec /bin/sleep 30\n", stalledPID)
					if err := os.WriteFile(filepath.Join(tools, "git"), []byte(script), 0700); err != nil {
						t.Fatal(err)
					}
					t.Setenv("PATH", tools+string(os.PathListSeparator)+os.Getenv("PATH"))
					ctx, cancel := context.WithCancel(t.Context())
					defer cancel()
					// The caller has no deadline. This watchdog only bounds a broken implementation.
					watchdog := time.AfterFunc(5*time.Second, cancel)
					defer watchdog.Stop()
					opts.Ctx, stalledParent = ctx, ctx
					want = e.CodeTimeout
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
					if stalledPID != "" {
						if err := os.Remove(stalledPID); err != nil && !os.IsNotExist(err) {
							t.Fatal(err)
						}
					}
					after, err := materializeSource(build, opts)
					if stalledParent != nil {
						if stalledParent.Err() != nil || !errors.Is(err, context.DeadlineExceeded) {
							t.Fatalf("seed must time out independently of its live parent: parent=%v error=%v", stalledParent.Err(), err)
						}
						raw, readErr := os.ReadFile(stalledPID)
						if readErr != nil {
							t.Fatalf("stalled Git never started: %v", readErr)
						}
						pid, parseErr := strconv.Atoi(string(raw))
						if parseErr != nil || pid <= 0 {
							t.Fatalf("invalid Git PID %q: %v", raw, parseErr)
						}
						if err := unix.Kill(pid, 0); !errors.Is(err, unix.ESRCH) {
							t.Fatalf("stalled Git was not reaped: %v", err)
						}
					}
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
				if scenario == "cached" && (strings.Count(progress.String(), "source preparation complete in ") != 2 ||
					strings.Count(progress.String(), "reused the run's exact verified private snapshot") != 1) {
					t.Fatalf("each materialization must report its total, including cache reuse: %s", progress.String())
				}
			})
		}
	}
}
