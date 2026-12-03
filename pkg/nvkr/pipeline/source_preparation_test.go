// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

import (
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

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

func TestPreparedSourceAcquiresChildAndPatchesSymlink(t *testing.T) {
	for _, scenario := range []string{"valid", "held Linux", "forged parent receipt", "forged child receipt", "forged child material", "wrong child tree", "patch drift"} {
		t.Run(scenario, func(t *testing.T) {
			if scenario == "held Linux" && runtime.GOOS != "linux" {
				t.Skip("held source fetch is Linux-only")
			}
			valid := scenario == "valid" || scenario == "held Linux"
			child := t.TempDir()
			preparationGit(t, child, "init", "-q")
			if err := os.WriteFile(filepath.Join(child, "child.txt"), []byte("pinned child\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			preparationGit(t, child, "add", ".")
			commit, tree := preparationCommit(t, child)
			// Exercise an actual isolated Git fetch through the supported explicit
			// local redirect; the catalog/descriptor keep their canonical HTTPS URL.
			t.Setenv("GIT_CONFIG_COUNT", "1")
			t.Setenv("GIT_CONFIG_KEY_0", "url."+child+".insteadOf")
			t.Setenv("GIT_CONFIG_VALUE_0", "https://example.test/child.git")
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
			patch := "diff --git a/link b/link\nindex 0000000..0000000 120000\n--- a/link\n+++ b/link\n@@ -1 +1 @@\n-/target\n\\ No newline at end of file\n+target\n\\ No newline at end of file\n"
			preparation := &sourceinput.Preparation{Submodules: []sourceinput.Material{{Path: "deps/child", Repo: "https://example.test/child.git", Commit: commit, TreeHash: tree}},
				Patches: []sourceinput.Patch{{Name: "source.patch", SHA256: fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(patch))), Content: patch}}}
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
			if scenario == "held Linux" {
				// Stage the exact child Git database so the public hosted-child
				// route needs no external service in this descriptor lifecycle test.
				childNode, err := childSourceNode(preparation.Submodules[0])
				if err != nil {
					t.Fatal(err)
				}
				childDirectory := filepath.Join(dir, ".git/nvkr-materials", childNode.Dest)
				if err := os.MkdirAll(filepath.Dir(childDirectory), 0o755); err != nil {
					t.Fatal(err)
				}
				preparationGit(t, root, "clone", "--quiet", "--local", "--no-hardlinks", child, childDirectory)
				t.Chdir(filepath.Dir(root))
				workspace, err := HoldSourceWorkspace(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = workspace.Close() })
				options.SourceWorkspace, options.SourceRoot = workspace, filepath.Base(root)
			}
			err = (Local{}).fetch(node, options)
			if scenario == "wrong child tree" || scenario == "patch drift" {
				want := e.CodeUnpinnedSource
				if scenario == "wrong child tree" {
					want = e.CodeFetchFailed
				}
				if code(err) != want {
					t.Fatalf("fetch error=%v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got, err := os.Readlink(filepath.Join(dir, "link")); err != nil || got != "target" {
				t.Fatalf("patched link=%q: %v", got, err)
			}
			if got, err := os.ReadFile(filepath.Join(dir, "deps/child/child.txt")); err != nil || string(got) != "pinned child\n" {
				t.Fatalf("child=%q: %v", got, err)
			}
			if !valid {
				path := filepath.Join(dir, "target")
				if scenario == "forged child receipt" || scenario == "forged child material" {
					path = filepath.Join(dir, "deps/child/child.txt")
				}
				if err := os.WriteFile(path, []byte("forged bytes\n"), 0o644); err != nil {
					t.Fatal(err)
				}
				if scenario == "forged child material" {
					childNode, err := childSourceNode(preparation.Submodules[0])
					if err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(filepath.Join(dir, ".git/nvkr-materials", childNode.Dest, "child.txt"), []byte("forged bytes\n"), 0o644); err != nil {
						t.Fatal(err)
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
				receipt.ClosureDigest, err = sourceTreeDigestContext(t.Context(), dir)
				if err != nil {
					t.Fatal(err)
				}
				if err := writeSourceReceiptContext(t.Context(), receiptPath, receipt); err != nil {
					t.Fatal(err)
				}
			}
			_, err = InspectRestoredSource(t.Context(), node, root)
			if valid && err != nil {
				t.Fatal(err)
			}
			if !valid && code(err) != e.CodeFetchFailed {
				t.Fatalf("restore error=%v", err)
			}
		})
	}
}
