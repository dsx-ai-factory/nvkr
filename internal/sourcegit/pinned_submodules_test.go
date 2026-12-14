// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sourcegit

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func submoduleFixture(t *testing.T, descriptor string) (directory, commit, tree string, pins []SubmodulePin) {
	t.Helper()
	directory, _ = localFixtureRepository(t)
	child, childCommit := localFixtureRepository(t)
	pins = []SubmodulePin{{Path: "deps/child", Repository: "https://example.test/child.git", Commit: childCommit,
		TreeHash: localFixtureGit(t, child, "rev-parse", "HEAD^{tree}")}}
	if descriptor == "" {
		descriptor = "[submodule \"child\"]\n\tpath = deps/child\n\turl = https://example.test/child.git\n\tignore = dirty\n"
	}
	if err := os.WriteFile(filepath.Join(directory, ".gitmodules"), []byte(descriptor), 0o644); err != nil {
		t.Fatal(err)
	}
	localFixtureGit(t, directory, "add", ".gitmodules")
	localFixtureGit(t, directory, "update-index", "--add", "--cacheinfo", "160000,"+childCommit+",deps/child")
	localFixtureGit(t, directory, "-c", "commit.gpgsign=false", "commit", "-qm", "submodule fixture")
	return directory, localFixtureGit(t, directory, "rev-parse", "HEAD"), localFixtureGit(t, directory, "rev-parse", "HEAD^{tree}"), pins
}

func TestInspectPinnedSubmodules(t *testing.T) {
	for _, scenario := range []string{"exact", "wrong parent commit", "wrong parent tree", "wrong gitlink", "wrong repository", "extra material", "undeclared gitlink", "undeclared gitlink and descriptor", "staged gitlink", "staged descriptor", "hidden descriptor edit", "descriptor symlink", "callback configuration", "canceled", "nil context"} {
		t.Run(scenario, func(t *testing.T) {
			directory, commit, tree, pins := submoduleFixture(t, "")
			ctx := t.Context()
			want := e.Code("")
			wantPath := ""
			switch scenario {
			case "wrong parent commit":
				commit, want = strings.Repeat("a", 40), e.CodeUnpinnedSource
			case "wrong parent tree":
				tree, want = strings.Repeat("a", 40), e.CodeUnpinnedSource
			case "wrong gitlink":
				pins[0].Commit, want = strings.Repeat("a", 40), e.CodeUnpinnedSource
			case "wrong repository":
				pins[0].Repository, want = "https://example.test/foreign.git", e.CodeUnpinnedSource
			case "extra material":
				pins = append(pins, SubmodulePin{Path: "extra", Repository: pins[0].Repository, Commit: pins[0].Commit, TreeHash: pins[0].TreeHash})
				want = e.CodeUnpinnedSource
				wantPath = "extra"
			case "undeclared gitlink", "undeclared gitlink and descriptor":
				localFixtureGit(t, directory, "update-index", "--add", "--cacheinfo", "160000,"+pins[0].Commit+",deps/undeclared")
				if scenario == "undeclared gitlink and descriptor" {
					localFixtureGit(t, directory, "config", "--file", ".gitmodules", "submodule.undeclared.path", "deps/undeclared")
					localFixtureGit(t, directory, "config", "--file", ".gitmodules", "submodule.undeclared.url", "https://example.test/undeclared.git")
					localFixtureGit(t, directory, "add", ".gitmodules")
				}
				localFixtureGit(t, directory, "-c", "commit.gpgsign=false", "commit", "-qm", "undeclared gitlink fixture")
				commit = localFixtureGit(t, directory, "rev-parse", "HEAD")
				tree = localFixtureGit(t, directory, "rev-parse", "HEAD^{tree}")
				want, wantPath = e.CodeUnpinnedSource, "deps/undeclared"
			case "staged gitlink":
				localFixtureGit(t, directory, "update-index", "--cacheinfo", "160000,"+strings.Repeat("a", 40)+",deps/child")
				want = e.CodeFetchFailed
			case "staged descriptor", "hidden descriptor edit":
				if err := os.WriteFile(filepath.Join(directory, ".gitmodules"), []byte("[submodule \"child\"]\npath=elsewhere\n"), 0o644); err != nil {
					t.Fatal(err)
				}
				if scenario == "staged descriptor" {
					localFixtureGit(t, directory, "add", ".gitmodules")
				} else {
					localFixtureGit(t, directory, "update-index", "--assume-unchanged", ".gitmodules")
				}
				want = e.CodeFetchFailed
			case "descriptor symlink":
				original := filepath.Join(directory, ".gitmodules")
				if err := os.Rename(original, original+".saved"); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(original+".saved", original); err != nil {
					t.Fatal(err)
				}
				want = e.CodeFetchFailed
			case "callback configuration":
				localFixtureGit(t, directory, "config", "filter.poison.clean", "must-not-run")
				want = e.CodeEngineCapability
			case "canceled":
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(ctx)
				cancel()
				want = e.CodeTimeout
			case "nil context":
				ctx, want = nil, e.CodeUsage
			}
			err := InspectPinnedSubmodules(ctx, []string{"PATH=" + os.Getenv("PATH")}, directory, commit, tree, pins)
			if got := errorCode(err); got != want {
				t.Fatalf("inspection error=%v, want code %s", err, want)
			}
			if wantPath != "" && (err == nil || !strings.Contains(err.Error(), wantPath) || !strings.Contains(err.Error(), "gitlinks")) {
				t.Fatalf("gitlink set refusal must identify %q: %v", wantPath, err)
			}
			if err != nil {
				return
			}
			// No admission leaks to ordinary execution, and inspection never
			// creates or enters a child's worktree.
			_, err = LocalCommand(t.Context(), []string{"PATH=" + os.Getenv("PATH")}, directory, "status", "--porcelain")
			if err != nil {
				t.Fatalf("ordinary source omission admission failed: %v", err)
			}
			if _, err := os.Lstat(filepath.Join(directory, "deps")); !os.IsNotExist(err) {
				t.Fatalf("inspection created child workspace: %v", err)
			}
			if err := os.MkdirAll(filepath.Join(directory, "deps/child"), 0755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(directory, "deps/child/payload"), []byte("not authenticated\n"), 0644); err != nil {
				t.Fatal(err)
			}
			if _, err := LocalCommand(t.Context(), os.Environ(), directory, "status", "--porcelain"); errorCode(err) != e.CodeEngineCapability {
				t.Fatalf("pinned inspection leaked populated-child admission to ordinary Git: %v", err)
			}
		})
	}
}

