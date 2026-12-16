// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cicontract

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"sigs.k8s.io/yaml"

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
    printf 'derived\n' > inputs/catalogs/test/variants/derived.json
    if [ "${NVKR_MERGE_TEST_YAML:-}" = 1 ]; then
      test "$(cat inputs/catalogs/test/variants/extra.yaml)" = 'name: main'
      printf 'name: derived\n' > inputs/catalogs/test/variants/extra.yaml
    fi ;;
  catalog-index-generate) printf 'index\n' > inputs/catalogs/INDEX.md ;;
  workflows-generate)
    cat main.txt feature.txt > .github/nvkr-test/manifest.json
    if [ "${NVKR_MERGE_TEST_NEW_MEMBER:-}" = 1 ]; then
      printf 'new member\n' > .github/nvkr-test/new.json
    fi ;;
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

func TestMergeMainCheckPipelinePaths(t *testing.T) {
	steps := readMergeGateJobs(t)["check-paths"].Steps
	i := slices.IndexFunc(steps, func(step mergeGateStep) bool { return step.ID == "changes" })
	if i < 0 {
		t.Fatal("missing merge gate changes step")
	}
	raw, ok := steps[i].With["filters"].(string)
	if !ok {
		t.Fatal("missing merge gate path filters")
	}
	var filters map[string][]string
	if err := yaml.Unmarshal([]byte(raw), &filters); err != nil {
		t.Fatal(err)
	}
	script := string(readFile(t, "../../scripts/merge-main.sh"))
	_, rest, found := strings.Cut(script, "local -a pipeline=(")
	body, _, closed := strings.Cut(rest, ")")
	if !found || !closed || len(filters["pipeline"]) == 0 {
		t.Fatal("missing pre-push array or pipeline filter")
	}
	var want []string
	for _, pattern := range filters["pipeline"] {
		want = append(want, "'"+pattern+"'")
	}
	if got := strings.Fields(body); !slices.Equal(got, want) {
		t.Fatalf("pre-push paths %v differ from merge gate pipeline %v", got, want)
	}
}

