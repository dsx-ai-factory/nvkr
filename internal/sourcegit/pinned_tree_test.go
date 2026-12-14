// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sourcegit

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/internal/securepath"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestExportPinnedTree(t *testing.T) {
	dir, commit, tree, pins := submoduleFixture(t, "")
	root, _, err := securepath.OpenDirectory(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	index, _, err := securepath.OpenDirectory(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer index.Close()
	destinationPath := t.TempDir()
	destination, _, err := securepath.OpenDirectory(destinationPath)
	if err != nil {
		t.Fatal(err)
	}
	defer destination.Close()
	baseline, err := Baseline(os.Getenv("PATH"))
	if err != nil {
		t.Fatal(err)
	}
	if err := ExportPinnedTree(t.Context(), baseline, root, index, destination, commit, tree, pins); err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile(filepath.Join(dir, ".gitmodules"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(destinationPath, ".gitmodules"))
	if err != nil || string(got) != string(want) {
		t.Fatalf("export descriptor: %q, %v", got, err)
	}
}

func TestExportPinnedTreeIgnoresLiveAttributes(t *testing.T) {
	for _, scenario := range []string{"changed attributes", "tab filename", "system attributes disabled"} {
		t.Run(scenario, func(t *testing.T) {
			dir, commit := localFixtureRepository(t)
			switch scenario {
			case "tab filename":
				if err := os.WriteFile(filepath.Join(dir, "notes\t.gitmodules"), []byte("ordinary file\n"), 0o644); err != nil {
					t.Fatal(err)
				}
				localFixtureGit(t, dir, "add", ".")
				localFixtureGit(t, dir, "-c", "commit.gpgsign=false", "commit", "-qm", "tab filename")
				commit = localFixtureGit(t, dir, "rev-parse", "HEAD")
			case "changed attributes":
				if err := os.WriteFile(filepath.Join(dir, ".gitattributes"), []byte("input.txt text eol=crlf\n"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			tree := localFixtureGit(t, dir, "rev-parse", "HEAD^{tree}")
			root, _, err := securepath.OpenDirectory(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			scratch, _, err := securepath.OpenDirectory(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer scratch.Close()
			destinationPath := t.TempDir()
			destination, _, err := securepath.OpenDirectory(destinationPath)
			if err != nil {
				t.Fatal(err)
			}
			defer destination.Close()
			searchPath := os.Getenv("PATH")
			if scenario == "system attributes disabled" {
				git, err := exec.LookPath("git")
				if err != nil {
					t.Fatal(err)
				}
				wrapper := t.TempDir()
				script := "#!/bin/sh\n[ \"$GIT_ATTR_NOSYSTEM\" = 1 ] || exit 97\nexec '" + strings.ReplaceAll(git, "'", "'\"'\"'") + "' \"$@\"\n"
				if err := os.WriteFile(filepath.Join(wrapper, "git"), []byte(script), 0o755); err != nil {
					t.Fatal(err)
				}
				searchPath = wrapper + string(os.PathListSeparator) + searchPath
			}
			baseline, err := Baseline(searchPath)
			if err != nil {
				t.Fatal(err)
			}
			if err := ExportPinnedTree(t.Context(), baseline, root, scratch, destination, commit, tree, nil); err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(filepath.Join(destinationPath, "input.txt"))
			if err != nil || string(got) != "pinned source\n" {
				t.Fatalf("export bytes=%q: %v", got, err)
			}
		})
	}
}

func TestExportPinnedTreeAcceptsFsckWarnings(t *testing.T) {
	dir, _ := localFixtureRepository(t)
	blob, err := hex.DecodeString(localFixtureGit(t, dir, "rev-parse", "HEAD:input.txt"))
	if err != nil {
		t.Fatal(err)
	}
	// A zero-padded file mode produces a warning while retaining valid object
	// hashes. Build the exact tree bytes because mktree normalizes the mode.
	data := append([]byte("0100644 input.txt\x00"), blob...)
	command := exec.CommandContext(t.Context(), "git", "-C", dir, "hash-object", "-t", "tree", "--literally", "-w", "--stdin")
	command.Stdin = bytes.NewReader(data)
	out, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("warning tree fixture: %v %s", err, out)
	}
	tree := strings.TrimSpace(string(out))
	commit := localFixtureGit(t, dir, "-c", "commit.gpgsign=false", "commit-tree", tree, "-m", "warning tree")
	localFixtureGit(t, dir, "update-ref", "HEAD", commit)
	command = exec.CommandContext(t.Context(), "git", "-C", dir, "fsck", "--full", "--no-reflogs", "--no-dangling", commit)
	out, err = command.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "zeroPaddedFilemode") {
		t.Fatalf("fixture must produce only fsck warnings: %v %s", err, out)
	}
	root, _, err := securepath.OpenDirectory(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	index, _, err := securepath.OpenDirectory(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer index.Close()
	destinationPath := t.TempDir()
	destination, _, err := securepath.OpenDirectory(destinationPath)
	if err != nil {
		t.Fatal(err)
	}
	defer destination.Close()
	baseline, err := Baseline(os.Getenv("PATH"))
	if err != nil {
		t.Fatal(err)
	}
	if err := ExportPinnedTree(t.Context(), baseline, root, index, destination, commit, tree, nil); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(destinationPath, "input.txt")); err != nil || string(got) != "pinned source\n" {
		t.Fatalf("warning-only export bytes=%q: %v", got, err)
	}
}

func TestExportPinnedTreeDrainsFsckDiagnostics(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	for _, scenario := range []struct {
		name, operation string
		fail, wantError bool
		size            int
		wantBound       bool
	}{
		{"large warnings", "fsck", false, false, 256 << 10, false},
		{"large errors", "fsck", true, true, 256 << 10, false},
		{"metadata diagnostics at limit", "config", false, true, 64 << 10, false},
		{"metadata diagnostics exceed limit", "config", false, true, (64 << 10) + 1, true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			dir, commit := localFixtureRepository(t)
			tree := localFixtureGit(t, dir, "rev-parse", "HEAD^{tree}")
			wrapper := t.TempDir()
			script := "#!/bin/sh\nfor arg in \"$@\"; do\n  if [ \"$arg\" = " + scenario.operation + " ]; then\n" +
				fmt.Sprintf("    printf '%%%ds' '' >&2\n", scenario.size)
			if scenario.fail {
				script += "    exit 1\n"
			}
			if scenario.operation == "config" {
				// A successful child leaves the pipe-copy error observable; a
				// nonzero exit would mask it with the process failure instead.
				script += "    exit 0\n"
			}
			script += "  fi\ndone\nexec '" + strings.ReplaceAll(git, "'", "'\"'\"'") + "' \"$@\"\n"
			if err := os.WriteFile(filepath.Join(wrapper, "git"), []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			var directories []*os.File
			for _, path := range []string{dir, t.TempDir(), t.TempDir()} {
				directory, _, err := securepath.OpenDirectory(path)
				if err != nil {
					t.Fatal(err)
				}
				defer directory.Close()
				directories = append(directories, directory)
			}
			baseline, err := Baseline(wrapper + string(os.PathListSeparator) + os.Getenv("PATH"))
			if err != nil {
				t.Fatal(err)
			}
			err = ExportPinnedTree(t.Context(), baseline, directories[0], directories[1], directories[2], commit, tree, nil)
			if scenario.wantError {
				if errorCode(err) != e.CodeFetchFailed {
					t.Fatalf("Git failure or metadata overflow accepted: %v", err)
				}
				if got := strings.Contains(err.Error(), "query exceeds its bound"); got != scenario.wantBound {
					t.Fatalf("metadata byte-bound refusal=%t, want %t: %v", got, scenario.wantBound, err)
				}
			} else if err != nil {
				t.Fatalf("warning-only export rejected: %v", err)
			}
		})
	}
}

func TestExportPinnedTreePathListBoundNamesItsLimit(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	dir, commit := localFixtureRepository(t)
	tree := localFixtureGit(t, dir, "rev-parse", "HEAD^{tree}")
	wrapper := t.TempDir()
	script := "#!/bin/sh\nfor arg in \"$@\"; do\n  if [ \"$arg\" = ls-tree ]; then\n" +
		"    head -c " + strconv.Itoa(maxGitPathListBytes+1) + " /dev/zero\n    exit 0\n  fi\ndone\n" +
		"exec '" + strings.ReplaceAll(git, "'", "'\"'\"'") + "' \"$@\"\n"
	if err := os.WriteFile(filepath.Join(wrapper, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	var directories []*os.File
	for _, path := range []string{dir, t.TempDir(), t.TempDir()} {
		directory, _, err := securepath.OpenDirectory(path)
		if err != nil {
			t.Fatal(err)
		}
		defer directory.Close()
		directories = append(directories, directory)
	}
	baseline, err := Baseline(wrapper + string(os.PathListSeparator) + os.Getenv("PATH"))
	if err != nil {
		t.Fatal(err)
	}
	err = ExportPinnedTree(t.Context(), baseline, directories[0], directories[1], directories[2], commit, tree, nil)
	want := "pinned tree Git ls-tree output exceeds its 16 MiB limit; reduce the number or length of tracked paths in the source"
	if errorCode(err) != e.CodeFetchFailed || !strings.Contains(err.Error(), want) {
		t.Fatalf("oversized tree listing = %v, want %q", err, want)
	}
}

func TestExportPinnedTreeRejectsUndeclaredGitlink(t *testing.T) {
	dir, _, _, _ := submoduleFixture(t, "")
	// Omit the descriptor as well, so its separate refusal cannot hide a
	// missing gitlink guard. Git permits this incomplete source declaration.
	localFixtureGit(t, dir, "update-index", "--force-remove", ".gitmodules")
	if err := os.Rename(filepath.Join(dir, ".gitmodules"), filepath.Join(t.TempDir(), "descriptor")); err != nil {
		t.Fatal(err)
	}
	localFixtureGit(t, dir, "-c", "commit.gpgsign=false", "commit", "-qm", "undeclared gitlink")
	commit := localFixtureGit(t, dir, "rev-parse", "HEAD")
	tree := localFixtureGit(t, dir, "rev-parse", "HEAD^{tree}")
	root, _, err := securepath.OpenDirectory(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	index, _, err := securepath.OpenDirectory(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer index.Close()
	destination, _, err := securepath.OpenDirectory(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer destination.Close()
	baseline, err := Baseline(os.Getenv("PATH"))
	if err != nil {
		t.Fatal(err)
	}
	if err := ExportPinnedTree(t.Context(), baseline, root, index, destination, commit, tree, nil); errorCode(err) != e.CodeUnpinnedSource {
		t.Fatalf("undeclared gitlink export: %v", err)
	}
}

func TestExportPinnedTreePrivateUmask(t *testing.T) {
	if os.Getenv("NVKR_TEST_EXPORT_MASK") != "1" {
		binary, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.CommandContext(t.Context(), "/bin/sh", "-c", `umask 077; exec "$1" -test.run '^TestExportPinnedTreePrivateUmask$'`, "export-mask", binary)
		cmd.Env = append(os.Environ(), "NVKR_TEST_EXPORT_MASK=1")
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("private-mask export: %v\n%s", err, output)
		}
		return
	}
	dir, commit, tree, pins := submoduleFixture(t, "")
	root, _, err := securepath.OpenDirectory(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	index, _, err := securepath.OpenDirectory(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer index.Close()
	destinationPath := t.TempDir()
	destination, _, err := securepath.OpenDirectory(destinationPath)
	if err != nil {
		t.Fatal(err)
	}
	defer destination.Close()
	baseline, err := Baseline(os.Getenv("PATH"))
	if err != nil {
		t.Fatal(err)
	}
	if err := ExportPinnedTree(t.Context(), baseline, root, index, destination, commit, tree, pins); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(destinationPath, ".gitmodules"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o644 {
		t.Fatalf("reconstructed mode=%o, want 644", info.Mode().Perm())
	}
}

func TestExportPinnedTreeRejectsUnpinnedMetadata(t *testing.T) {
	for _, relative := range []string{"info/attributes", "info/grafts", "objects/info/alternates", "objects/info/http-alternates", "fsck configuration"} {
		t.Run(relative, func(t *testing.T) {
			dir, commit, tree, pins := submoduleFixture(t, "")
			if relative == "fsck configuration" {
				localFixtureGit(t, dir, "config", "fsck.missingEmail", "ignore")
			} else {
				path := filepath.Join(dir, ".git", relative)
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte("untracked configuration\n"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			root, _, err := securepath.OpenDirectory(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			index, _, err := securepath.OpenDirectory(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer index.Close()
			destination, _, err := securepath.OpenDirectory(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer destination.Close()
			baseline, err := Baseline(os.Getenv("PATH"))
			if err != nil {
				t.Fatal(err)
			}
			if err := ExportPinnedTree(t.Context(), baseline, root, index, destination, commit, tree, pins); errorCode(err) != e.CodeEngineCapability {
				t.Fatalf("export error=%v", err)
			}
		})
	}
}

func TestExportPinnedTreeRejectsCommonDirectoryAttributes(t *testing.T) {
	directory, commit := localFixtureRepository(t)
	tree := localFixtureGit(t, directory, "rev-parse", "HEAD^{tree}")
	common := filepath.Join(t.TempDir(), "common")
	if err := os.CopyFS(common, os.DirFS(filepath.Join(directory, ".git"))); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(common, "info", "attributes"), []byte("input.txt text eol=crlf\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, ".git", "commondir"), []byte(common+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// The redirect names a functioning object database, not malformed metadata
	// that would fail for an unrelated reason. Unconfined Git changes the bytes.
	unsafeDestination := t.TempDir()
	localFixtureGit(t, directory, "checkout-index", "--all", "--prefix="+unsafeDestination+string(os.PathSeparator))
	if got, err := os.ReadFile(filepath.Join(unsafeDestination, "input.txt")); err != nil || string(got) != "pinned source\r\n" {
		t.Fatalf("common attributes fixture did not transform bytes: %q, %v", got, err)
	}
	var directories []*os.File
	for _, path := range []string{directory, t.TempDir(), t.TempDir()} {
		file, _, err := securepath.OpenDirectory(path)
		if err != nil {
			t.Fatal(err)
		}
		defer file.Close()
		directories = append(directories, file)
	}
	baseline, err := Baseline(os.Getenv("PATH"))
	if err != nil {
		t.Fatal(err)
	}
	err = ExportPinnedTree(t.Context(), baseline, directories[0], directories[1], directories[2], commit, tree, nil)
	if errorCode(err) != e.CodeEngineCapability || !strings.Contains(err.Error(), "commondir") {
		t.Fatalf("common metadata redirect admitted: %v", err)
	}
}