func TestPinnedSubmoduleDescriptorAdmission(t *testing.T) {
	base := "[submodule \"child\"]\npath = deps/child\nurl = https://example.test/child.git\n"
	for _, row := range []struct {
		name, descriptor string
		want             e.Code
	}{
		{"git syntax quoting", "[submodule \"a.b\"]\npath = \"deps/child\"\nurl = \"https://example.test/child.git\"\n", ""},
		{"missing path", "[submodule \"child\"]\nurl=https://example.test/child.git\n", e.CodeFetchFailed},
		{"duplicate path", base + "path=deps/child\n", e.CodeFetchFailed},
		{"duplicate URL", base + "url=https://example.test/child.git\n", e.CodeFetchFailed},
		{"undeclared child", base + "[submodule \"other\"]\npath=other\nurl=https://example.test/other.git\n", e.CodeUnpinnedSource},
		{"relative URL", strings.ReplaceAll(base, "https://example.test/child.git", "../child.git"), e.CodeUnpinnedSource},
		{"custom update", base + "update=!must-not-run\n", e.CodeEngineCapability},
		{"descriptive branch with exact gitlink", base + "branch=main\n", ""},
		{"empty branch metadata", base + "branch=\n", e.CodeEngineCapability},
		{"include delegation", base + "[include]\npath=/must-not-read\n", e.CodeFetchFailed},
		{"invalid ignore", base + "ignore=arbitrary\n", e.CodeEngineCapability},
	} {
		t.Run(row.name, func(t *testing.T) {
			directory, commit, tree, pins := submoduleFixture(t, row.descriptor)
			err := InspectPinnedSubmodules(t.Context(), []string{"PATH=" + os.Getenv("PATH")}, directory, commit, tree, pins)
			if got := errorCode(err); got != row.want {
				t.Fatalf("inspection error=%v, want code %s", err, row.want)
			}
			if row.name == "undeclared child" && (err == nil || !strings.Contains(err.Error(), `"other"`)) {
				t.Fatalf("descriptor set refusal must identify the unmatched path: %v", err)
			}
		})
	}
}

func TestSubmodulePinSetBounds(t *testing.T) {
	pin := SubmodulePin{Path: "deps/child", Repository: "https://example.test/child.git", Commit: strings.Repeat("a", 40), TreeHash: strings.Repeat("b", 40)}
	valid := make([]SubmodulePin, 257)
	for i := range valid {
		valid[i] = pin
		valid[i].Path = fmt.Sprintf("deps/child-%03d", i)
	}
	for _, row := range []struct {
		name string
		pins []SubmodulePin
		want e.Code
	}{
		{"empty", nil, e.CodeInvalidCatalog},
		{"duplicate", []SubmodulePin{pin, pin}, e.CodeInvalidCatalog},
		{"unsorted", []SubmodulePin{{Path: "z", Repository: pin.Repository, Commit: pin.Commit, TreeHash: pin.TreeHash}, pin}, e.CodeInvalidCatalog},
		{"nested", []SubmodulePin{pin, {Path: "deps/child/nested", Repository: pin.Repository, Commit: pin.Commit, TreeHash: pin.TreeHash}}, e.CodeInvalidCatalog},
		{"maximum valid set", valid[:256], ""},
		{"excessive", valid, e.CodeInvalidCatalog},
	} {
		t.Run(row.name, func(t *testing.T) {
			if err := validateSubmodulePins(row.pins); errorCode(err) != row.want {
				t.Fatalf("material set error=%v, want %s", err, row.want)
			}
		})
	}
}

