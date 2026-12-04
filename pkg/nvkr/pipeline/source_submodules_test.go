// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/internal/sourcegit"
	"github.com/dsx-ai-factory/nvkr/internal/transportarchive"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
)

func submoduleClosureFixture(t *testing.T) (ir.Node, string, RunOptions) {
	t.Helper()
	node, dir, opts := pristineClosureFixture(t)
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir}, args...)...)
		var err error
		cmd.Env, err = sourcegit.Baseline(os.Getenv("PATH"))
		if err != nil {
			t.Fatal(err)
		}
		raw, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %s %v", args, raw, err)
		}
		return strings.TrimSpace(string(raw))
	}
	if err := os.WriteFile(filepath.Join(dir, ".gitmodules"), []byte("[submodule \"z\"]\n path = third-party/z\n[submodule \"a\"]\n path = third-party/a\n"), 0644); err != nil {
		t.Fatal(err)
	}
	git("add", ".gitmodules")
	for _, path := range []string{"third-party/z", "third-party/a"} {
		git("update-index", "--add", "--cacheinfo", "160000,"+node.Commit+","+path)
	}
	git("-c", "user.name=Test", "-c", "user.email=test@example.test", "-c", "commit.gpgsign=false", "commit", "-qm", "inert gitlinks")
	node.Commit, node.TreeHash = git("rev-parse", "HEAD"), git("rev-parse", "HEAD^{tree}")
	node.VendorSpecDigest, _ = fetchVendorSpecDigest(node)
	return node, dir, withDefaults(opts)
}

