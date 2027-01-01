// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/sourceinput"
)

func TestLocalRunSeedWaiterCancellation(t *testing.T) {
	pin, remote, _ := pristineClosureFixture(t)
	t.Chdir(t.TempDir())
	tools := t.TempDir()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	started, release, counter := filepath.Join(tools, "started"), filepath.Join(tools, "release"), filepath.Join(tools, "fetches")
	script := fmt.Sprintf("#!/bin/sh\nfor arg do\n if [ \"$arg\" = fetch ]; then\n printf 'fetch\\n' >> %q\n : > %q\n while [ ! -f %q ]; do sleep 0.01; done\n fi\ndone\nexec %q \"$@\"\n", counter, started, release, git)
	if err := os.WriteFile(filepath.Join(tools, "git"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", tools+string(os.PathListSeparator)+os.Getenv("PATH"))
	session, err := NewLocalNodeSession(t.Context(), ".nvkr/run")
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	node := testFetchNode("fetch-source", remote, pin.Commit, pin.TreeHash, "source", "", "")
	execute := func(ctx context.Context, owner string) error {
		_, err := session.ExecNode(node, RunOptions{Ctx: ctx, Launch: true, SourceRoot: ".nvkr/run/" + owner + "/src", Stdout: io.Discard, Stderr: io.Discard})
		return err
	}
	owner := make(chan error, 1)
	go func() { owner <- execute(ctx, "owner") }()
	for {
		if _, err := os.Stat(started); err == nil {
			break
		}
		select {
		case err := <-owner:
			t.Fatalf("acquisition ended before waiter: %v", err)
		case <-ctx.Done():
			t.Fatal("acquisition did not start")
		case <-time.After(10 * time.Millisecond):
		}
	}
	waiter, cancelWaiter := context.WithCancel(ctx)
	defer cancelWaiter()
	waiting := make(chan error, 1)
	go func() { waiting <- execute(waiter, "waiter") }()
	// Ensure the waiter was admitted before canceling it, while the acquisition
	// is still blocked. It must return without canceling the owner or fetching.
	for {
		session.state.mu.Lock()
		active := len(session.state.calls)
		session.state.mu.Unlock()
		if active == 2 {
			break
		}
		select {
		case err := <-waiting:
			t.Fatalf("waiter returned before cancellation: %v", err)
		case <-ctx.Done():
			t.Fatal("waiter was not admitted")
		case <-time.After(time.Millisecond):
		}
	}
	cancelWaiter()
	select {
	case err := <-waiting:
		if code(err) != e.CodeTimeout {
			t.Fatalf("waiter error=%v, want timeout", err)
		}
	case <-ctx.Done():
		t.Fatal("waiter did not cancel independently")
	}
	if err := os.WriteFile(release, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := <-owner; err != nil {
		t.Fatal(err)
	}
	if err := execute(ctx, "later"); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(counter)
	if err != nil || strings.Count(string(raw), "fetch\n") != 1 {
		t.Fatalf("waiter affected acquisition: %q: %v", raw, err)
	}
	// A distinct session must acquire its own seed even in the same workspace.
	session.Close()
	session, err = NewLocalNodeSession(t.Context(), ".nvkr/run")
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	if err := execute(ctx, "next-run"); err != nil {
		t.Fatal(err)
	}
	raw, err = os.ReadFile(counter)
	if err != nil || strings.Count(string(raw), "fetch\n") != 2 {
		t.Fatalf("sessions shared acquisition: %q: %v", raw, err)
	}
}

func TestLocalRunSeedFailureIsolationAndPreparedExclusion(t *testing.T) {
	for _, prepared := range []bool{false, true} {
		t.Run(fmt.Sprint(prepared), func(t *testing.T) {
			pin, remote, _ := pristineClosureFixture(t)
			t.Chdir(t.TempDir())
			session, err := NewLocalNodeSession(t.Context(), ".nvkr/run")
			if err != nil {
				t.Fatal(err)
			}
			defer session.Close()
			tools := t.TempDir()
			git, err := exec.LookPath("git")
			if err != nil {
				t.Fatal(err)
			}
			counter := filepath.Join(tools, "fetches")
			script := fmt.Sprintf("#!/bin/sh\nfor arg do\n [ \"$arg\" != fetch ] || printf 'fetch\\n' >> %q\ndone\nexec %q \"$@\"\n", counter, git)
			if err := os.WriteFile(filepath.Join(tools, "git"), []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", tools+string(os.PathListSeparator)+os.Getenv("PATH"))
			bad := testFetchNode("fetch-bad", remote, strings.Repeat("c", 40), pin.TreeHash, "source", "", "")
			if prepared {
				bad.SourcePreparation = &sourceinput.Preparation{Submodules: []sourceinput.Material{{Path: "child", Repo: "https://example.test/child", Commit: pin.Commit, TreeHash: pin.TreeHash}}}
				bad.SourcePreparationDigest, err = sourceinput.Digest(bad.SourcePreparation)
				if err != nil {
					t.Fatal(err)
				}
			}
			for i := range 2 {
				_, err := session.ExecNode(bad, RunOptions{Ctx: t.Context(), Launch: true, SourceRoot: fmt.Sprintf(".nvkr/run/bad-%d/src", i)})
				if code(err) != e.CodeFetchFailed {
					t.Fatalf("failed acquisition %d: %v, want fetch-failed", i, err)
				}
			}
			wantEntries, wantFetches := 1, 2 // Failed key plus successful unrelated key.
			if prepared {
				wantEntries, wantFetches = 0, 3 // Prepared acquisitions never enter the seed map.
			}
			if len(session.state.localSeeds.entries) != wantEntries {
				t.Fatalf("seed entries=%d, want %d", len(session.state.localSeeds.entries), wantEntries)
			}
			good := testFetchNode("fetch-good", remote, pin.Commit, pin.TreeHash, "source", "", "")
			if _, err := session.ExecNode(good, RunOptions{Ctx: t.Context(), Launch: true, SourceRoot: ".nvkr/run/good/src"}); err != nil {
				t.Fatalf("failed key poisoned another key: %v", err)
			}
			raw, err := os.ReadFile(counter)
			if err != nil || strings.Count(string(raw), "fetch\n") != wantFetches {
				t.Fatalf("fetches=%q, want %d: %v", raw, wantFetches, err)
			}
		})
	}
}

func TestLocalRunSeedCloseReportsFailureAndContinuesCleanup(t *testing.T) {
	pin, remote, _ := pristineClosureFixture(t)
	t.Chdir(t.TempDir())
	session, err := NewLocalNodeSession(t.Context(), ".nvkr/run")
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	node := testFetchNode("fetch-source", remote, pin.Commit, pin.TreeHash, "source", "", "")
	if _, err := session.ExecNode(node, RunOptions{Ctx: t.Context(), Launch: true, SourceRoot: ".nvkr/run/consumer/src"}); err != nil {
		t.Fatal(err)
	}
	seed := session.state.localSeeds.entries[SourceSeedKeyFor(node)]
	// os.Root.Close is idempotent. Closing the cleanup parent instead makes
	// RemoveAll fail with a real closed-descriptor error.
	if err := seed.parent.Close(); err != nil {
		t.Fatal(err)
	}
	node.Repo += "/."
	if _, err := session.ExecNode(node, RunOptions{Ctx: t.Context(), Launch: true, SourceRoot: ".nvkr/run/other/src"}); err != nil {
		t.Fatal(err)
	}
	other := session.state.localSeeds.entries[SourceSeedKeyFor(node)]
	first := session.CloseWithError()
	if code(first) != e.CodeVerifyFailed || session.CloseWithError() != first {
		t.Fatalf("session lost its cleanup error: %v", first)
	}
	if _, err := os.Lstat(other.root); !os.IsNotExist(err) {
		t.Fatalf("close error stopped remaining seed cleanup: %v", err)
	}
}

func TestLocalRunFetchOnce(t *testing.T) {
	for _, jobs := range []int{1, 6} {
		t.Run(fmt.Sprint(jobs), func(t *testing.T) {
			pin, remote, _ := pristineClosureFixture(t)
			t.Chdir(t.TempDir())
			work, tools := ".nvkr/run", t.TempDir()
			git, err := exec.LookPath("git")
			if err != nil {
				t.Fatal(err)
			}
			counter := filepath.Join(tools, "fetches")
			// Count only remote fetch commands, with an append safe across children.
			script := fmt.Sprintf("#!/bin/sh\nfor arg do\n if [ \"$arg\" = fetch ]; then printf 'fetch\\n' >> %q; fi\ndone\nexec %q \"$@\"\n", counter, git)
			if err := os.WriteFile(filepath.Join(tools, "git"), []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", tools+string(os.PathListSeparator)+os.Getenv("PATH"))
			session, err := NewLocalNodeSession(t.Context(), work)
			if err != nil {
				t.Fatal(err)
			}
			defer session.Close()
			var wg sync.WaitGroup
			failures := make(chan error, 6)
			for batch := 0; batch < 6; batch += jobs {
				for i := batch; i < batch+jobs; i++ {
					wg.Go(func() {
						node := testFetchNode(fmt.Sprintf("fetch-%d", i), remote, pin.Commit, pin.TreeHash, "source", "", "")
						_, err := session.ExecNode(node, RunOptions{Ctx: t.Context(), Launch: true, SourceRoot: filepath.Join(work, fmt.Sprint(i), "src"), Stdout: io.Discard, Stderr: io.Discard})
						failures <- err
					})
				}
				wg.Wait()
			}
			close(failures)
			for err := range failures {
				if err != nil {
					t.Fatal(err)
				}
			}
			raw, err := os.ReadFile(counter)
			if err != nil {
				t.Fatal(err)
			}
			count := strings.Count(string(raw), "fetch\n")
			t.Logf("jobs=%d, components=6, remote fetches=%d", jobs, count)
			if count != 1 {
				t.Fatalf("remote fetches=%d, want 1", count)
			}
		})
	}
}

func TestLocalRunSeedCancellation(t *testing.T) {
	for _, closeOwner := range []bool{false, true} {
		t.Run(fmt.Sprintf("close-owner=%t", closeOwner), func(t *testing.T) {
			t.Chdir(t.TempDir())
			tools := t.TempDir()
			git, err := exec.LookPath("git")
			if err != nil {
				t.Fatal(err)
			}
			started := filepath.Join(tools, "started")
			script := fmt.Sprintf("#!/bin/sh\nfor arg do\n if [ \"$arg\" = fetch ]; then : > %q; exec sleep 600; fi\ndone\nexec %q \"$@\"\n", started, git)
			if err := os.WriteFile(filepath.Join(tools, "git"), []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", tools+string(os.PathListSeparator)+os.Getenv("PATH"))
			session, err := NewLocalNodeSession(t.Context(), ".nvkr/run")
			if err != nil {
				t.Fatal(err)
			}
			defer session.Close()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			node := testFetchNode("fetch-source", "https://example.invalid/source", testSourceCommit, testSourceTree, "source", "", "")
			const consumers = 4
			result := make(chan error, consumers)
			go func() {
				_, err := session.ExecNode(node, RunOptions{Ctx: ctx, Launch: true, SourceRoot: ".nvkr/run/consumer/src", Stdout: io.Discard, Stderr: io.Discard})
				result <- err
			}()
			deadline := time.After(30 * time.Second)
			for {
				if _, err := os.Stat(started); err == nil {
					break
				}
				select {
				case err := <-result:
					t.Fatalf("fetch returned before cancellation: %v", err)
				case <-deadline:
					t.Fatal("fetch did not start")
				case <-time.After(10 * time.Millisecond):
				}
			}
			for i := 1; i < consumers; i++ {
				go func() {
					_, err := session.ExecNode(node, RunOptions{Ctx: ctx, Launch: true, SourceRoot: fmt.Sprintf(".nvkr/run/waiter-%d/src", i), Stdout: io.Discard, Stderr: io.Discard})
					result <- err
				}()
			}
			for {
				session.state.mu.Lock()
				active := len(session.state.calls)
				session.state.mu.Unlock()
				if active == consumers {
					break
				}
				select {
				case <-deadline:
					t.Fatal("seed waiters were not admitted")
				case <-time.After(time.Millisecond):
				}
			}
			if closeOwner {
				session.Close()
			} else {
				cancel()
			}
			for range consumers {
				select {
				case err := <-result:
					if code(err) != e.CodeTimeout {
						t.Fatalf("code=%s, want timeout: %v", code(err), err)
					}
				case <-time.After(30 * time.Second):
					t.Fatal("source fetch or waiter did not join")
				}
			}
			if err := session.CloseWithError(); err != nil {
				t.Fatal(err)
			}
			paths, err := filepath.Glob(".nvkr/run/.source-seed-*")
			if err != nil || len(paths) != 0 {
				t.Fatalf("canceled Run retained seeds: %v: %v", paths, err)
			}
		})
	}
}

func TestLocalRunSeedNeverFallsBackAfterRestoration(t *testing.T) {
	for _, wrongHead := range []bool{false, true} {
		t.Run(fmt.Sprintf("wrong-head=%t", wrongHead), func(t *testing.T) {
			pin, remote, _ := pristineClosureFixture(t)
			t.Chdir(t.TempDir())
			tools := t.TempDir()
			git, err := exec.LookPath("git")
			if err != nil {
				t.Fatal(err)
			}
			counter := filepath.Join(tools, "fetches")
			script := fmt.Sprintf(`#!/bin/sh
consumer=false
query=false
for arg do
 last=$arg
 case "$arg" in
  */consumer/src/source) consumer=true ;;
  rev-parse) query=true ;;
  fetch) printf 'fetch\n' >> %q ;;
 esac
done
if $consumer && $query && [ "$last" = HEAD ]; then
 if %t; then printf '0000000000000000000000000000000000000000\n'; exit 0; fi
 exit 128
fi
exec %q "$@"
`, counter, wrongHead, git)
			if err := os.WriteFile(filepath.Join(tools, "git"), []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", tools+string(os.PathListSeparator)+os.Getenv("PATH"))
			session, err := NewLocalNodeSession(t.Context(), ".nvkr/run")
			if err != nil {
				t.Fatal(err)
			}
			defer session.Close()
			node := testFetchNode("fetch-source", remote, pin.Commit, pin.TreeHash, "source", "", "")
			_, err = session.ExecNode(node, RunOptions{Ctx: t.Context(), Launch: true, SourceRoot: ".nvkr/run/consumer/src", Stdout: io.Discard, Stderr: io.Discard})
			want := e.CodeVerifyFailed
			if !wrongHead {
				// Local Git's submodule policy also queries HEAD. A failed
				// policy query retains its owning capability code.
				want = e.CodeEngineCapability
			}
			if code(err) != want {
				t.Fatalf("code=%s, want %s: %v", code(err), want, err)
			}
			raw, err := os.ReadFile(counter)
			if err != nil || strings.Count(string(raw), "fetch\n") != 1 {
				t.Fatalf("fallback fetched again: %q: %v", raw, err)
			}
		})
	}
}

func TestLocalRunSeedTampering(t *testing.T) {
	for _, scenario := range []string{"tracked bytes", "tree pin", "missing objects", "symlink seed", "symlink parent", "symlink metadata", "public seed", "missing receipt", "corrupt receipt", "symlink receipt"} {
		t.Run(scenario, func(t *testing.T) {
			pin, remote, _ := pristineClosureFixture(t)
			t.Chdir(t.TempDir())
			session, err := NewLocalNodeSession(t.Context(), ".nvkr/run")
			if err != nil {
				t.Fatal(err)
			}
			defer session.Close()
			node := testFetchNode("fetch-first", remote, pin.Commit, pin.TreeHash, "source", "", "")
			opts := RunOptions{Ctx: t.Context(), Launch: true, SourceRoot: ".nvkr/run/first/src", Stdout: io.Discard, Stderr: io.Discard}
			if _, err := session.ExecNode(node, opts); err != nil {
				t.Fatal(err)
			}
			seed := session.state.localSeeds.entries[SourceSeedKeyFor(node)]
			source := filepath.Join(seed.root, "src", "source")
			switch scenario {
			case "tracked bytes":
				err = os.WriteFile(filepath.Join(source, "input"), []byte("tampered"), 0644)
			case "tree pin":
				seed.instruction.TreeHash = strings.Repeat("a", 40)
			case "missing objects":
				err = os.RemoveAll(filepath.Join(source, ".git", "objects"))
			case "symlink seed":
				err = os.Rename(source, source+"-original")
				if err == nil {
					err = os.Symlink("source-original", source)
				}
			case "symlink parent", "symlink metadata":
				path := filepath.Join(seed.root, "src")
				if scenario == "symlink metadata" {
					path = filepath.Join(source, ".git")
				}
				err = os.Rename(path, path+"-original")
				if err == nil {
					err = os.Symlink(filepath.Base(path)+"-original", path)
				}
			case "public seed":
				err = os.Chmod(seed.root, 0755)
			case "missing receipt", "corrupt receipt", "symlink receipt":
				var path string
				path, err = sourceReceiptPath(filepath.Join(seed.root, "src"), "source")
				if err == nil {
					switch scenario {
					case "missing receipt":
						err = os.Remove(path)
					case "corrupt receipt":
						err = os.WriteFile(path, []byte("invalid receipt"), 0600)
					case "symlink receipt":
						err = os.Rename(path, path+"-original")
						if err == nil {
							err = os.Symlink(filepath.Base(path)+"-original", path)
						}
					}
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			// Make remote fallback impossible even if a later fetch were attempted.
			if err := os.Rename(remote, remote+"-unavailable"); err != nil {
				t.Fatal(err)
			}
			opts.SourceRoot = ".nvkr/run/second/src"
			_, err = session.ExecNode(node, opts)
			if code(err) != e.CodeVerifyFailed {
				t.Fatalf("code=%s, want %s: %v", code(err), e.CodeVerifyFailed, err)
			}
			t.Logf("%s refused with %s", scenario, code(err))
		})
	}
}

func TestLocalRunVendorsEachSpecification(t *testing.T) {
	pin, remote, _ := pristineClosureFixture(t)
	t.Chdir(t.TempDir())
	session, err := NewLocalNodeSession(t.Context(), ".nvkr/run")
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	runtime := filepath.Join(t.TempDir(), "runtime")
	script := `#!/bin/sh
[ "$1" = run ] || exit 0
source=
for arg do
 case "$arg" in *:/src) source=${arg%:/src} ;; esac
 last=$arg
done
[ -n "$source" ] || exit 1
printf '%s' "$last" > "$source/vendored"
`
	if err := os.WriteFile(runtime, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	closures := map[string]bool{}
	for i, specification := range []string{"a", "b", "a"} {
		node := testFetchNode(fmt.Sprintf("fetch-%d", i), remote, pin.Commit, pin.TreeHash, "source", "", "")
		node.VendorCmd = []string{"vendor", specification}
		node.VendorImage = "registry.example/vendor@sha256:" + strings.Repeat("c", 64)
		node.VendorSpecDigest = ""
		node.VendorSpecDigest, err = fetchVendorSpecDigest(node)
		if err != nil {
			t.Fatal(err)
		}
		root := fmt.Sprintf(".nvkr/run/%d/src", i)
		if _, err := session.ExecNode(node, RunOptions{Ctx: t.Context(), Launch: true, Runtime: runtime, SourceRoot: root, Stdout: io.Discard, Stderr: io.Discard}); err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(filepath.Join(root, "source", "vendored"))
		if err != nil || string(raw) != specification {
			t.Fatalf("vendor=%q want %q: %v", raw, specification, err)
		}
		path, err := sourceReceiptPath(root, node.Dest)
		if err != nil {
			t.Fatal(err)
		}
		receipt, exists, err := readSourceReceiptContext(t.Context(), path)
		if err != nil || !exists {
			t.Fatalf("receipt exists=%t: %v", exists, err)
		}
		closures[receipt.ClosureDigest] = true
		if i == 0 {
			if err := os.Rename(remote, remote+"-unavailable"); err != nil {
				t.Fatal(err)
			}
		}
	}
	if len(closures) != 2 {
		t.Fatalf("vendor closure count=%d, want 2", len(closures))
	}
	t.Log("three consumers ran their vendor commands; two specifications produced two distinct closures")
}
