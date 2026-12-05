// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/sourceinput"
)

func preparationGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	command := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir}, args...)...)
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("fixture git %v: %v: %s", args, err, output)
	}
	return strings.TrimSpace(string(output))
}

func preparationCommit(t *testing.T, dir string) (string, string) {
	t.Helper()
	preparationGit(t, dir, "-c", "commit.gpgsign=false", "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-qm", "source fixture")
	return preparationGit(t, dir, "rev-parse", "HEAD"), preparationGit(t, dir, "rev-parse", "HEAD^{tree}")
}

type preparationMutationWriter struct {
	t         *testing.T
	directory string
	mutated   bool
	trigger   string
	remaining int
	before    string
	content   string
}

func (w *preparationMutationWriter) Write(data []byte) (int, error) {
	if !w.mutated && strings.Contains(string(data), w.trigger) {
		w.remaining--
		if w.remaining != 0 {
			return len(data), nil
		}
		w.mutated = true
		var err error
		w.before, err = sourceTreeDigestAdmittedContext(w.t.Context(), w.directory, nil)
		if err != nil {
			w.t.Fatal(err)
		}
		content := w.content
		if content == "" {
			content = "changed after preparation\n"
		}
		if err := os.WriteFile(filepath.Join(w.directory, "target"), []byte(content), 0o644); err != nil {
			w.t.Fatal(err)
		}
	}
	return len(data), nil
}

func TestPreparedSourceRejectsSharedSeedBeforeWorkspace(t *testing.T) {
	preparation := &sourceinput.Preparation{Submodules: []sourceinput.Material{{Path: "child", Repo: "https://example.test/child.git", Commit: strings.Repeat("a", 40), TreeHash: strings.Repeat("b", 40)}}}
	digest, err := sourceinput.Digest(preparation)
	if err != nil {
		t.Fatal(err)
	}
	prepared := ir.Node{Kind: ir.KindFetch, SourcePreparation: preparation, SourcePreparationDigest: digest}
	for _, scenario := range []struct {
		name           string
		consumer, seed ir.Node
	}{
		{"prepared consumer", prepared, ir.Node{Kind: ir.KindFetch}},
		{"prepared seed", ir.Node{Kind: ir.KindFetch}, prepared},
		{"seed digest only", ir.Node{Kind: ir.KindFetch}, ir.Node{Kind: ir.KindFetch, SourcePreparationDigest: digest}},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			// No workspace exists: this unsupported combination must be refused
			// before borrowing or creating either source directory.
			err := (Local{}).fetch(scenario.consumer, RunOptions{Ctx: t.Context(), SourceSeed: &SourceSeed{Instruction: scenario.seed}})
			if code(err) != e.CodeEngineCapability || !strings.Contains(err.Error(), "prepared sources require independent acquisition") {
				t.Fatalf("prepared shared-source admission: %v", err)
			}
		})
	}
}

func TestPreparedSourceIgnoresProcessUmask(t *testing.T) {
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, mask := range []string{"002", "022", "077"} {
		t.Run(mask, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
			defer cancel()
			cmd := exec.CommandContext(ctx, "/bin/sh", "-c", `umask "$1"; exec "$2" -test.run '^TestPreparedSourceAcquiresChildAndPatchesSymlink$/(valid|nested_child)$' -test.timeout=4m`, "source-mask", mask, binary)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("prepared source under mask %s: %v\n%s", mask, err, out)
			}
		})
	}
}