func TestSubmoduleSnapshotAdmission(t *testing.T) {
	for _, state := range []string{"unused", "used command", "used workdir command", "used mapped workdir command", "used sibling workdir command", "used mapped sibling workdir command", "used normalized sibling command", "used sibling output", "used workdir env", "used workdir patch", "used normalized output", "used patch", "used quoted patch", "outside patch", "ambiguous producer", "network producer", "writable source", "host vendor", "populated closure", "symlink into submodule", "receipt paths changed", "unsorted receipt paths", "cache used command"} {
		t.Run(state, func(t *testing.T) {
			fetch, dir, opts := submoduleClosureFixture(t)
			var warning bytes.Buffer
			opts.Stderr = &warning
			if err := ensureSourceClosure(fetch, dir, opts, nil); err != nil {
				t.Fatal(err)
			}
			build := completeTestBuild(ir.Node{ID: "build", Kind: ir.KindBuild, Component: "fixture"}, fetch)
			var err error
			switch state {
			case "used command":
				build.Command = []string{"cat", "third-party/a/input"}
			case "used workdir command", "used mapped workdir command":
				build.Workdir = "third-party"
				if state == "used mapped workdir command" {
					build.Workdir = "/src/third-party"
				}
				build.Command = []string{"cat", "a/input"}
			case "used workdir env":
				build.Workdir = "third-party"
				build.Env = []ir.EnvVar{{Name: "INPUT", Value: "a/input"}}
			case "used sibling workdir command", "used mapped sibling workdir command", "used normalized sibling command", "used sibling output":
				build.Workdir = "third-party/tool"
				build.Command = []string{"cat", "../a/input"}
				if state == "used mapped sibling workdir command" {
					build.Workdir = "/src/third-party/tool"
				}
				if state == "used normalized sibling command" {
					build.Command = []string{"cat", "../tool/../a/input"}
				}
				if state == "used sibling output" {
					build.Command = []string{"build"}
					build.ArtifactPath = "../a/input"
				}
			case "used workdir patch":
				build.Workdir = "third-party"
				patch := "diff --git a/a/input b/a/input\nnew file mode 100644\n--- /dev/null\n+++ b/a/input\n@@ -0,0 +1 @@\n+new\n"
				build.Patches = []ir.PatchRef{{Name: "new.patch", Content: patch, SHA256: fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(patch)))}}
			case "used normalized output":
				build.ArtifactPath = "output/../third-party/a/input"
			case "used patch", "used quoted patch", "outside patch":
				path := "third-party/a/new"
				if state == "outside patch" {
					path = "new"
				}
				if state == "used quoted patch" {
					patch := "diff --git \"a/third-party/\\141/new\" \"b/third-party/\\141/new\"\nnew file mode 100644\n--- /dev/null\n+++ \"b/third-party/\\141/new\"\n@@ -0,0 +1 @@\n+new\n"
					build.Patches = []ir.PatchRef{{Name: "new.patch", Content: patch, SHA256: fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(patch)))}}
					break
				}
				patch := "diff --git a/" + path + " b/" + path + "\nnew file mode 100644\n--- /dev/null\n+++ b/" + path + "\n@@ -0,0 +1 @@\n+new\n"
				build.Patches = []ir.PatchRef{{Name: "new.patch", Content: patch, SHA256: fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(patch)))}}
			case "ambiguous producer":
				build.BuilderType = ir.BuilderBuildKit
			case "network producer":
				build.Network = ir.NetworkDefault
			case "writable source":
				build.SourceReadOnly = false
			case "host vendor":
				fetch.VendorCmd = []string{"vendor"}
				err = ensureSourceClosure(fetch, dir, opts, nil)
			case "populated closure":
				if err := os.MkdirAll(filepath.Join(dir, "third-party/a"), 0755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "third-party/a/input"), []byte("untrusted"), 0644); err != nil {
					t.Fatal(err)
				}
			case "symlink into submodule":
				if err := os.Symlink("third-party/a/input", filepath.Join(dir, "alias")); err != nil {
					t.Fatal(err)
				}
			case "receipt paths changed", "unsorted receipt paths":
				path, _ := sourceReceiptPath(opts.SourceRoot, fetch.Dest)
				receipt, _, _ := readSourceReceiptContext(t.Context(), path)
				receipt.IgnoredSubmodules = nil
				if state == "unsorted receipt paths" {
					receipt.IgnoredSubmodules = []string{"third-party/z", "third-party/a"}
				}
				if err := writeSourceReceiptContext(t.Context(), path, receipt); err != nil {
					t.Fatal(err)
				}
			case "cache used command":
				opts.sources = newPreparedSourceCache()
				defer opts.sources.close()
				if _, err := materializeSource(build, opts); err != nil {
					t.Fatal(err)
				}
				warning.Reset()
				build.Command = []string{"cat", "third-party/a/input"}
			}
			var snapshot *materializedSource
			if err == nil {
				snapshot, err = materializeSource(build, opts)
			}
			if snapshot != nil {
				defer snapshot.cleanup()
			}
			if state == "unused" || state == "outside patch" {
				if err != nil {
					t.Fatal(err)
				}
				for _, path := range []string{"third-party", "third-party/a", "third-party/z"} {
					if _, err := os.Lstat(filepath.Join(snapshot.Dir, path)); !os.IsNotExist(err) {
						t.Fatalf("gitlink directory reached snapshot: %s %v", path, err)
					}
				}
				want := "source source@" + fetch.Commit + " has submodules third-party/a,third-party/z that this build does not use; they are not fetched\n"
				if warning.String() != want {
					t.Fatalf("warning got %q want %q", warning.String(), want)
				}
			} else {
				if code(err) != e.CodeEngineCapability || !strings.Contains(err.Error(), "submodule") {
					t.Fatalf("got %v, want capability refusal", err)
				}
				if warning.Len() != 0 {
					t.Fatalf("refused input warned as unused: %q", warning.String())
				}
				if strings.HasPrefix(state, "used ") && !strings.Contains(err.Error(), "third-party/a") {
					t.Fatalf("needed path missing: %v", err)
				}
			}
		})
	}
}