func TestMergeMainCheck(t *testing.T) {
	const catalog = "inputs/catalogs/test/registry.yaml"
	// change commits one upstream edit and returns its listed form.
	change := func(f *mergeMainFixture, path, body string) string {
		f.write(f.upstream, path, body)
		f.commit(f.upstream, "change "+path+" to "+strings.TrimSpace(body))
		return f.must(f.upstream, "git", "log", "-1", "--format=%h %s")
	}
	for _, tc := range []struct {
		name, failure string
		dirty         bool
		// setup changes upstream main and returns the commits the check must list.
		setup func(*mergeMainFixture) []string
	}{
		{name: "contains main"},
		{name: "docs only", dirty: true, setup: func(f *mergeMainFixture) []string {
			change(f, "docs/guide.md", "new\n")
			return nil
		}},
		{name: "catalog", failure: "run make merge-main", setup: func(f *mergeMainFixture) []string {
			return []string{change(f, catalog, "new\n")}
		}},
		{name: "generated output", failure: "run make merge-main", setup: func(f *mergeMainFixture) []string {
			return []string{change(f, ".github/nvkr-run-test/actions/build/action.yml", "new\n")}
		}},
		{name: "reverted change", failure: "run make merge-main", setup: func(f *mergeMainFixture) []string {
			added := change(f, catalog, "new\n")
			f.must(f.upstream, "git", "revert", "--no-edit", "HEAD")
			return []string{added, f.must(f.upstream, "git", "log", "-1", "--format=%h %s")}
		}},
		{name: "docs merge after inherited change", setup: func(f *mergeMainFixture) []string {
			// The docs branch forks before the pipeline change, so its merge differs from
			// its second parent on pipeline paths but not from its first parent.
			f.must(f.upstream, "git", "checkout", "-q", "-b", "docs")
			change(f, "docs/guide.md", "new\n")
			f.must(f.upstream, "git", "checkout", "-q", "main")
			change(f, catalog, "new\n")
			f.must(f.root, "git", "fetch", "-q", "origin", "main")
			f.must(f.root, "git", "merge", "--no-edit", "-s", "ours", "FETCH_HEAD")
			f.must(f.upstream, "git", "merge", "--no-ff", "--no-edit", "docs")
			return nil
		}},
		{name: "merge of pipeline branch", failure: "run make merge-main", setup: func(f *mergeMainFixture) []string {
			// A side-branch change merged with --no-ff lists both the change and the merge.
			f.must(f.upstream, "git", "checkout", "-q", "-b", "side")
			side := change(f, catalog, "new\n")
			f.must(f.upstream, "git", "checkout", "-q", "main")
			f.must(f.upstream, "git", "merge", "--no-ff", "--no-edit", "side")
			return []string{side, f.must(f.upstream, "git", "log", "-1", "--format=%h %s")}
		}},
		{name: "shallow history", failure: "shallow clone", setup: func(f *mergeMainFixture) []string {
			f.must(f.root, "git", "fetch", "-q", "--depth", "1", "origin", "main")
			return nil
		}},
		{name: "fetch failure", failure: "upstream fetch failed", setup: func(f *mergeMainFixture) []string {
			if err := os.Rename(f.upstream, f.upstream+"-offline"); err != nil {
				f.t.Fatal(err)
			}
			return nil
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newMergeMainFixture(t, false)
			// Start with main in the branch history but keep the feature tree distinct.
			f.must(f.root, "git", "fetch", "origin", "main")
			f.must(f.root, "git", "merge", "--no-edit", "-s", "ours", f.base)
			f.must(f.root, "git", "update-ref", "refs/worktree/nvkr-merge-main-base", f.base)
			var missing []string
			if tc.setup != nil {
				missing = tc.setup(f)
			}
			// "contains main" keeps upstream at the merged base to reach the already-integrated path.
			if _, err := os.Stat(f.upstream); err == nil && tc.name != "contains main" {
				f.write(f.upstream, "docs/notes.md", "notes\n")
				f.commit(f.upstream, "unrelated notes")
			}
			if tc.dirty {
				// The check must not require or touch a clean worktree.
				f.write(f.root, "authored.txt", "staged\n")
				f.must(f.root, "git", "add", "authored.txt")
				f.write(f.root, "feature.txt", "unstaged\n")
				f.write(f.root, "scratch.txt", "untracked\n")
			}
			snapshot := func() string {
				return strings.Join([]string{
					f.must(f.root, "git", "for-each-ref"), f.must(f.root, "git", "symbolic-ref", "HEAD"),
					f.must(f.root, "git", "rev-parse", "FETCH_HEAD"), f.must(f.root, "git", "status", "--porcelain", "--untracked-files=all"),
					f.must(f.root, "git", "diff"), f.must(f.root, "git", "diff", "--cached"),
				}, "\n")
			}
			before := snapshot()
			var untracked []byte
			if tc.dirty {
				untracked = readFile(t, filepath.Join(f.root, "scratch.txt"))
			}
			out, err := f.run("--check")
			if (err != nil) != (tc.failure != "") || !strings.Contains(out, tc.failure) ||
				(err != nil && !strings.Contains(out, "NVKR-E-USAGE")) {
				t.Fatalf("check: %v\n%s", err, out)
			}
			if tc.name == "contains main" && !strings.Contains(out, "Already contains upstream main") {
				t.Fatalf("check did not take the already-integrated path:\n%s", out)
			}
			var listed []string
			if _, list, found := strings.Cut(out, "affect generation:\n"); found {
				list, _, _ = strings.Cut(list, "NVKR-E-USAGE")
				listed = strings.Split(strings.TrimSpace(list), "\n")
			}
			slices.Sort(listed)
			slices.Sort(missing)
			if !slices.Equal(listed, missing) {
				t.Fatalf("listed commits %q, want %q:\n%s", listed, missing, out)
			}
			if snapshot() != before || (tc.dirty && string(readFile(t, filepath.Join(f.root, "scratch.txt"))) != string(untracked)) {
				t.Fatal("check changed refs, index or working tree")
			}
			if _, err := f.command(f.root, "git", "rev-parse", "--verify", "MERGE_HEAD"); err == nil {
				t.Fatal("check started a merge")
			}
			if _, err := os.Stat(f.log); !os.IsNotExist(err) {
				t.Fatal("check ran generators")
			}
		})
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
	f.env = append(f.env, "NVKR_MERGE_TEST_NEW_MEMBER=1")
	if out, err := f.run(); err != nil {
		t.Fatal(err, out)
	}
	f.assertMerged()
	if got := f.must(f.root, "git", "show", "HEAD:.github/nvkr-test/new.json"); got != "new member" {
		t.Fatal("newly generated member was not committed", got)
	}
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
	if got := f.must(f.root, "git", "show", "HEAD:authored.txt"); got != "manual resolution" {
		t.Fatal("manual resolution was not committed", got)
	}
}

func TestMergeMainRefusesUnsafeStart(t *testing.T) {
	for _, scenario := range []string{"dirty", "untracked", "detached", "main", "main tag collision", "fetch", "shallow", "continue"} {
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
			case "main", "main tag collision":
				f.must(f.root, "git", "branch", "-m", "main-feature")
				f.must(f.root, "git", "checkout", "main")
				if scenario == "main tag collision" {
					f.must(f.root, "git", "tag", "main")
				}
			case "fetch":
				f.must(f.root, "git", "config", "--unset-all", "url."+f.upstream+".insteadOf")
				f.must(f.root, "git", "config", "url."+filepath.Join(f.root, "missing")+".insteadOf", "https://github.com/dsx-ai-factory/nvkr.git")
			case "shallow":
				f.must(f.root, "git", "fetch", "-q", "--depth", "1", "origin", "main")
				// An unreachable upstream proves the refusal happens before the fetch.
				f.must(f.root, "git", "config", "--unset-all", "url."+f.upstream+".insteadOf")
				f.must(f.root, "git", "config", "url."+filepath.Join(f.root, "missing")+".insteadOf", "https://github.com/dsx-ai-factory/nvkr.git")
			case "continue":
				args = []string{"--continue"}
			}
			head := f.must(f.root, "git", "rev-parse", "HEAD")
			before := f.must(f.root, "git", "status", "--porcelain=v1", "--untracked-files=all")
			messages := map[string]string{
				"dirty":     "commit or set aside all tracked and untracked changes first",
				"untracked": "commit or set aside all tracked and untracked changes first",
				"detached":  "check out a named feature branch first",
				"main":      "refusing to merge into main", "main tag collision": "refusing to merge into main",
				"fetch": "upstream fetch failed", "shallow": "shallow clone", "continue": "no merge to continue",
			}
			if out, err := f.run(args...); err == nil || !strings.Contains(out, "NVKR-E-USAGE") || !strings.Contains(out, messages[scenario]) {
				t.Fatal(err, out)
			}
			if f.must(f.root, "git", "rev-parse", "HEAD") != head {
				t.Fatal("refused operation moved HEAD")
			}
			if _, err := os.Stat(f.log); !os.IsNotExist(err) {
				t.Fatal("refused operation ran generators")
			}
			if _, err := f.command(f.root, "git", "rev-parse", "--verify", "MERGE_HEAD"); err == nil {
				t.Fatal("refused operation started a merge")
			}
			if after := f.must(f.root, "git", "status", "--porcelain=v1", "--untracked-files=all"); before != after {
				t.Fatal("refused operation changed the original dirty state", before, after)
			}
			if scenario == "dirty" && string(readFile(t, filepath.Join(f.root, "authored.txt"))) != "unsaved\n" {
				t.Fatal("refused operation changed dirty file contents")
			}
		})
	}
}