func TestSubmoduleTreeRecordAdmission(t *testing.T) {
	sha := strings.Repeat("a", 40)
	descriptor := "100644 blob " + sha + "\t.gitmodules\x00"
	gitlink := "160000 commit " + sha + "\tdeps/child\x00"
	for _, row := range []struct {
		name, data string
		valid      bool
	}{
		{"complete", descriptor + gitlink, true},
		{"missing descriptor", gitlink, false},
		{"duplicate gitlink", descriptor + gitlink + gitlink, false},
		{"duplicate descriptor", descriptor + descriptor + gitlink, false},
		{"symlink descriptor", strings.Replace(descriptor, "100644", "120000", 1) + gitlink, false},
		{"unterminated", descriptor + strings.TrimSuffix(gitlink, "\x00"), false},
		{"malformed", descriptor + "160000\tdeps/child\x00", false},
		{"escaping", descriptor + strings.Replace(gitlink, "deps/child", "../child", 1), false},
		{"metadata", descriptor + strings.Replace(gitlink, "deps/child", ".git/child", 1), false},
	} {
		t.Run(row.name, func(t *testing.T) {
			links, _, err := submoduleTree([]byte(row.data))
			if row.valid {
				if err != nil || links["deps/child"] != sha {
					t.Fatalf("exact gitlink lost: %v, %v", links, err)
				}
			} else if errorCode(err) != e.CodeFetchFailed {
				t.Fatalf("invalid tree records admitted: %v", err)
			}
		})
	}
}

func TestSubmodulePinsRejectBeforeFilesystemWork(t *testing.T) {
	valid := SubmodulePin{Path: "deps/child", Repository: "https://example.test/child.git", Commit: strings.Repeat("a", 40), TreeHash: strings.Repeat("b", 40)}
	for _, row := range []struct {
		name string
		edit func(*SubmodulePin)
		want e.Code
	}{
		{"escaping path", func(p *SubmodulePin) { p.Path = "../child" }, e.CodeInvalidCatalog},
		{"metadata path", func(p *SubmodulePin) { p.Path = "deps/.GiT/child" }, e.CodeInvalidCatalog},
		{"floating commit", func(p *SubmodulePin) { p.Commit = "main" }, e.CodeUnpinnedSource},
		{"missing tree", func(p *SubmodulePin) { p.TreeHash = "" }, e.CodeUnpinnedSource},
		{"credential URL", func(p *SubmodulePin) { p.Repository = "https://synthetic@example.test/child" }, e.CodeEngineCapability},
		{"empty query", func(p *SubmodulePin) { p.Repository += "?" }, e.CodeEngineCapability},
		{"empty fragment", func(p *SubmodulePin) { p.Repository += "#" }, e.CodeEngineCapability},
		{"remote helper", func(p *SubmodulePin) { p.Repository = "ext::must-not-run" }, e.CodeEngineCapability},
		{"relative URL", func(p *SubmodulePin) { p.Repository = "../child" }, e.CodeEngineCapability},
	} {
		t.Run(row.name, func(t *testing.T) {
			pin := valid
			row.edit(&pin)
			err := InspectPinnedSubmodules(t.Context(), nil, "/nonexistent/submodule-inspection", valid.Commit, valid.TreeHash, []SubmodulePin{pin})
			if got := errorCode(err); got != row.want {
				t.Fatalf("admission error=%v, want code %s", err, row.want)
			}
		})
	}
}

func TestSubmoduleIndexQueryErrors(t *testing.T) {
	directory, commit, tree, pins := submoduleFixture(t, "")
	exitOne := exec.CommandContext(t.Context(), "/bin/sh", "-c", "exit 1").Run()
	for _, row := range []struct {
		name    string
		failure error
		want    e.Code
	}{
		{"index mismatch", e.Wrap(e.CodeEngineCapability, exitOne, "Git diff"), e.CodeFetchFailed},
		{"timeout", e.Wrap(e.CodeTimeout, context.DeadlineExceeded, "query deadline"), e.CodeTimeout},
		{"bounded output", e.New(e.CodeEngineCapability, "query output exceeded bound"), e.CodeEngineCapability},
	} {
		t.Run(row.name, func(t *testing.T) {
			called := false
			query := func(_ int, args ...string) ([]byte, error) {
				if args[0] == "diff" {
					called = true
					return nil, row.failure
				}
				return []byte(localFixtureGit(t, directory, args...) + "\n"), nil
			}
			// Preserve NUL-delimited tree records and the exact descriptor bytes.
			exactQuery := func(limit int, args ...string) ([]byte, error) {
				if args[0] == "ls-tree" || args[0] == "cat-file" {
					command := exec.CommandContext(t.Context(), "git", append([]string{"-C", directory}, args...)...)
					return command.Output()
				}
				return query(limit, args...)
			}
			err := inspectSubmoduleParent(directory, commit, tree, pins, exactQuery)
			if !called || errorCode(err) != row.want {
				t.Fatalf("diff called=%v error=%v, want %s", called, err, row.want)
			}
		})
	}
}