func TestSubmoduleOmissionAndRecordAreDeterministic(t *testing.T) {
	fetch, dir, opts := submoduleClosureFixture(t)
	build := completeTestBuild(ir.Node{ID: "build", Kind: ir.KindBuild, Component: "fixture"}, fetch)
	var previousReceipt, previousWarning []byte
	var previousClosure, previousInput string
	for _, state := range []string{"absent", "empty", "absent again"} {
		t.Run(state, func(t *testing.T) {
			switch state {
			case "empty":
				for _, path := range []string{"third-party/z", "third-party/a"} {
					if err := os.MkdirAll(filepath.Join(dir, path), 0755); err != nil {
						t.Fatal(err)
					}
				}
			case "absent again":
				if err := os.RemoveAll(filepath.Join(dir, "third-party")); err != nil {
					t.Fatal(err)
				}
			}
			if err := ensureSourceClosure(fetch, dir, opts, nil); err != nil {
				t.Fatal(err)
			}
			path, _ := sourceReceiptPath(opts.SourceRoot, fetch.Dest)
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			receipt, _, err := readSourceReceiptContext(t.Context(), path)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(receipt.IgnoredSubmodules, []string{"third-party/a", "third-party/z"}) {
				t.Fatalf("ignored paths: %v", receipt.IgnoredSubmodules)
			}
			if err := ValidateSourceReceiptMetadata(raw); err != nil {
				t.Fatal(err)
			}
			var warning bytes.Buffer
			opts.Stderr = &warning
			snapshot, err := materializeSource(build, opts)
			if err != nil {
				t.Fatal(err)
			}
			defer snapshot.cleanup()
			if previousReceipt != nil && (!bytes.Equal(raw, previousReceipt) || !bytes.Equal(warning.Bytes(), previousWarning) || previousClosure != receipt.ClosureDigest || previousInput != snapshot.InputDigest) {
				t.Fatal("warning, record or identity changed for inert directory presence")
			}
			previousReceipt, previousWarning = bytes.Clone(raw), bytes.Clone(warning.Bytes())
			previousClosure, previousInput = receipt.ClosureDigest, snapshot.InputDigest
		})
	}
}

func TestSubmoduleClosureMemberRefusal(t *testing.T) {
	for _, state := range []string{"directory", "file inside", "git inside"} {
		t.Run(state, func(t *testing.T) {
			root := t.TempDir()
			module := filepath.Join(root, "nested")
			if err := os.Mkdir(module, 0755); err != nil {
				t.Fatal(err)
			}
			if state != "directory" {
				name := "payload"
				if state == "git inside" {
					name = ".git"
				}
				if err := os.WriteFile(filepath.Join(module, name), []byte("untrusted"), 0644); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := sourceTreeDigestContext(t.Context(), root, []string{"nested"}); code(err) != e.CodeEngineCapability {
				t.Fatalf("closure admitted gitlink member: %v", err)
			}
			if err := copySourceTreeContext(t.Context(), root, t.TempDir(), 0, []string{"nested"}); code(err) != e.CodeEngineCapability {
				t.Fatalf("copy admitted gitlink member: %v", err)
			}
		})
	}
}

func TestPlainSourceSubmoduleAdmission(t *testing.T) {
	for _, test := range []struct {
		name       string
		metadata   string
		descriptor string
		expected   []string
		refuse     bool
	}{
		{name: "plain directory"},
		{name: "empty receipt", expected: []string{}},
		{name: "recorded omission", expected: []string{"nested"}, refuse: true},
		{name: "invalid receipt", expected: []string{"../nested"}, refuse: true},
		{name: "descriptor file", descriptor: "file", refuse: true},
		{name: "descriptor directory", descriptor: "directory", refuse: true},
		{name: "dangling descriptor", descriptor: "symlink", refuse: true},
		{name: "metadata file", metadata: "file", refuse: true},
		{name: "dangling metadata", metadata: "symlink", refuse: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			for name, kind := range map[string]string{".git": test.metadata, ".gitmodules": test.descriptor} {
				var err error
				path := filepath.Join(root, name)
				switch kind {
				case "file":
					err = os.WriteFile(path, nil, 0644)
				case "directory":
					err = os.Mkdir(path, 0755)
				case "symlink":
					err = os.Symlink("missing", path)
				}
				if err != nil {
					t.Fatal(err)
				}
			}
			var expected [][]string
			if test.expected != nil {
				expected = append(expected, test.expected)
			}
			paths, err := sourceSubmodules(t.Context(), root, expected...)
			if test.refuse {
				if code(err) != e.CodeEngineCapability {
					t.Fatalf("got paths %v, error %v; want capability refusal", paths, err)
				}
			} else if err != nil || len(paths) != 0 {
				t.Fatalf("plain source got paths %v, error %v; want no submodules", paths, err)
			}
		})
	}
}