func TestMergeMainResumeRejectsUntracked(t *testing.T) {
	t.Parallel()
	f := newMergeMainFixture(t, false)
	f.env = append(f.env, "NVKR_MERGE_TEST_FAIL=workflows-check")
	if out, err := f.run(); err == nil || !strings.Contains(out, "workflows-check failed") {
		t.Fatal(err, out)
	}
	f.write(f.root, ".github/nvkr-test/stray.txt", "keep unowned bytes\n")
	f.env = append(f.env, "NVKR_MERGE_TEST_FAIL=")
	before := string(readFile(t, f.log))
	if out, err := f.run("--continue"); err == nil || !strings.Contains(out, "set aside untracked files before continuing") {
		t.Fatal(err, out)
	}
	if string(readFile(t, f.log)) != before || f.must(f.root, "git", "rev-parse", "HEAD") != f.head {
		t.Fatal("unsafe continuation generated or committed")
	}
	if got := string(readFile(t, filepath.Join(f.root, ".github/nvkr-test/stray.txt"))); got != "keep unowned bytes\n" {
		t.Fatal("unowned file changed", got)
	}
}

func TestMergeMainProtectsIgnoredFiles(t *testing.T) {
	for _, stage := range []string{"merge", "restore"} {
		t.Run(stage, func(t *testing.T) {
			t.Parallel()
			f := newMergeMainFixture(t, stage == "restore")
			path := ".github/nvkr-test/main-only.json"
			if stage == "merge" {
				path = ".github/nvkr-test/ignored.json"
				f.write(f.upstream, path, "upstream bytes\n")
				f.commit(f.upstream, "track ignored path")
				f.base = f.must(f.upstream, "git", "rev-parse", "HEAD")
			}
			f.write(f.root, ".gitignore", path+"\n")
			f.commit(f.root, "ignore local file")
			f.head = f.must(f.root, "git", "rev-parse", "HEAD")
			var args []string
			if stage == "restore" {
				if out, err := f.run(); err == nil || !strings.Contains(out, "Hand-written conflicts") {
					t.Fatal(err, out)
				}
				f.write(f.root, "authored.txt", "manual resolution\n")
				f.must(f.root, "git", "add", "authored.txt")
				args = []string{"--continue"}
			}
			f.write(f.root, path, "preserve ignored bytes\n")
			if out, err := f.run(args...); err == nil || !strings.Contains(out, "ignored path obstructs") {
				t.Fatal(err, out)
			}
			if got := string(readFile(t, filepath.Join(f.root, path))); got != "preserve ignored bytes\n" {
				t.Fatal("ignored file was overwritten", got)
			}
			if f.must(f.root, "git", "rev-parse", "HEAD") != f.head {
				t.Fatal("ignored-file obstruction was committed")
			}
			if _, err := os.Stat(f.log); !os.IsNotExist(err) {
				t.Fatal("ignored-file obstruction reached generation")
			}
		})
	}
}

