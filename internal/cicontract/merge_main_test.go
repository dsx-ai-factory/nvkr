// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cicontract

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dsx-ai-factory/nvkr/internal/ownedcmd"
)

type mergeMainFixture struct {
	t               *testing.T
	root, upstream  string
	env             []string
	base, head, log string
}

func (f *mergeMainFixture) command(dir string, args ...string) (string, error) {
	f.t.Helper()
	ctx, cancel := context.WithTimeout(f.t.Context(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	cmd.Dir, cmd.Env = dir, f.env
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := ownedcmd.Run(ctx, cmd)
	return out.String(), err
}

func (f *mergeMainFixture) must(dir string, args ...string) string {
	f.t.Helper()
	out, err := f.command(dir, args...)
	if err != nil {
		f.t.Fatalf("%v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(out)
}

func (f *mergeMainFixture) write(dir, path, body string) {
	f.t.Helper()
	name := filepath.Join(dir, path)
	if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte(body), 0o700); err != nil {
		f.t.Fatal(err)
	}
}

func (f *mergeMainFixture) commit(dir, message string) {
	f.t.Helper()
	f.must(dir, "git", "add", "-A")
	f.must(dir, "git", "-c", "commit.gpgsign=false", "commit", "-m", message)
}

func newMergeMainFixture(t *testing.T, authoredConflict bool) *mergeMainFixture {
	t.Helper()
	for _, tool := range []string{"git", "bash", "jq", "ssh-keygen"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Fatal(err)
		}
	}
	scratch := t.TempDir()
	f := &mergeMainFixture{t: t, root: filepath.Join(scratch, "branch"), upstream: filepath.Join(scratch, "upstream"), log: filepath.Join(scratch, "make.log")}
	f.env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_TERMINAL_PROMPT=0", "MAKEFLAGS=-j8", "MFLAGS=-j8", "MAKELEVEL=4", "GNUMAKEFLAGS=-n", "MAKEOVERRIDES=ARGS=--continue", "NVKR_MERGE_TEST_LOG="+f.log)
	f.must(scratch, "git", "init", "-b", "main", f.upstream)
	f.must(f.upstream, "git", "config", "user.name", "Merge Fixture")
	f.must(f.upstream, "git", "config", "user.email", "fixture@example.invalid")
	f.write(f.upstream, "scripts/merge-main.sh", string(readFile(t, "../../scripts/merge-main.sh")))
	f.write(f.upstream, ".gitattributes", string(readFile(t, "../../.gitattributes")))
	f.write(f.upstream, "inputs/policies/ovn-producer-overlays.json", `{"overlays":[{"destination":"inputs/catalogs/test/variants/derived.json"}]}`)
	for _, path := range []string{".github/nvkr-test/manifest.json", ".github/nvkr-test/main-only.json", "inputs/catalogs/INDEX.md", "inputs/catalogs/test/variants/derived.json", "authored.txt"} {
		f.write(f.upstream, path, "ancestor\n")
	}
	f.commit(f.upstream, "ancestor")
	f.must(scratch, "git", "clone", "--quiet", f.upstream, f.root)
	f.must(f.root, "git", "checkout", "-b", "feature")
	// An unchanged main member deleted by the branch vanishes from the merge index.
	// Restoring the complete main baseline must discover it through --with-tree.
	if err := os.Remove(filepath.Join(f.root, ".github/nvkr-test/main-only.json")); err != nil {
		t.Fatal(err)
	}
	f.must(f.root, "git", "config", "user.name", "Merge Fixture")
	f.must(f.root, "git", "config", "user.email", "fixture@example.invalid")
	f.must(f.root, "git", "config", "url."+f.upstream+".insteadOf", "https://github.com/dsx-ai-factory/nvkr.git")
	key := filepath.Join(scratch, "signing-key")
	f.must(scratch, "ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", key)
	f.must(f.root, "git", "config", "gpg.format", "ssh")
	f.must(f.root, "git", "config", "user.signingkey", key)
	f.write(scratch, "allowed-signers", "fixture@example.invalid "+string(readFile(t, key+".pub")))
	f.must(f.root, "git", "config", "gpg.ssh.allowedSignersFile", filepath.Join(scratch, "allowed-signers"))
	for _, item := range []struct{ dir, side string }{{f.upstream, "main"}, {f.root, "feature"}} {
		for _, path := range []string{".github/nvkr-test/manifest.json", "inputs/catalogs/INDEX.md", "inputs/catalogs/test/variants/derived.json"} {
			f.write(item.dir, path, item.side+"\n")
		}
		f.write(item.dir, item.side+".txt", item.side+"\n")
		if authoredConflict {
			f.write(item.dir, "authored.txt", item.side+"\n")
		}
		f.commit(item.dir, item.side)
	}
	// A branch-only generated member must disappear when restoring main's full closure.
	f.write(f.root, ".github/nvkr-test/obsolete.json", "obsolete\n")
	f.commit(f.root, "branch-only member")
	f.base = f.must(f.upstream, "git", "rev-parse", "HEAD")
	f.head = f.must(f.root, "git", "rev-parse", "HEAD")
	bin := filepath.Join(scratch, "bin")
	f.write(bin, "make", `#!/usr/bin/env bash
set -euo pipefail
printf '%s\n' "$*" >> "$NVKR_MERGE_TEST_LOG"
test -z "$MAKEFLAGS"
test -z "$MFLAGS"
test -z "$MAKELEVEL"
test -z "$GNUMAKEFLAGS"
test -z "$MAKEOVERRIDES"
test "$1" = -j1
test "${NVKR_MERGE_TEST_FAIL:-}" != "$2"
case "$2" in
  producer-overlays-generate)
    test "$(cat .github/nvkr-test/manifest.json)" = main
    test "$(cat .github/nvkr-test/main-only.json)" = ancestor
    test ! -e .github/nvkr-test/obsolete.json
    printf 'derived\n' > inputs/catalogs/test/variants/derived.json ;;
  catalog-index-generate) printf 'index\n' > inputs/catalogs/INDEX.md ;;
  workflows-generate) cat main.txt feature.txt > .github/nvkr-test/manifest.json ;;
  workflows-check) test "$(cat .github/nvkr-test/manifest.json)" = $'main\nfeature' ;;
  *) exit 99 ;;
esac
`)
	f.env = append(f.env, "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return f
}

func (f *mergeMainFixture) run(args ...string) (string, error) {
	f.t.Helper()
	return f.command(f.root, append([]string{"bash", "scripts/merge-main.sh"}, args...)...)
}

func (f *mergeMainFixture) assertMerged() {
	f.t.Helper()
	parents := f.must(f.root, "git", "show", "-s", "--format=%P", "HEAD")
	if parents != f.head+" "+f.base {
		f.t.Fatalf("wrong merge parents: %s", parents)
	}
	commit := f.must(f.root, "git", "cat-file", "commit", "HEAD")
	if !strings.Contains(commit, "gpgsig -----BEGIN SSH SIGNATURE-----") || !strings.Contains(commit, "Signed-off-by: Merge Fixture <fixture@example.invalid>") {
		f.t.Fatal("missing signature or DCO", commit)
	}
	f.must(f.root, "git", "verify-commit", "HEAD")
	if subject := f.must(f.root, "git", "show", "-s", "--format=%s", "HEAD"); subject != "chore: merge upstream main into feature" {
		f.t.Fatal("non-conventional merge subject:", subject)
	}
	if strings.Contains(commit, "\n# Conflicts:") {
		f.t.Fatal("merge commit retained conflict comments", commit)
	}
	if status := f.must(f.root, "git", "status", "--porcelain"); status != "" {
		f.t.Fatal("dirty merge:", status)
	}
	if calls := string(readFile(f.t, f.log)); calls != "-j1 producer-overlays-generate\n-j1 catalog-index-generate\n-j1 workflows-generate\n-j1 workflows-check\n" {
		f.t.Fatal("wrong generation/check order:", calls)
	}
}

func TestMergeMainGeneratedConflicts(t *testing.T) {
	t.Parallel()
	f := newMergeMainFixture(t, false)
	// This destination exists only on the feature branch. The overlay owner needs
	// its prior typed document even though main's generated bundle is the reset base.
	f.write(f.root, "inputs/catalogs/test/variants/new.json", "new overlay\n")
	f.write(f.root, "inputs/policies/ovn-producer-overlays.json", `{"overlays":[{"destination":"inputs/catalogs/test/variants/derived.json"},{"destination":"inputs/catalogs/test/variants/new.json"}]}`)
	f.commit(f.root, "new overlay")
	f.head = f.must(f.root, "git", "rev-parse", "HEAD")
	if out, err := f.run(); err != nil {
		t.Fatal(err, out)
	}
	f.assertMerged()
	if got := string(readFile(t, filepath.Join(f.root, "inputs/catalogs/test/variants/new.json"))); got != "new overlay\n" {
		t.Fatal("branch-added overlay was lost", got)
	}
	before := f.must(f.root, "git", "rev-parse", "HEAD")
	if out, err := f.run(); err != nil || !strings.Contains(out, "Already contains") {
		t.Fatal(err, out)
	}
	if after := f.must(f.root, "git", "rev-parse", "HEAD"); before != after {
		t.Fatal("up-to-date branch gained a commit")
	}
}

func TestMergeMainAuthoredConflictResume(t *testing.T) {
	t.Parallel()
	f := newMergeMainFixture(t, true)
	if out, err := f.run(); err == nil || !strings.Contains(out, "NVKR-E-USAGE") || !strings.Contains(out, "authored.txt") {
		t.Fatal(err, out)
	}
	if _, err := os.Stat(f.log); !os.IsNotExist(err) {
		t.Fatal("generation ran before authored resolution")
	}
	f.write(f.root, "authored.txt", "manual resolution\n")
	f.must(f.root, "git", "add", "authored.txt")
	if out, err := f.run("--continue"); err != nil {
		t.Fatal(err, out)
	}
	f.assertMerged()
}

func TestMergeMainRefusesUnsafeStart(t *testing.T) {
	for _, scenario := range []string{"dirty", "untracked", "detached", "main", "fetch", "continue"} {
		t.Run(scenario, func(t *testing.T) {
			t.Parallel()
			f := newMergeMainFixture(t, false)
			var args []string
			switch scenario {
			case "dirty":
				f.write(f.root, "authored.txt", "unsaved\n")
			case "untracked":
				f.write(f.root, "untracked.txt", "unsaved\n")
			case "detached":
				f.must(f.root, "git", "checkout", "--detach")
			case "main":
				f.must(f.root, "git", "branch", "-m", "main-feature")
				f.must(f.root, "git", "checkout", "main")
			case "fetch":
				f.must(f.root, "git", "config", "--unset-all", "url."+f.upstream+".insteadOf")
				f.must(f.root, "git", "config", "url."+filepath.Join(f.root, "missing")+".insteadOf", "https://github.com/dsx-ai-factory/nvkr.git")
			case "continue":
				args = []string{"--continue"}
			}
			head := f.must(f.root, "git", "rev-parse", "HEAD")
			if out, err := f.run(args...); err == nil || !strings.Contains(out, "NVKR-E-USAGE") {
				t.Fatal(err, out)
			}
			if f.must(f.root, "git", "rev-parse", "HEAD") != head {
				t.Fatal("refused operation moved HEAD")
			}
			if _, err := os.Stat(f.log); !os.IsNotExist(err) {
				t.Fatal("refused operation ran generators")
			}
		})
	}
}

func TestMergeMainLeavesFailuresUncommitted(t *testing.T) {
	for _, target := range []string{"producer-overlays-generate", "catalog-index-generate", "workflows-generate", "workflows-check", "signing"} {
		t.Run(target, func(t *testing.T) {
			t.Parallel()
			f := newMergeMainFixture(t, false)
			if target == "signing" {
				f.must(f.root, "git", "config", "user.signingkey", filepath.Join(f.root, "absent-key"))
			} else {
				f.env = append(f.env, "NVKR_MERGE_TEST_FAIL="+target)
			}
			if out, err := f.run(); err == nil || !strings.Contains(out, "NVKR-E-USAGE") {
				t.Fatal(err, out)
			}
			if f.must(f.root, "git", "rev-parse", "HEAD") != f.head || f.must(f.root, "git", "rev-parse", "MERGE_HEAD") != f.base {
				t.Fatal("failure committed or lost merge state")
			}
			if target == "workflows-check" {
				f.env = append(f.env, "NVKR_MERGE_TEST_FAIL=")
				f.write(filepath.Dir(f.log), filepath.Base(f.log), "")
				if out, err := f.run("--continue"); err != nil {
					t.Fatal(err, out)
				}
				f.assertMerged()
			}
		})
	}
}