func TestSubmoduleCheckoutRequiresGitMetadata(t *testing.T) {
	for _, route := range []string{"build", "prepared cache hit", "receipt reuse"} {
		t.Run(route, func(t *testing.T) {
			fetch, dir, opts := submoduleClosureFixture(t)
			if err := ensureSourceClosure(fetch, dir, opts, nil); err != nil {
				t.Fatal(err)
			}
			build := completeTestBuild(ir.Node{ID: "build", Kind: ir.KindBuild, Component: "fixture"}, fetch)
			if route == "prepared cache hit" {
				opts.sources = newPreparedSourceCache()
				defer opts.sources.close()
				snapshot, err := materializeSource(build, opts)
				if err != nil {
					t.Fatal(err)
				}
				snapshot.cleanup()
			}
			path, err := sourceReceiptPath(opts.SourceRoot, fetch.Dest)
			if err != nil {
				t.Fatal(err)
			}
			receipt, _, err := readSourceReceiptContext(t.Context(), path)
			if err != nil {
				t.Fatal(err)
			}
			receipt.IgnoredSubmodules = nil
			if err := writeSourceReceiptContext(t.Context(), path, receipt); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(filepath.Join(dir, ".git"), filepath.Join(t.TempDir(), "metadata")); err != nil {
				t.Fatal(err)
			}
			// Metadata is excluded from closure identity; descriptive receipt
			// paths cannot substitute for checkout admission, even on a cache hit.
			if digest, err := sourceTreeDigestContext(t.Context(), dir); err != nil || digest != receipt.ClosureDigest {
				t.Fatalf("fixture closure changed: %s / %v", digest, err)
			}
			if route == "receipt reuse" {
				err = verifyRestoredClosure(t.Context(), fetch, dir, fetch.VendorSpecDigest, receipt)
			} else {
				var snapshot *materializedSource
				snapshot, err = materializeSource(build, opts)
				if snapshot != nil {
					snapshot.cleanup()
				}
			}
			if code(err) != e.CodeEngineCapability {
				t.Fatalf("metadata-free checkout admitted: %v", err)
			}
		})
	}
}

func TestSubmoduleLiteralMentionsUseComponentBoundaries(t *testing.T) {
	for _, test := range []struct {
		name, declaration, wantPath string
		paths                       []string
	}{
		{"unrelated producer", "go build ./library", "", []string{"lib"}},
		{"shared prefix", "cat third-party/ab/input", "third-party/ab", []string{"third-party/a", "third-party/ab"}},
		{"shared prefix unrelated", "cat third-party/abc/input", "", []string{"third-party/a", "third-party/ab"}},
		{"leading component", "cat otherlib/input", "", []string{"lib"}},
		{"quoted relative path", "cat './lib/input'", "lib", []string{"lib"}},
		{"exact argument", "lib", "lib", []string{"lib"}},
		{"later matching occurrence", "library lib/input", "lib", []string{"lib"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := refuseSubmoduleMentions(test.paths, []string{test.declaration})
			if test.wantPath == "" {
				if err != nil {
					t.Fatal(err)
				}
			} else if code(err) != e.CodeEngineCapability || !strings.Contains(err.Error(), "submodule "+test.wantPath+",") {
				t.Fatalf("wrong needed path: %v", err)
			}
		})
	}
}

func TestSubmoduleSymlinkAliases(t *testing.T) {
	for _, test := range []struct {
		name    string
		targets map[string]string
		refuse  bool
	}{
		{"direct", map[string]string{"input": "third-party/a/input"}, true},
		{"directory alias", map[string]string{"alias": "third-party", "input": "alias/a/input"}, true},
		{"chained alias", map[string]string{"alias": "third-party", "alias2": "alias", "input": "alias2/a/input"}, true},
		{"parent after alias", map[string]string{"alias": "third-party/nested", "input": "alias/../a/input"}, true},
		{"cycle", map[string]string{"one": "two", "two": "one"}, true},
		{"unrelated dangling", map[string]string{"input": "third-party/ab/input"}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			for name, target := range test.targets {
				if err := os.Symlink(target, filepath.Join(root, name)); err != nil {
					t.Fatal(err)
				}
			}
			paths := []string{"third-party/a"}
			for _, route := range []string{"digest", "copy"} {
				var err error
				if route == "digest" {
					_, err = sourceTreeDigestContext(t.Context(), root, paths)
				} else {
					err = copySourceTreeContext(t.Context(), root, t.TempDir(), 0, paths)
				}
				if test.refuse {
					if code(err) != e.CodeEngineCapability {
						t.Fatalf("%s admitted alias: %v", route, err)
					}
				} else if err != nil {
					t.Fatalf("%s: %v", route, err)
				}
			}
		})
	}
}