func TestMergeMainRejectsIgnoredGeneratedMember(t *testing.T) {
	t.Parallel()
	f := newMergeMainFixture(t, false)
	f.env = append(f.env, "NVKR_MERGE_TEST_NEW_MEMBER=1")
	path := ".github/nvkr-test/new.json"
	f.write(f.root, ".git/info/exclude", path+"\n")
	if out, err := f.run(); err == nil || !strings.Contains(out, "ignored generated output") {
		t.Fatal(err, out)
	}
	if f.must(f.root, "git", "rev-parse", "HEAD") != f.head {
		t.Fatal("merge committed without its ignored generated member")
	}
	if got := string(readFile(t, filepath.Join(f.root, path))); got != "new member\n" {
		t.Fatal("ignored generated member was not retained", got)
	}
}

func TestMergeMainAllowsIgnoredNeighbors(t *testing.T) {
	for _, tc := range []struct{ dir, ignored, tracked string }{
		{"build", "foo.o", "README.md"},
		{".github/nvkr-run-new", "manifest.json.lease", "bundle.json"},
	} {
		t.Run(tc.dir, func(t *testing.T) {
			t.Parallel()
			f := newMergeMainFixture(t, false)
			ignored, tracked := tc.dir+"/"+tc.ignored, tc.dir+"/"+tc.tracked
			f.write(f.upstream, tracked, "main member\n")
			f.commit(f.upstream, "new directory member")
			f.base = f.must(f.upstream, "git", "rev-parse", "HEAD")
			f.write(f.root, ".git/info/exclude", ignored+"\n")
			f.write(f.root, ignored, "local bytes\n")
			if out, err := f.run(); err != nil {
				t.Fatal(err, out)
			}
			f.assertMerged()
			if got := string(readFile(t, filepath.Join(f.root, ignored))); got != "local bytes\n" {
				t.Fatal("ignored neighbor changed", got)
			}
			if got := f.must(f.root, "git", "show", "HEAD:"+tracked); got != "main member" {
				t.Fatal("upstream member missing", got)
			}
			if _, err := f.command(f.root, "git", "ls-files", "--error-unmatch", "--", ignored); err == nil {
				t.Fatal("ignored neighbor was staged")
			}
		})
	}
}

