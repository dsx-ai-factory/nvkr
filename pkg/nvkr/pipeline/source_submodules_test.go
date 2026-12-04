// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/dsx-ai-factory/nvkr/internal/sourcegit"
	"github.com/dsx-ai-factory/nvkr/internal/transportarchive"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
)

func submoduleClosureFixture(t *testing.T) (ir.Node, string, RunOptions) {
	t.Helper()
	node, dir, opts := pristineClosureFixture(t)
	git := func(args ...string) string { t.Helper(); return sourceFixtureGit(t, dir, args...) }
	if err := os.WriteFile(filepath.Join(dir, ".gitmodules"), []byte("[submodule \"z\"]\n path = third-party/z\n[submodule \"a\"]\n path = third-party/a\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(dir, ".gitmodules"), 0o644); err != nil {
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

func TestSubmoduleFixtureIgnoresProcessUmask(t *testing.T) {
	if os.Getenv("NVKR_SUBMODULE_UMASK_HELPER") == "1" {
		previous := syscall.Umask(0o077)
		defer syscall.Umask(previous)
		_, dir, _ := submoduleClosureFixture(t)
		info, err := os.Stat(filepath.Join(dir, ".gitmodules"))
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o644 {
			t.Fatalf("descriptor permissions = %o, want 644", info.Mode().Perm())
		}
		TestSubmoduleHostVendorAdmission(t)
		TestEmptyDescriptorHostVendorMode(t)
		return
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	command := exec.CommandContext(t.Context(), executable, "-test.run=^TestSubmoduleFixtureIgnoresProcessUmask$", "-test.timeout=60s")
	command.Env = append(os.Environ(), "NVKR_SUBMODULE_UMASK_HELPER=1")
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("isolated umask regression: %v\n%s", err, output)
	}
}

func TestSeedClosureChecksUseSelectedGitEnvironment(t *testing.T) {
	for _, check := range []string{"seed descriptor", "restored closure"} {
		t.Run(check, func(t *testing.T) {
			fetch, dir, opts := submoduleClosureFixture(t)
			if err := ensureSourceClosure(fetch, dir, opts, nil); err != nil {
				t.Fatal(err)
			}
			receiptPath, err := sourceReceiptPath(opts.SourceRoot, fetch.Dest)
			if err != nil {
				t.Fatal(err)
			}
			receipt, exists, err := readSourceReceiptContext(t.Context(), receiptPath)
			if err != nil || !exists {
				t.Fatalf("receipt: %t / %v", exists, err)
			}
			executable, err := exec.LookPath("git")
			if err != nil {
				t.Fatal(err)
			}
			environment, err := sourcegit.Baseline(filepath.Dir(executable))
			if err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", t.TempDir())
			if check == "seed descriptor" {
				err = verifySeedClosure(t.Context(), fetch, dir, receipt.VendorSpecDigest, receipt, filepath.Join(dir, ".git"), environment)
			} else {
				err = verifyRestoredClosure(t.Context(), fetch, dir, receipt.VendorSpecDigest, receipt, environment)
			}
			if err != nil {
				t.Fatalf("selected Git environment was ignored: %v", err)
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
			if err != nil || snapshot == nil {
				t.Fatalf("snapshot=%v err=%v", snapshot, err)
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
				if err != nil || snapshot == nil {
					t.Fatalf("snapshot=%v err=%v", snapshot, err)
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

func TestSourceSnapshotTransportedEmptySubmoduleDescriptor(t *testing.T) {
	for _, state := range []string{"empty", "empty cached", "nonempty", "comments only", "recorded omissions", "changed closure"} {
		t.Run(state, func(t *testing.T) {
			fetch, dir, opts := pristineClosureFixture(t)
			opts = withDefaults(opts)
			if err := os.WriteFile(filepath.Join(dir, ".gitmodules"), nil, 0644); err != nil {
				t.Fatal(err)
			}
			for _, args := range [][]string{{"add", ".gitmodules"}, {"-c", "user.name=Test", "-c", "user.email=test@example.test", "-c", "commit.gpgsign=false", "commit", "-qm", "empty descriptor"}} {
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
			if err := transportarchive.PackSource(t.Context(), archive, originalRoot, members); err != nil {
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
			case "nonempty", "comments only":
				descriptor := "[submodule \"nested\"]\npath = nested\n"
				if state == "comments only" {
					descriptor = "# descriptor without a recorded list\n"
				}
				if err := os.WriteFile(filepath.Join(dir, ".gitmodules"), []byte(descriptor), 0644); err != nil {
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
				if want == "" && (err != nil || result == nil) {
					t.Fatalf("successful transported closure requires a snapshot: %v / %v", result, err)
				}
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

func TestSubmoduleSnapshotAdmission(t *testing.T) {
	for _, state := range []string{"ordinary", "cached", "command reads omitted path", "networked producer", "writable source", "other producer", "populated gitlink", "initialized gitlink", "changed descriptor", "missing receipt paths", "unsorted receipt paths"} {
		t.Run(state, func(t *testing.T) {
			fetch, dir, opts := submoduleClosureFixture(t)
			if err := ensureSourceClosure(fetch, dir, opts, nil); err != nil {
				t.Fatal(err)
			}
			build := completeTestBuild(ir.Node{ID: "build", Kind: ir.KindBuild, Component: "fixture"}, fetch)
			var warning bytes.Buffer
			opts.Stderr = &warning
			want := e.Code("")
			switch state {
			case "cached":
				opts.sources = newPreparedSourceCache()
				defer opts.sources.close()
			case "command reads omitted path":
				build.Command = []string{"cat", "third-party/a/input"}
			case "networked producer":
				build.Network = ir.NetworkDefault
			case "writable source":
				build.SourceReadOnly = false
			case "other producer":
				build.BuilderType = ir.BuilderBuildKit
			case "populated gitlink", "initialized gitlink":
				if err := os.MkdirAll(filepath.Join(dir, "third-party/a"), 0755); err != nil {
					t.Fatal(err)
				}
				name := "input"
				if state == "initialized gitlink" {
					name = ".git"
				}
				if err := os.WriteFile(filepath.Join(dir, "third-party/a", name), []byte("untrusted"), 0644); err != nil {
					t.Fatal(err)
				}
				want = e.CodeEngineCapability
			case "changed descriptor":
				if err := os.WriteFile(filepath.Join(dir, ".gitmodules"), []byte("# changed\n"), 0644); err != nil {
					t.Fatal(err)
				}
				want = e.CodeEngineCapability
			case "missing receipt paths", "unsorted receipt paths":
				path, err := sourceReceiptPath(opts.SourceRoot, fetch.Dest)
				if err != nil {
					t.Fatal(err)
				}
				receipt, exists, err := readSourceReceiptContext(t.Context(), path)
				if err != nil || !exists {
					t.Fatalf("receipt=%t err=%v", exists, err)
				}
				receipt.IgnoredSubmodules = nil
				if state == "unsorted receipt paths" {
					receipt.IgnoredSubmodules = []string{"third-party/z", "third-party/a"}
				}
				if err := writeSourceReceiptContext(t.Context(), path, receipt); err != nil {
					t.Fatal(err)
				}
				want = e.CodeEngineCapability
			}
			var firstDir string
			for range 2 {
				warning.Reset()
				snapshot, err := materializeSource(build, opts)
				if want != "" {
					if code(err) != want || snapshot != nil || warning.Len() != 0 {
						t.Fatalf("snapshot=%v err=%v warning=%q", snapshot, err, warning.String())
					}
					continue
				}
				if err != nil || snapshot == nil {
					t.Fatalf("snapshot=%v err=%v", snapshot, err)
				}
				defer snapshot.cleanup()
				if !slices.Equal(snapshot.ignoredSubmodules, []string{"third-party/a", "third-party/z"}) {
					t.Fatalf("snapshot lost omissions: %v", snapshot.ignoredSubmodules)
				}
				for _, path := range []string{"third-party", "third-party/a", "third-party/z"} {
					if _, err := os.Lstat(filepath.Join(snapshot.Dir, path)); !os.IsNotExist(err) {
						t.Fatalf("snapshot retained %s: %v", path, err)
					}
				}
				if state == "cached" && firstDir != "" && firstDir != snapshot.Dir {
					t.Fatal("cache did not reuse snapshot")
				}
				firstDir = snapshot.Dir
				wantWarning := "source source@" + fetch.Commit + " has submodules third-party/a,third-party/z that are not fetched; their paths are omitted from the build\n"
				if warning.String() != wantWarning {
					t.Fatalf("warning=%q want=%q", warning.String(), wantWarning)
				}
			}
		})
	}
}

func TestPreparedSourceKeyIncludesSubmoduleRecord(t *testing.T) {
	node := completeTestBuild(ir.Node{Component: "fixture"}, ir.Node{})
	keys := make(map[string]bool)
	for _, paths := range [][]string{nil, {"third-party/a"}, {"third-party/a", "third-party/z"}} {
		t.Run(strings.Join(paths, ","), func(t *testing.T) {
			key, err := preparedSourceKey(node, paths, "closure")
			if err != nil {
				t.Fatal(err)
			}
			repeated, err := preparedSourceKey(node, slices.Clone(paths), "closure")
			if err != nil || key != repeated {
				t.Fatalf("unstable key: %q / %q / %v", key, repeated, err)
			}
			if keys[key] {
				t.Fatal("different omission records share a cache entry")
			}
			keys[key] = true
		})
	}
}

func TestSubmoduleCacheSeparatesReceipts(t *testing.T) {
	for _, state := range []string{"different omissions", "equal omissions different closure", "wrong commit", "wrong tree", "wrong vendor"} {
		t.Run(state, func(t *testing.T) {
			fetch, dir, opts := submoduleClosureFixture(t)
			if err := ensureSourceClosure(fetch, dir, opts, nil); err != nil {
				t.Fatal(err)
			}
			build := completeTestBuild(ir.Node{ID: "build", Kind: ir.KindBuild, Component: "fixture"}, fetch)
			opts.sources = newPreparedSourceCache()
			defer opts.sources.close()
			first, err := materializeSource(build, opts)
			if err != nil || first == nil {
				t.Fatalf("snapshot=%v err=%v", first, err)
			}
			// A separate transported source has the same build declaration but a
			// different authenticated closure and omission record. It must be rehashed.
			other := t.TempDir()
			if err := os.WriteFile(filepath.Join(other, "input"), []byte("other source"), 0644); err != nil {
				t.Fatal(err)
			}
			opts.SourceRoot = filepath.Dir(other)
			if err := os.Rename(other, filepath.Join(opts.SourceRoot, fetch.Dest)); err != nil {
				t.Fatal(err)
			}
			other = filepath.Join(opts.SourceRoot, fetch.Dest)
			var paths []string
			if state != "different omissions" {
				paths = []string{"third-party/a", "third-party/z"}
				descriptor, err := os.ReadFile(filepath.Join(dir, ".gitmodules"))
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(other, ".gitmodules"), descriptor, 0644); err != nil {
					t.Fatal(err)
				}
			}
			closure, err := sourceTreeDigestContext(t.Context(), other, paths)
			if err != nil {
				t.Fatal(err)
			}
			receiptPath, err := sourceReceiptPath(opts.SourceRoot, fetch.Dest)
			if err != nil {
				t.Fatal(err)
			}
			receipt := sourceReceipt{Schema: sourceReceiptSchema, Commit: fetch.Commit, TreeHash: fetch.TreeHash, VendorSpecDigest: fetch.VendorSpecDigest, ClosureDigest: closure, IgnoredSubmodules: paths}
			switch state {
			case "wrong commit":
				receipt.Commit = strings.Repeat("1", 40)
			case "wrong tree":
				receipt.TreeHash = strings.Repeat("2", 40)
			case "wrong vendor":
				receipt.VendorSpecDigest = "sha256:" + strings.Repeat("3", 64)
			}
			if err := writeSourceReceiptContext(t.Context(), receiptPath, receipt); err != nil {
				t.Fatal(err)
			}
			second, err := materializeSource(build, opts)
			if strings.HasPrefix(state, "wrong ") {
				if code(err) != e.CodeBuildFailed || second != nil {
					t.Fatalf("mismatched receipt reused snapshot: %v / %v", second, err)
				}
				return
			}
			if err != nil || second == nil {
				t.Fatalf("snapshot=%v err=%v", second, err)
			}
			if first.Dir == second.Dir || len(opts.sources.entries) != 2 || !slices.Equal(second.ignoredSubmodules, paths) || first.InputDigest == second.InputDigest {
				t.Fatal("different receipt reused earlier source")
			}
			input, err := os.ReadFile(filepath.Join(second.Dir, "input"))
			if err != nil || string(input) != "other source" {
				t.Fatalf("wrong snapshot bytes: %q / %v", input, err)
			}
		})
	}
}

func TestSubmoduleMissingInputFailsDuringBuild(t *testing.T) {
	for _, transported := range []bool{false, true} {
		for _, input := range []string{"input", "third-party/a/input"} {
			t.Run(fmt.Sprintf("transported=%t/%s", transported, input), func(t *testing.T) {
				fetch, dir, opts := submoduleClosureFixture(t)
				if err := ensureSourceClosure(fetch, dir, opts, nil); err != nil {
					t.Fatal(err)
				}
				if transported {
					if err := os.Rename(filepath.Join(dir, ".git"), filepath.Join(t.TempDir(), "metadata")); err != nil {
						t.Fatal(err)
					}
				}
				build := completeTestBuild(ir.Node{ID: "build", Kind: ir.KindBuild, Component: "fixture"}, fetch)
				build.Command = []string{"cat", input}
				tools := t.TempDir()
				marker := filepath.Join(tools, "executed")
				// Model the runtime adapter by executing the declared command in
				// the real prepared snapshot. This proves missing-file behavior,
				// not container isolation or hosted runtime acceptance.
				body := fmt.Sprintf(`#!/bin/sh
set -eu
source_root=
output_root=
while [ "$#" -gt 0 ]; do
 case "$1" in
 run|--rm|--network=*) shift ;;
 --name|--platform|-w|-e) shift 2 ;;
 -v)
  case "$2" in *:/src:ro) source_root=${2%%:/src:ro} ;; *:/src/out) output_root=${2%%:/src/out} ;; esac
  shift 2 ;;
 *) break ;;
 esac
done
[ -n "$source_root" ]
shift
cd "$source_root"
printf 'executed\n' > %q
"$@"
mkdir -p "$output_root"
printf artifact > "$output_root/fixture"
`, marker)
				opts.Runtime = filepath.Join(tools, "runtime")
				if err := os.WriteFile(opts.Runtime, []byte(body), 0700); err != nil {
					t.Fatal(err)
				}
				opts.reap = newReaper(t.Context(), opts.Runtime)
				defer opts.reap.close()
				var warning bytes.Buffer
				opts.Stderr = &warning
				result, err := (Local{}).build(build, opts)
				if _, statErr := os.Stat(marker); statErr != nil {
					t.Fatalf("build command never ran: %v / %v", err, statErr)
				}
				if input == "third-party/a/input" {
					if code(err) != e.CodeBuildFailed || result != nil || !strings.Contains(err.Error(), "building fixture") || !strings.Contains(warning.String(), "third-party/a/input") {
						t.Fatalf("missing input did not fail during execution: result=%v err=%v stderr=%q", result, err, warning.String())
					}
				} else if err != nil || result == nil {
					t.Fatalf("ordinary build command failed: result=%v err=%v", result, err)
				}
			})
		}
	}
}

func TestSubmoduleHostVendorAdmission(t *testing.T) {
	for _, state := range []string{"admitted", "descriptor bytes", "descriptor executable mode", "descriptor permissions", "gitlink member"} {
		t.Run(state, func(t *testing.T) {
			fetch, dir, opts := submoduleClosureFixture(t)
			fetch.VendorCmd = []string{"vendor", "third-party/a"}
			fetch.VendorSpecDigest = ""
			calls := 0
			err := ensureSourceClosure(fetch, dir, opts, func() error {
				calls++
				switch state {
				case "descriptor bytes":
					return os.WriteFile(filepath.Join(dir, ".gitmodules"), []byte("# changed\n"), 0644)
				case "descriptor executable mode":
					return os.Chmod(filepath.Join(dir, ".gitmodules"), 0755)
				case "descriptor permissions":
					return os.Chmod(filepath.Join(dir, ".gitmodules"), 0600)
				case "gitlink member":
					if err := os.MkdirAll(filepath.Join(dir, "third-party/a"), 0755); err != nil {
						return err
					}
					return os.WriteFile(filepath.Join(dir, "third-party/a/input"), []byte("untrusted"), 0644)
				}
				return os.WriteFile(filepath.Join(dir, "vendored"), []byte("dependencies"), 0644)
			})
			if calls != 1 {
				t.Fatalf("vendor calls=%d", calls)
			}
			if state == "admitted" {
				if err != nil {
					t.Fatal(err)
				}
			} else if code(err) != e.CodeEngineCapability {
				t.Fatalf("vendor result admitted: %v", err)
			}
			path, pathErr := sourceReceiptPath(opts.SourceRoot, fetch.Dest)
			if pathErr != nil {
				t.Fatal(pathErr)
			}
			receipt, exists, readErr := readSourceReceiptContext(t.Context(), path)
			if readErr != nil || exists != (state == "admitted") {
				t.Fatalf("receipt exists=%t err=%v", exists, readErr)
			}
			if exists && !slices.Equal(receipt.IgnoredSubmodules, []string{"third-party/a", "third-party/z"}) {
				t.Fatalf("receipt lost omissions: %+v", receipt)
			}
		})
	}
}

func TestSubmoduleGitFreeDescriptorCancellation(t *testing.T) {
	for _, phase := range []string{"before read", "during Git parse"} {
		t.Run(phase, func(t *testing.T) {
			root := t.TempDir()
			if err := os.WriteFile(filepath.Join(root, ".gitmodules"), []byte("[submodule \"nested\"]\npath = nested\n"), 0644); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			if phase == "before read" {
				cancel()
			} else {
				tools := t.TempDir()
				marker := filepath.Join(tools, "parsing")
				body := fmt.Sprintf("#!/bin/sh\nprintf parsing > %q\nexec /bin/sleep 30\n", marker)
				if err := os.WriteFile(filepath.Join(tools, "git"), []byte(body), 0700); err != nil {
					t.Fatal(err)
				}
				t.Setenv("PATH", tools+string(os.PathListSeparator)+os.Getenv("PATH"))
				done := make(chan struct{})
				go func() {
					defer close(done)
					ticker := time.NewTicker(5 * time.Millisecond)
					defer ticker.Stop()
					for {
						select {
						case <-ctx.Done():
							return
						case <-ticker.C:
							if _, err := os.Stat(marker); err == nil {
								cancel()
								return
							}
						}
					}
				}()
				defer func() { cancel(); <-done }()
				defer func() {
					if _, err := os.Stat(marker); err != nil {
						t.Errorf("descriptor parser was never entered: %v", err)
					}
				}()
			}
			paths, err := sourceBuildSubmodules(ctx, root, []string{"nested"})
			if code(err) != e.CodeTimeout || paths != nil {
				t.Fatalf("descriptor cancellation: paths=%v err=%v", paths, err)
			}
			if !errors.Is(ctx.Err(), context.Canceled) {
				t.Fatalf("descriptor parser was not explicitly canceled: %v", ctx.Err())
			}
		})
	}
}

func emptyDescriptorClosureFixture(t *testing.T) (ir.Node, string, RunOptions) {
	t.Helper()
	fetch, dir, opts := pristineClosureFixture(t)
	if err := os.WriteFile(filepath.Join(dir, ".gitmodules"), nil, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(dir, ".gitmodules"), 0o644); err != nil {
		t.Fatal(err)
	}
	sourceFixtureGit(t, dir, "add", ".gitmodules")
	sourceFixtureGit(t, dir, "-c", "user.name=Test", "-c", "user.email=test@example.test", "-c", "commit.gpgsign=false", "commit", "-qm", "empty descriptor")
	fetch.Commit = sourceFixtureGit(t, dir, "rev-parse", "HEAD")
	fetch.TreeHash = sourceFixtureGit(t, dir, "rev-parse", "HEAD^{tree}")
	return fetch, dir, opts
}

func TestEmptyDescriptorHostVendorMode(t *testing.T) {
	for _, mode := range []os.FileMode{0644, 0600, 0755} {
		t.Run(fmt.Sprintf("%o", mode), func(t *testing.T) {
			fetch, dir, opts := emptyDescriptorClosureFixture(t)
			fetch.VendorCmd, fetch.VendorSpecDigest = []string{"vendor"}, ""
			err := ensureSourceClosure(fetch, dir, opts, func() error { return os.Chmod(filepath.Join(dir, ".gitmodules"), mode) })
			want := e.Code("")
			if mode != 0644 {
				want = e.CodeEngineCapability
			}
			if code(err) != want {
				t.Fatalf("vendor mode guard: %v, want %s", err, want)
			}
			path, _ := sourceReceiptPath(opts.SourceRoot, fetch.Dest)
			_, exists, err := readSourceReceiptContext(t.Context(), path)
			if err != nil || exists != (want == "") {
				t.Fatalf("receipt exists=%t: %v", exists, err)
			}
		})
	}
}

func TestSourceCheckoutRequiresDescriptorForGitlinks(t *testing.T) {
	for _, state := range []string{"index only", "HEAD only", "deleted descriptor", "clean"} {
		t.Run(state, func(t *testing.T) {
			fetch, dir, opts := pristineClosureFixture(t)
			if err := ensureSourceClosure(fetch, dir, opts, nil); err != nil {
				t.Fatal(err)
			}
			receiptPath, err := sourceReceiptPath(opts.SourceRoot, fetch.Dest)
			if err != nil {
				t.Fatal(err)
			}
			receipt, exists, err := readSourceReceiptContext(t.Context(), receiptPath)
			if err != nil || !exists {
				t.Fatalf("receipt: %t / %v", exists, err)
			}
			switch state {
			case "index only", "HEAD only":
				sourceFixtureGit(t, dir, "update-index", "--add", "--cacheinfo", "160000,"+fetch.Commit+",deps/sub")
				if state == "HEAD only" {
					sourceFixtureGit(t, dir, "commit", "-qm", "undeclared gitlink")
					sourceFixtureGit(t, dir, "update-index", "--force-remove", "deps/sub")
				}
			case "deleted descriptor":
				descriptor := filepath.Join(dir, ".gitmodules")
				if err := os.WriteFile(descriptor, nil, 0o644); err != nil {
					t.Fatal(err)
				}
				sourceFixtureGit(t, dir, "add", ".gitmodules")
				sourceFixtureGit(t, dir, "commit", "-qm", "descriptor")
				if err := os.Remove(descriptor); err != nil {
					t.Fatal(err)
				}
			}
			for _, route := range []string{"checkout", "seed"} {
				var err error
				if route == "checkout" {
					_, err = sourceSubmodules(t.Context(), dir)
				} else {
					err = verifySeedClosure(t.Context(), fetch, dir, receipt.VendorSpecDigest, receipt, filepath.Join(dir, ".git"), nil)
				}
				want := e.CodeEngineCapability
				if state == "clean" {
					want = ""
				}
				if code(err) != want {
					t.Errorf("%s: %v, want %s", route, err, want)
				}
			}
		})
	}
}

func TestSnapshotSubmoduleAbsenceCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := checkSnapshotSubmoduleAbsence(ctx, t.TempDir(), []string{"deps/sub"}); code(err) != e.CodeTimeout || !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled absence inspection: %v", err)
	}
}