func TestSubmoduleCacheRetainsVerifiedOmissions(t *testing.T) {
	for _, descriptor := range []string{"absent", "empty"} {
		for _, consumer := range []string{"unused", "explicit input"} {
			t.Run(descriptor+"/"+consumer, func(t *testing.T) {
				fetch, dir, opts := submoduleClosureFixture(t)
				if err := ensureSourceClosure(fetch, dir, opts, nil); err != nil {
					t.Fatal(err)
				}
				opts.sources = newPreparedSourceCache()
				defer opts.sources.close()
				var warning bytes.Buffer
				opts.Stderr = &warning
				build := completeTestBuild(ir.Node{ID: "build", Kind: ir.KindBuild, Component: "fixture"}, fetch)
				if _, err := materializeSource(build, opts); err != nil {
					t.Fatal(err)
				}
				warning.Reset()
				// Replace both checkout metadata and descriptor, then clear the
				// descriptive receipt. Neither may erase the cached omission set.
				for _, name := range []string{".git", ".gitmodules"} {
					if err := os.Rename(filepath.Join(dir, name), filepath.Join(t.TempDir(), "saved")); err != nil {
						t.Fatal(err)
					}
				}
				if descriptor == "empty" {
					if err := os.WriteFile(filepath.Join(dir, ".gitmodules"), nil, 0644); err != nil {
						t.Fatal(err)
					}
				}
				path, _ := sourceReceiptPath(opts.SourceRoot, fetch.Dest)
				receipt, _, err := readSourceReceiptContext(t.Context(), path)
				if err != nil {
					t.Fatal(err)
				}
				receipt.IgnoredSubmodules = nil
				if err := writeSourceReceiptContext(t.Context(), path, receipt); err != nil {
					t.Fatal(err)
				}
				if consumer == "explicit input" {
					build.Command = []string{"cat", "third-party/a/input"}
				}
				result, err := materializeSource(build, opts)
				if result != nil {
					result.cleanup()
				}
				if code(err) != e.CodeEngineCapability || warning.Len() != 0 {
					t.Fatalf("cache admitted replaced omission policy: %v, warning %q", err, warning.String())
				}
			})
		}
	}
}

func TestSourceSnapshotTransportedEmptySubmoduleDescriptor(t *testing.T) {
	for _, state := range []string{"empty", "empty cached", "nonempty", "recorded omissions", "changed closure"} {
		t.Run(state, func(t *testing.T) {
			fetch, dir, opts := pristineClosureFixture(t)
			opts = withDefaults(opts)
			if err := os.WriteFile(filepath.Join(dir, ".gitmodules"), nil, 0644); err != nil {
				t.Fatal(err)
			}
			for _, args := range [][]string{{"add", ".gitmodules"}, {"-c", "user.name=Test", "-c", "user.email=test@example.test", "-c", "commit.gpgsign=false", "commit", "-qm", "empty descriptor"}} {
				cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir}, args...)...)
				var err error
				cmd.Env, err = sourcegit.Baseline(os.Getenv("PATH"))
				if err != nil {
					t.Fatal(err)
				}
				if raw, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("git %v: %s / %v", args, raw, err)
				}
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
			fetch.VendorSpecDigest, err = fetchVendorSpecDigest(fetch)
			if err != nil {
				t.Fatal(err)
			}
			if err := ensureSourceClosure(fetch, dir, opts, nil); err != nil {
				t.Fatal(err)
			}
			originalRoot := filepath.Dir(opts.SourceRoot)
			receiptPath, _ := sourceReceiptPath(opts.SourceRoot, fetch.Dest)
			receiptRelative, err := filepath.Rel(originalRoot, receiptPath)
			if err != nil {
				t.Fatal(err)
			}
			archive := filepath.Join(originalRoot, "source.tar")
			members := []string{filepath.Join("src", fetch.Dest), receiptRelative}
			if err := transportarchive.Pack(t.Context(), archive, originalRoot, members); err != nil {
				t.Fatal(err)
			}
			restoredRoot := t.TempDir()
			opts.SourceRoot = filepath.Join(restoredRoot, "src")
			if err := transportarchive.Unpack(t.Context(), archive, restoredRoot, members); err != nil {
				t.Fatal(err)
			}
			dir = filepath.Join(opts.SourceRoot, fetch.Dest)
			if _, err := os.Lstat(filepath.Join(dir, ".git")); !os.IsNotExist(err) {
				t.Fatalf("ordinary carrier retained Git metadata: %v", err)
			}
			receiptPath, _ = sourceReceiptPath(opts.SourceRoot, fetch.Dest)
			receipt, _, err := readSourceReceiptContext(t.Context(), receiptPath)
			if err != nil {
				t.Fatal(err)
			}
			want := e.Code("")
			switch state {
			case "empty cached":
				opts.sources = newPreparedSourceCache()
				defer opts.sources.close()
			case "nonempty":
				if err := os.WriteFile(filepath.Join(dir, ".gitmodules"), []byte("[submodule \"nested\"]\npath = nested\n"), 0644); err != nil {
					t.Fatal(err)
				}
				// Even a matching closure receipt cannot admit a nonempty
				// descriptor without checkout metadata.
				receipt.ClosureDigest, err = sourceTreeDigestContext(t.Context(), dir)
				if err != nil {
					t.Fatal(err)
				}
				want = e.CodeEngineCapability
			case "recorded omissions":
				receipt.IgnoredSubmodules = []string{"nested"}
				want = e.CodeEngineCapability
			case "changed closure":
				if err := os.WriteFile(filepath.Join(dir, "input"), []byte("changed"), 0644); err != nil {
					t.Fatal(err)
				}
				want = e.CodeBuildFailed
			}
			if err := writeSourceReceiptContext(t.Context(), receiptPath, receipt); err != nil {
				t.Fatal(err)
			}
			build := completeTestBuild(ir.Node{ID: "build", Kind: ir.KindBuild, Component: "fixture"}, fetch)
			for range 2 {
				result, err := materializeSource(build, opts)
				if code(err) != want {
					t.Fatalf("transported closure: %v, want code %s", err, want)
				}
				if result != nil {
					result.cleanup()
				}
			}
		})
	}
}