func TestMergeMainPrunesIgnoredDirectories(t *testing.T) {
	t.Parallel()
	f := newMergeMainFixture(t, false)
	f.write(f.root, ".git/info/exclude", ".nvkr/\n")
	f.write(f.root, ".nvkr/cache/blob", "local cache\n")
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	f.env = append(f.env, "NVKR_MERGE_REAL_GIT="+realGit)
	// Reject a global file-by-file scan, or expansion of the unrelated cache.
	// This asserts pruning without a wall-clock threshold or a huge fixture.
	f.write(filepath.Join(filepath.Dir(f.root), "bin"), "git", `#!/usr/bin/env bash
set -euo pipefail
ignored=0 compact=0 pathspec=0 cache=0
for arg in "$@"; do
  case "$arg" in
    --ignored) ignored=1 ;;
    --directory) compact=1 ;;
    --) pathspec=1 ;;
    .nvkr|.nvkr/) cache=1 ;;
  esac
done
if [ "$ignored" = 1 ] && [ "$compact" = 0 ] && { [ "$pathspec" = 0 ] || [ "$cache" = 1 ]; }; then
  echo 'unrelated ignored cache was expanded' >&2
  exit 1
fi
exec "$NVKR_MERGE_REAL_GIT" "$@"
`)
	if out, err := f.run(); err != nil {
		t.Fatal(err, out)
	}
	f.assertMerged()
	if got := string(readFile(t, filepath.Join(f.root, ".nvkr/cache/blob"))); got != "local cache\n" {
		t.Fatal("ignored cache changed", got)
	}
}

func TestMergeMainProtectsIgnoredDirectoryCollisions(t *testing.T) {
	for _, tc := range []struct{ ignored, tracked string }{
		{"build/cache/blob", "build"},
		{"build/cache", "build/cache/member.json"},
	} {
		t.Run(tc.tracked, func(t *testing.T) {
			t.Parallel()
			f := newMergeMainFixture(t, false)
			f.write(f.upstream, tc.tracked, "main member\n")
			f.commit(f.upstream, "upstream directory collision")
			f.write(f.root, ".git/info/exclude", "build/\n")
			f.write(f.root, tc.ignored, "local bytes\n")
			if out, err := f.run(); err == nil || !strings.Contains(out, "ignored path obstructs") {
				t.Fatal(err, out)
			}
			if f.must(f.root, "git", "rev-parse", "HEAD") != f.head {
				t.Fatal("ignored directory collision was committed")
			}
			if _, err := f.command(f.root, "git", "rev-parse", "--verify", "MERGE_HEAD"); err == nil {
				t.Fatal("ignored directory collision started a merge")
			}
			if got := string(readFile(t, filepath.Join(f.root, tc.ignored))); got != "local bytes\n" {
				t.Fatal("ignored file changed", got)
			}
		})
	}
}