func TestPreparedSourceAcquiresChildAndPatchesSymlink(t *testing.T) {
	for _, scenario := range []string{"valid", "held Linux", "held cold Linux", "nested child", "retry without receipt", "unpatched retry without receipt", "forged without receipt", "mutation after preparation", "mutation after comparison", "receipt changed before reconstruction", "forged parent receipt", "forged child receipt", "forged child material", "forged object", "forged child object", "fetch reuse", "fetch preparation drift", "wrong child tree", "patch drift", "unpatched", "patch introduces escape", "absolute child link"} {
		t.Run(scenario, func(t *testing.T) {
			held := strings.HasPrefix(scenario, "held ")
			if held && runtime.GOOS != "linux" {
				t.Skip("held source fetch is Linux-only")
			}
			valid := scenario == "valid" || held || scenario == "nested child" || scenario == "retry without receipt" || scenario == "unpatched" || scenario == "unpatched retry without receipt" || scenario == "patch introduces escape" || scenario == "absolute child link"
			child := t.TempDir()
			preparationGit(t, child, "init", "-q")
			if err := os.WriteFile(filepath.Join(child, "child.txt"), []byte("pinned child\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if scenario == "absolute child link" {
				if err := os.Symlink("/outside", filepath.Join(child, "unsafe")); err != nil {
					t.Fatal(err)
				}
			}
			var nested *sourceinput.Preparation
			var leaf string
			if scenario == "nested child" {
				leaf = t.TempDir()
				preparationGit(t, leaf, "init", "-q")
				if err := os.WriteFile(filepath.Join(leaf, "leaf.txt"), []byte("nested pinned child\n"), 0o644); err != nil {
					t.Fatal(err)
				}
				preparationGit(t, leaf, "add", ".")
				leafCommit, leafTree := preparationCommit(t, leaf)
				if err := os.WriteFile(filepath.Join(child, ".gitmodules"), []byte("[submodule \"leaf\"]\npath=deps/leaf\nurl=https://example.test/leaf.git\n"), 0o644); err != nil {
					t.Fatal(err)
				}
				nested = &sourceinput.Preparation{Submodules: []sourceinput.Material{{Path: "deps/leaf", Repo: "https://example.test/leaf.git", Commit: leafCommit, TreeHash: leafTree}}}
			}
			preparationGit(t, child, "add", ".")
			if nested != nil {
				preparationGit(t, child, "update-index", "--add", "--cacheinfo", "160000,"+nested.Submodules[0].Commit+",deps/leaf")
			}
			commit, tree := preparationCommit(t, child)
			// Exercise an actual isolated Git fetch through the supported explicit
			// local redirect; the catalog/descriptor keep their canonical HTTPS URL.
			t.Setenv("GIT_CONFIG_COUNT", "1")
			t.Setenv("GIT_CONFIG_KEY_0", "url."+child+".insteadOf")
			t.Setenv("GIT_CONFIG_VALUE_0", "https://example.test/child.git")
			if leaf != "" {
				t.Setenv("GIT_CONFIG_COUNT", "2")
				t.Setenv("GIT_CONFIG_KEY_1", "url."+leaf+".insteadOf")
				t.Setenv("GIT_CONFIG_VALUE_1", "https://example.test/leaf.git")
			}
			root := t.TempDir()
			dir := filepath.Join(root, "parent")
			if err := os.Mkdir(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			preparationGit(t, dir, "init", "-q")
			// A nonexistent branch label must never replace the exact gitlink pin.
			if err := os.WriteFile(filepath.Join(dir, ".gitmodules"), []byte("[submodule \"child\"]\npath = deps/child\nurl = https://example.test/child.git\nbranch = must-not-resolve\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "target"), []byte("service\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("/target", filepath.Join(dir, "link")); err != nil {
				t.Fatal(err)
			}
			preparationGit(t, dir, "add", ".")
			preparationGit(t, dir, "update-index", "--add", "--cacheinfo", "160000,"+commit+",deps/child")
			parentCommit, parentTree := preparationCommit(t, dir)
			// This parent is an already-checked-out fixture; give it the modes
			// produced by normalized Git checkout even in the umask subprocess.
			for _, name := range []string{".gitmodules", "target"} {
				if err := os.Chmod(filepath.Join(dir, name), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			patch := "diff --git a/link b/link\nindex 0000000..0000000 120000\n--- a/link\n+++ b/link\n@@ -1 +1 @@\n-/target\n\\ No newline at end of file\n+target\n\\ No newline at end of file\n"
			if scenario == "patch introduces escape" {
				patch = strings.Replace(patch, "+target\n", "+../outside\n", 1)
			}
			preparation := &sourceinput.Preparation{Submodules: []sourceinput.Material{{Path: "deps/child", Repo: "https://example.test/child.git", Commit: commit, TreeHash: tree, Preparation: nested}},
				Patches: []sourceinput.Patch{{Name: "source.patch", SHA256: fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(patch))), Content: patch}}}
			if scenario == "unpatched" || scenario == "unpatched retry without receipt" {
				preparation.Patches = nil
			}
			if scenario == "wrong child tree" {
				preparation.Submodules[0].TreeHash = strings.Repeat("a", 40)
			}
			digest, err := sourceinput.Digest(preparation)
			if err != nil {
				t.Fatal(err)
			}
			if scenario == "patch drift" {
				preparation.Patches[0].Content += "forged\n"
			}
			vendor, err := ir.VendorSpecIdentity(nil, "")
			if err != nil {
				t.Fatal(err)
			}
			node := ir.Node{Kind: ir.KindFetch, ID: "fetch-parent", Repo: "https://example.test/parent.git", Commit: parentCommit, TreeHash: parentTree, Dest: "parent", Network: ir.NetworkDefault,
				VendorSpecDigest: vendor, SourcePreparation: preparation, SourcePreparationDigest: digest}
			options := RunOptions{Ctx: t.Context(), SourceRoot: root, Stdout: io.Discard, Stderr: io.Discard}
			mutation := &preparationMutationWriter{t: t, directory: dir, trigger: "fetch-parent — prepare elapsed", remaining: 1}
			if scenario == "mutation after comparison" {
				// Initial recovery probe, then the single final receipt comparison.
				mutation.trigger, mutation.remaining = "fetch-parent — reconstruct and compare elapsed", 2
			}
			if strings.HasPrefix(scenario, "mutation after ") {
				options.progress = &progressSink{w: mutation}
			}
			var gitCalls string
			if held {
				// Cover both an existing child database and cold acquisition through
				// a controlled local transport, without an external service.
				childNode, err := childSourceNode(preparation.Submodules[0])
				if err != nil {
					t.Fatal(err)
				}
				childDirectory := filepath.Join(dir, ".git/nvkr-materials", childNode.Dest)
				if err := os.MkdirAll(filepath.Dir(childDirectory), 0o755); err != nil {
					t.Fatal(err)
				}
				if scenario == "held Linux" {
					preparationGit(t, root, "clone", "--quiet", "--local", "--no-hardlinks", child, childDirectory)
				} else {
					if _, err := os.Lstat(childDirectory); !os.IsNotExist(err) {
						t.Fatalf("cold fixture already has child: %v", err)
					}
					gitCalls, options.SourceGitEnvironment = preparedChildGitFixture(t, child, node.Repo)
				}
				t.Chdir(filepath.Dir(root))
				workspace, err := HoldSourceWorkspace(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = workspace.Close() })
				options.SourceWorkspace, options.SourceRoot = workspace, filepath.Base(root)
			}
			if scenario == "fetch preparation drift" {
				if err := os.WriteFile(filepath.Join(dir, "target"), []byte("unreceipted drift\n"), 0o644); err != nil {
					t.Fatal(err)
				}
				_, err = prepareFetchedSource(node, dir, options)
			} else {
				err = (Local{}).fetch(node, options)
			}
			if scenario == "mutation after comparison" {
				if err != nil || !mutation.mutated {
					t.Fatalf("mutation fixture: %v, mutated=%t", err, mutation.mutated)
				}
				path, pathErr := sourceReceiptPath(root, node.Dest)
				if pathErr != nil {
					t.Fatal(pathErr)
				}
				receipt, exists, readErr := readSourceReceiptContext(t.Context(), path)
				if readErr != nil || !exists || receipt.ClosureDigest != mutation.before {
					t.Fatalf("receipt did not retain the compared digest: %+v %v", receipt, readErr)
				}
				if _, err := InspectRestoredSource(t.Context(), node, root); code(err) != e.CodeFetchFailed {
					t.Fatalf("post-comparison mutation accepted: %v", err)
				}
				return
			}
			if scenario == "mutation after preparation" {
				if !mutation.mutated {
					t.Fatal("mutation fixture did not run")
				}
				path, pathErr := sourceReceiptPath(root, node.Dest)
				if pathErr != nil {
					t.Fatal(pathErr)
				}
				if _, exists, readErr := readSourceReceiptContext(t.Context(), path); readErr != nil || exists {
					t.Fatalf("mutation issued a receipt: exists=%t: %v", exists, readErr)
				}
			}
			if scenario == "wrong child tree" || scenario == "patch drift" || scenario == "fetch preparation drift" || scenario == "mutation after preparation" {
				want := e.CodeFetchFailed
				if scenario == "patch drift" {
					want = e.CodeUnpinnedSource
				}
				if code(err) != want {
					t.Fatalf("fetch error=%v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if gitCalls != "" {
				calls, err := os.ReadFile(gitCalls)
				if err != nil || strings.Count(string(calls), "fetch child\n") != 1 || !strings.Contains(string(calls), "apply\n") || !strings.Contains(string(calls), "fsck\n") {
					t.Fatalf("selected Git did not fetch child, export and patch: %q, %v", calls, err)
				}
				if err := (Local{}).fetch(node, options); err != nil {
					t.Fatalf("held cold reuse: %v", err)
				}
				calls, err = os.ReadFile(gitCalls)
				if err != nil || strings.Count(string(calls), "fetch child\n") != 1 {
					t.Fatalf("reuse fetched again: %q, %v", calls, err)
				}
			}
			wantLink := "target"
			switch scenario {
			case "unpatched", "unpatched retry without receipt":
				wantLink = "/target"
			case "patch introduces escape":
				wantLink = "../outside"
			}
			if got, err := os.Readlink(filepath.Join(dir, "link")); err != nil || got != wantLink {
				t.Fatalf("patched link=%q: %v", got, err)
			}
			if got, err := os.ReadFile(filepath.Join(dir, "deps/child/child.txt")); err != nil || string(got) != "pinned child\n" {
				t.Fatalf("child=%q: %v", got, err)
			}
			if scenario == "absolute child link" {
				if got, err := os.Readlink(filepath.Join(dir, "deps/child/unsafe")); err != nil || got != "/outside" {
					t.Fatalf("child link text=%q: %v", got, err)
				}
			}
			if nested != nil {
				if got, err := os.ReadFile(filepath.Join(dir, "deps/child/deps/leaf/leaf.txt")); err != nil || string(got) != "nested pinned child\n" {
					t.Fatalf("nested child=%q: %v", got, err)
				}
			}
			if !valid {
				path := filepath.Join(dir, "target")
				if scenario == "forged child receipt" || scenario == "forged child material" || scenario == "forged child object" {
					path = filepath.Join(dir, "deps/child/child.txt")
				}
				if err := os.WriteFile(path, []byte("forged bytes\n"), 0o644); err != nil {
					t.Fatal(err)
				}
				if scenario == "forged object" {
					forgePreparedObject(t, dir, "target")
				}
				if scenario == "forged child receipt" || scenario == "forged child material" || scenario == "forged child object" {
					childNode, err := childSourceNode(preparation.Submodules[0])
					if err != nil {
						t.Fatal(err)
					}
					stored := filepath.Join(dir, ".git/nvkr-materials", childNode.Dest)
					if err := os.WriteFile(filepath.Join(stored, "child.txt"), []byte("forged bytes\n"), 0o644); err != nil {
						t.Fatal(err)
					}
					if scenario == "forged child object" {
						unpackPreparedObjects(t, stored)
						forgePreparedObject(t, stored, "child.txt")
					}
					if scenario == "forged child receipt" {
						childReceiptPath, err := sourceReceiptPath(filepath.Dir(stored), childNode.Dest)
						if err != nil {
							t.Fatal(err)
						}
						childReceipt, exists, err := readSourceReceiptContext(t.Context(), childReceiptPath)
						if err != nil || !exists {
							t.Fatalf("missing child receipt: %v", err)
						}
						childReceipt.ClosureDigest, err = sourceTreeDigestContext(t.Context(), stored)
						if err != nil {
							t.Fatal(err)
						}
						if err := writeSourceReceiptContext(t.Context(), childReceiptPath, childReceipt); err != nil {
							t.Fatal(err)
						}
					}
				}
				receiptPath, err := sourceReceiptPath(root, node.Dest)
				if err != nil {
					t.Fatal(err)
				}
				receipt, _, err := readSourceReceiptContext(t.Context(), receiptPath)
				if err != nil {
					t.Fatal(err)
				}
				receipt.ClosureDigest, err = sourceTreeDigestAdmittedContext(t.Context(), dir, nil)
				if err != nil {
					t.Fatal(err)
				}
				if err := writeSourceReceiptContext(t.Context(), receiptPath, receipt); err != nil {
					t.Fatal(err)
				}
			}
			if scenario == "receipt changed before reconstruction" {
				mutation.trigger, mutation.remaining = "fetch-parent — reconstruct and compare started", 1
				mutation.content = "service\n"
				options.progress = &progressSink{w: mutation}
				err = (Local{}).fetch(node, options)
				if !mutation.mutated || code(err) != e.CodeFetchFailed || !strings.Contains(err.Error(), "closure changed during reconstruction") {
					t.Fatalf("receipt drift was not rejected after reconstruction: mutated=%t error=%v", mutation.mutated, err)
				}
				return
			}
			if strings.HasSuffix(scenario, "without receipt") {
				var path string
				path, err = sourceReceiptPath(root, node.Dest)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.Rename(path, filepath.Join(t.TempDir(), "interrupted-receipt")); err != nil {
					t.Fatal(err)
				}
				err = (Local{}).fetch(node, options)
			} else if scenario == "fetch reuse" {
				err = (Local{}).fetch(node, options)
			} else {
				_, err = InspectRestoredSource(t.Context(), node, root)
			}
			if valid && err != nil {
				t.Fatal(err)
			}
			if !valid && code(err) != e.CodeFetchFailed {
				t.Fatalf("restore error=%v", err)
			}
			if scenario == "valid" {
				checkPreparedSubmoduleBoundaries(t, node, dir, options)
			}
		})
	}
}

func preparedChildGitFixture(t *testing.T, childRepository, parentRepository string) (string, []string) {
	t.Helper()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	wrapper := t.TempDir()
	calls := filepath.Join(wrapper, "calls")
	quote := func(value string) string { return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'" }
	// A trusted test transport maps just the canonical child URL to a local
	// repository. It observes the production environment before adding that map.
	script := "#!/bin/sh\nset -eu\n[ -z \"${NVKR_SOURCE_TOKEN+x}\" ] || exit 91\n" +
		"[ \"$GIT_CONFIG_COUNT\" = 1 ] && [ \"$GIT_CONFIG_KEY_0\" = credential.helper ] && [ -z \"$GIT_CONFIG_VALUE_0\" ] || exit 92\n" +
		"[ \"$GIT_ATTR_NOSYSTEM\" = 1 ] || exit 93\n" +
		"for arg do\ncase \"$arg\" in\nhttps://example.test/child.git) printf 'fetch child\\n' >> " + quote(calls) + ";;\n" +
		"fsck|apply) printf '%s\\n' \"$arg\" >> " + quote(calls) + ";;\nesac\ndone\n" +
		"export GIT_ALLOW_PROTOCOL=https:file\nexec " + quote(git) + " -c " + quote("url."+childRepository+".insteadOf=https://example.test/child.git") + " \"$@\"\n"
	if err := os.WriteFile(filepath.Join(wrapper, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	path := wrapper + string(os.PathListSeparator) + os.Getenv("PATH")
	return calls, sourceGitPrivateTestEnvironment(t, parentRepository, path)
}

func unpackPreparedObjects(t *testing.T, directory string) {
	t.Helper()
	// Git can prefer a packed object over a forged loose object. Move the
	// packs outside the repository before unpacking so this fixture tests fsck.
	packs := filepath.Join(t.TempDir(), "packs")
	if err := os.Rename(filepath.Join(directory, ".git", "objects", "pack"), packs); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(packs)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".pack") {
			continue
		}
		file, err := os.Open(filepath.Join(packs, entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		command := exec.CommandContext(t.Context(), "git", "-C", directory, "unpack-objects", "-q")
		command.Stdin = file
		output, runErr := command.CombinedOutput()
		closeErr := file.Close()
		if runErr != nil || closeErr != nil {
			t.Fatalf("unpack child fixture: %v, close: %v: %s", runErr, closeErr, output)
		}
	}
}

func forgePreparedObject(t *testing.T, directory, tracked string) {
	t.Helper()
	good := preparationGit(t, directory, "rev-parse", "HEAD:"+tracked)
	evil := preparationGit(t, directory, "hash-object", "-w", filepath.Join(directory, tracked))
	objects := filepath.Join(directory, ".git", "objects")
	if err := os.MkdirAll(filepath.Join(objects, good[:2]), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(objects, evil[:2], evil[2:]), filepath.Join(objects, good[:2], good[2:])); err != nil {
		t.Fatal(err)
	}
}

func TestPreparedSourceIdentityGuards(t *testing.T) {
	for _, scenario := range []string{"cache key", "restore receipt", "build receipt"} {
		t.Run(scenario, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "sources")
			directory := filepath.Join(root, "source")
			if err := os.MkdirAll(directory, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(directory, "payload"), []byte("verified bytes\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			closure, err := sourceTreeDigestContext(t.Context(), directory)
			if err != nil {
				t.Fatal(err)
			}
			vendor, err := ir.VendorSpecIdentity(nil, "")
			if err != nil {
				t.Fatal(err)
			}
			receipt := sourceReceipt{Schema: sourceReceiptSchema, Commit: strings.Repeat("a", 40), TreeHash: strings.Repeat("b", 40), VendorSpecDigest: vendor, ClosureDigest: closure, SourcePreparationDigest: "sha256:" + strings.Repeat("1", 64)}
			node := ir.Node{Kind: ir.KindBuild, Component: "fixture", SourceDest: "source", SourceCommit: receipt.Commit, SourceTreeHash: receipt.TreeHash, VendorSpecDigest: vendor, SourcePreparationDigest: receipt.SourcePreparationDigest}
			other := "sha256:" + strings.Repeat("2", 64)
			switch scenario {
			case "cache key":
				first, err := preparedSourceKey(node, nil, closure)
				if err != nil {
					t.Fatal(err)
				}
				node.SourcePreparationDigest = other
				second, err := preparedSourceKey(node, nil, closure)
				if err != nil || first == second {
					t.Fatalf("different preparations share cache identity: %v", err)
				}
			case "restore receipt":
				fetch := ir.Node{Kind: ir.KindFetch, Dest: "source", Commit: receipt.Commit, TreeHash: receipt.TreeHash, SourcePreparationDigest: receipt.SourcePreparationDigest}
				if err := verifyRestoredClosure(t.Context(), fetch, directory, vendor, receipt); err != nil {
					t.Fatal(err)
				}
				fetch.SourcePreparationDigest = other
				if err := verifyRestoredClosure(t.Context(), fetch, directory, vendor, receipt); code(err) != e.CodeFetchFailed {
					t.Fatalf("mismatched restored preparation: %v", err)
				}
			case "build receipt":
				path, err := sourceReceiptPath(root, "source")
				if err != nil {
					t.Fatal(err)
				}
				if err := writeSourceReceiptContext(t.Context(), path, receipt); err != nil {
					t.Fatal(err)
				}
				node.SourcePreparationDigest = other
				result, err := materializeSourceUncached(node, RunOptions{Ctx: t.Context(), SourceRoot: root})
				if result != nil {
					result.cleanup()
				}
				if code(err) != e.CodeBuildFailed {
					t.Fatalf("mismatched build preparation: %v", err)
				}
			}
		})
	}
}