func TestSubmoduleReceiptAncestorConflicts(t *testing.T) {
	for _, paths := range [][]string{{"a", "a/c"}, {"a", "a-b", "a/c"}, {"a-b", "a/c"}} {
		t.Run(strings.Join(paths, ","), func(t *testing.T) {
			receipt := sourceReceipt{Schema: sourceReceiptSchema, Commit: strings.Repeat("1", 40), TreeHash: strings.Repeat("2", 40),
				VendorSpecDigest: "sha256:" + strings.Repeat("3", 64), ClosureDigest: "sha256:" + strings.Repeat("4", 64), IgnoredSubmodules: paths}
			raw, err := canonical.Marshal(receipt)
			if err != nil {
				t.Fatal(err)
			}
			err = ValidateSourceReceiptMetadata(raw)
			if paths[0] == "a" {
				if code(err) != e.CodeVerifyFailed {
					t.Fatalf("receipt admitted ancestor conflict: %v", err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestSubmoduleOutputAncestorSymlinks(t *testing.T) {
	for _, test := range []struct {
		name, output string
		targets      map[string]string
		refuse       bool
	}{
		{"direct alias", "alias/a", map[string]string{"alias": "third-party"}, true},
		{"chained alias", "alias2/a/result", map[string]string{"alias": "third-party", "alias2": "alias"}, true},
		{"parent after alias", "alias/a/result", map[string]string{"alias": "nested/../third-party"}, true},
		{"safe sibling", "alias/ab/result", map[string]string{"alias": "third-party"}, false},
	} {
		for _, field := range []string{"write directory", "artifact", "cached artifact", "patched artifact"} {
			t.Run(test.name+"/"+field, func(t *testing.T) {
				fetch, dir, opts := submoduleClosureFixture(t)
				for _, name := range []string{"third-party", "nested"} {
					if err := os.MkdirAll(filepath.Join(dir, name), 0755); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(filepath.Join(dir, name, "keep"), []byte("tracked"), 0644); err != nil {
						t.Fatal(err)
					}
				}
				for name, target := range test.targets {
					if err := os.Symlink(target, filepath.Join(dir, name)); err != nil {
						t.Fatal(err)
					}
				}
				tracked := []string{"add", "third-party/keep", "nested/keep"}
				for name := range test.targets {
					tracked = append(tracked, name)
				}
				for _, args := range [][]string{tracked, {"-c", "user.name=Test", "-c", "user.email=test@example.test", "-c", "commit.gpgsign=false", "commit", "-qm", "tracked aliases"}} {
					if raw, err := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
						t.Fatalf("git %v: %s %v", args, raw, err)
					}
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
				if err := ensureSourceClosure(fetch, dir, opts, nil); err != nil {
					t.Fatal(err)
				}
				build := completeTestBuild(ir.Node{ID: "build", Kind: ir.KindBuild, Component: "fixture"}, fetch)
				if field == "cached artifact" {
					opts.sources = newPreparedSourceCache()
					defer opts.sources.close()
					if _, err := materializeSource(build, opts); err != nil {
						t.Fatal(err)
					}
				}
				if field == "write directory" {
					build.WriteDir = test.output
				} else {
					build.ArtifactPath = test.output
				}
				if field == "patched artifact" {
					target, suffix, _ := strings.Cut(test.output, "/")
					patch := "diff --git a/patched b/patched\nnew file mode 120000\n--- /dev/null\n+++ b/patched\n@@ -0,0 +1 @@\n+" + target + "\n\\ No newline at end of file\n"
					build.Patches = []ir.PatchRef{{Name: "alias.patch", Content: patch, SHA256: fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(patch)))}}
					build.ArtifactPath = "patched/" + suffix
				}
				result, err := materializeSource(build, opts)
				if result != nil {
					defer result.cleanup()
				}
				if test.refuse {
					if code(err) != e.CodeEngineCapability || !strings.Contains(err.Error(), "submodule third-party/a,") {
						t.Fatalf("output admitted omitted gitlink: %v", err)
					}
				} else if err != nil {
					t.Fatal(err)
				}
			})
		}
	}
}

func TestSubmoduleSourceMountDeclarations(t *testing.T) {
	for _, field := range []string{"workdir", "command", "shell command", "env", "write directory", "artifact", "patch"} {
		for _, test := range []struct {
			value  string
			refuse bool
		}{
			{"/src", false}, {"/src/input", false}, {"/src/src", true}, {"/src/src/input", true}, {"src/input", true},
		} {
			t.Run(field+test.value, func(t *testing.T) {
				n := completeTestBuild(ir.Node{Component: "fixture"}, ir.Node{})
				switch field {
				case "workdir":
					n.Workdir = test.value
				case "command":
					n.Command = []string{"cat", test.value}
				case "shell command":
					n.Command = []string{"sh", "-c", "cat '" + test.value + "'"}
				case "env":
					n.Env = append(n.Env, ir.EnvVar{Name: "INPUT", Value: test.value})
				case "write directory":
					n.WriteDir = test.value
				case "artifact":
					n.ArtifactPath = test.value
				case "patch":
					n.Patches = []ir.PatchRef{{Content: test.value}}
				}
				err := admitSubmoduleBuild(n, []string{"src"})
				if test.refuse {
					if code(err) != e.CodeEngineCapability || !strings.Contains(err.Error(), "submodule src,") {
						t.Fatalf("wrong refusal: %v", err)
					}
				} else if err != nil {
					t.Fatal(err)
				}
			})
		}
	}
}

func TestSubmodulePatchRenameEndpoints(t *testing.T) {
	for _, test := range []struct {
		name, oldPath, newPath string
		refuse                 bool
	}{
		{"old endpoint", `third-party/\141/input`, "outside", true},
		{"new endpoint", "outside", `third-party/\141/input`, true},
		{"outside endpoints", "before", "after", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			patch := fmt.Sprintf("diff --git \"a/%s\" \"b/%s\"\nsimilarity index 100%%\nrename from \"%s\"\nrename to \"%s\"\n", test.oldPath, test.newPath, test.oldPath, test.newPath)
			n := completeTestBuild(ir.Node{Component: "fixture"}, ir.Node{})
			n.Patches = []ir.PatchRef{{Content: patch}}
			paths := []string{"third-party/a"}
			if err := admitSubmoduleBuild(n, paths); err != nil {
				t.Fatalf("literal scan must defer quoted endpoints to Git: %v", err)
			}
			err := admitSubmodulePatches(t.Context(), n, t.TempDir(), paths)
			if test.refuse {
				if code(err) != e.CodeEngineCapability || !strings.Contains(err.Error(), "submodule third-party/a,") {
					t.Fatalf("wrong endpoint refusal: %v", err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
		})
	}
}