func TestMergeMainRejectsDirectoryDestination(t *testing.T) {
	for _, destination := range []string{"inputs/catalogs/test/variants", "inputs/catalogs/test/variants/directory.json"} {
		t.Run(destination, func(t *testing.T) {
			t.Parallel()
			f := newMergeMainFixture(t, false)
			path := destination + "/authored.txt"
			for _, dir := range []string{f.upstream, f.root} {
				f.write(dir, path, "ancestor\n")
				f.commit(dir, "authored directory")
			}
			// The conflicting authored descendants must never be excluded as generated.
			f.write(f.upstream, path, "upstream\n")
			f.commit(f.upstream, "upstream edit")
			f.base = f.must(f.upstream, "git", "rev-parse", "HEAD")
			f.write(f.root, path, "feature\n")
			f.write(f.root, "inputs/policies/ovn-producer-overlays.json", `{"overlays":[{"destination":"inputs/catalogs/test/variants/derived.json"},{"destination":"`+destination+`"}]}`)
			f.commit(f.root, "invalid directory destination")
			f.head = f.must(f.root, "git", "rev-parse", "HEAD")
			if out, err := f.run(); err == nil || !strings.Contains(out, "overlay destination") {
				t.Fatal(err, out)
			}
			if f.must(f.root, "git", "rev-parse", "HEAD") != f.head {
				t.Fatal("directory destination was committed")
			}
			if _, err := os.Stat(f.log); !os.IsNotExist(err) {
				t.Fatal("directory destination reached generation")
			}
		})
	}
}

func TestMergeMainAcceptsYAMLDestination(t *testing.T) {
	t.Parallel()
	f := newMergeMainFixture(t, false)
	path := "inputs/catalogs/test/variants/extra.yaml"
	for _, side := range []struct{ dir, name string }{{f.upstream, "main"}, {f.root, "feature"}} {
		f.write(side.dir, path, "name: "+side.name+"\n")
		f.commit(side.dir, "YAML overlay")
	}
	f.base = f.must(f.upstream, "git", "rev-parse", "HEAD")
	f.write(f.root, "inputs/policies/ovn-producer-overlays.json", `{"overlays":[{"destination":"inputs/catalogs/test/variants/derived.json"},{"destination":"`+path+`"}]}`)
	f.commit(f.root, "declare YAML overlay")
	f.head = f.must(f.root, "git", "rev-parse", "HEAD")
	f.env = append(f.env, "NVKR_MERGE_TEST_YAML=1")
	if out, err := f.run(); err != nil {
		t.Fatal(err, out)
	}
	f.assertMerged()
	if got := f.must(f.root, "git", "show", "HEAD:"+path); got != "name: derived" {
		t.Fatal("regenerated YAML overlay was not committed", got)
	}
}

func TestMergeMainRejectsManualMergeAfterAbort(t *testing.T) {
	t.Parallel()
	f := newMergeMainFixture(t, true)
	if _, err := f.run(); err == nil {
		t.Fatal("expected authored conflict")
	}
	f.must(f.root, "git", "merge", "--abort")
	if _, err := f.command(f.root, "git", "-c", "rerere.enabled=false", "merge", "--no-commit", "--no-ff", f.base); err == nil {
		t.Fatal("expected manual merge conflict")
	}
	f.write(f.root, "authored.txt", "manual resolution\n")
	f.must(f.root, "git", "add", "authored.txt")
	before := f.must(f.root, "git", "status", "--porcelain")
	if out, err := f.run("--continue"); err == nil || !strings.Contains(out, "active helper operation") {
		t.Fatal(err, out)
	}
	if f.must(f.root, "git", "status", "--porcelain") != before || f.must(f.root, "git", "rev-parse", "HEAD") != f.head {
		t.Fatal("manual merge was reset or committed")
	}
	if _, err := os.Stat(f.log); !os.IsNotExist(err) {
		t.Fatal("manual merge reached generation")
	}
}

func TestMergeMainRejectsStatusFailure(t *testing.T) {
	for _, stage := range []string{"start", "final"} {
		t.Run(stage, func(t *testing.T) {
			t.Parallel()
			f := newMergeMainFixture(t, false)
			realGit, err := exec.LookPath("git")
			if err != nil {
				t.Fatal(err)
			}
			f.env = append(f.env, "NVKR_MERGE_REAL_GIT="+realGit, "NVKR_MERGE_STATUS_STAGE="+stage, "NVKR_MERGE_STATUS_COUNT="+filepath.Join(filepath.Dir(f.root), "status-count"))
			f.write(filepath.Join(filepath.Dir(f.root), "bin"), "git", `#!/usr/bin/env bash
set -euo pipefail
if [ "$1" = status ]; then
  count=0
  if [ -f "$NVKR_MERGE_STATUS_COUNT" ]; then count=$(cat "$NVKR_MERGE_STATUS_COUNT"); fi
  count=$((count + 1))
  printf '%s\n' "$count" > "$NVKR_MERGE_STATUS_COUNT"
  if { [ "$NVKR_MERGE_STATUS_STAGE" = start ] && [ "$count" = 1 ]; } ||
     { [ "$NVKR_MERGE_STATUS_STAGE" = final ] && [ "$count" = 2 ]; }; then
    echo 'synthetic status failure' >&2
    exit 1
  fi
fi
exec "$NVKR_MERGE_REAL_GIT" "$@"
`)
			if out, err := f.run(); err == nil || !strings.Contains(out, "cannot inspect Git status") {
				t.Fatal(err, out)
			}
			if f.must(f.root, "git", "rev-parse", "HEAD") != f.head {
				t.Fatal("failed status allowed a commit")
			}
			if stage == "start" {
				if _, err := f.command(f.root, "git", "rev-parse", "--verify", "MERGE_HEAD"); err == nil {
					t.Fatal("failed status allowed a merge")
				}
			}
		})
	}
}

func TestMergeMainAbortAfterGenerationFailure(t *testing.T) {
	t.Parallel()
	f := newMergeMainFixture(t, true)
	if _, err := f.run(); err == nil {
		t.Fatal("expected authored conflict")
	}
	f.write(f.root, "authored.txt", "manual resolution\n")
	f.must(f.root, "git", "add", "authored.txt")
	f.env = append(f.env, "NVKR_MERGE_TEST_FAIL=workflows-check")
	if out, err := f.run("--continue"); err == nil || !strings.Contains(out, "workflows-check failed") {
		t.Fatal(err, out)
	}
	if _, err := f.command(f.root, "git", "merge", "--abort"); err == nil {
		t.Fatal("fixture did not reproduce tracked generated output blocking abort")
	}
	f.must(f.root, "git", "restore", "--worktree", "--", ".github/nvkr-test/manifest.json", "inputs/catalogs/INDEX.md", "inputs/catalogs/test/variants/derived.json")
	if f.must(f.root, "git", "show", ":authored.txt") != "manual resolution" || string(readFile(t, filepath.Join(f.root, "authored.txt"))) != "manual resolution\n" {
		t.Fatal("generated-only cleanup changed authored resolution")
	}
	f.must(f.root, "git", "merge", "--abort")
	if f.must(f.root, "git", "rev-parse", "HEAD") != f.head {
		t.Fatal("abort moved branch head")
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
