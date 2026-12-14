// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sourcegit

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func inertSubmoduleFixture(t *testing.T) (string, string) {
	t.Helper()
	root, commit := localFixtureRepository(t)
	descriptor := "[submodule \"z\"]\n path = third-party/z\n url = https://example.test/z\n[submodule \"a\"]\n path = third-party/a\n url = https://example.test/a\n"
	if err := os.WriteFile(filepath.Join(root, ".gitmodules"), []byte(descriptor), 0644); err != nil {
		t.Fatal(err)
	}
	localFixtureGit(t, root, "add", ".gitmodules")
	for _, path := range []string{"third-party/z", "third-party/a"} {
		localFixtureGit(t, root, "update-index", "--add", "--cacheinfo", "160000,"+commit+","+path)
	}
	localFixtureGit(t, root, "-c", "commit.gpgsign=false", "commit", "-qm", "inert submodules")
	return root, localFixtureGit(t, root, "rev-parse", "HEAD")
}

func TestInertSubmoduleAdmission(t *testing.T) {
	for _, state := range []string{"absent", "empty", "populated", "git file", "git directory", "modules", "submodule config", "worktree edit", "staged edit", "untracked descriptor", "symlink descriptor", "missing descriptor", "no HEAD descriptor", "missing entry", "extra entry", "gitlink index edit", "gitlink symlink", "ancestor symlink", "selected gitlink", "selected child"} {
		t.Run(state, func(t *testing.T) {
			root, commit := inertSubmoduleFixture(t)
			module := filepath.Join(root, "third-party", "a")
			descriptor := filepath.Join(root, ".gitmodules")
			write := func(path, body string) {
				t.Helper()
				if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(body), 0644); err != nil {
					t.Fatal(err)
				}
			}
			paths := []string{"input.txt"}
			switch state {
			case "empty":
				if err := os.MkdirAll(module, 0755); err != nil {
					t.Fatal(err)
				}
			case "populated":
				write(filepath.Join(module, "payload"), "untrusted")
			case "git file":
				write(filepath.Join(module, ".git"), "gitdir: foreign")
			case "git directory":
				if err := os.MkdirAll(filepath.Join(module, ".git"), 0755); err != nil {
					t.Fatal(err)
				}
			case "modules":
				if err := os.Mkdir(filepath.Join(root, ".git", "modules"), 0755); err != nil {
					t.Fatal(err)
				}
			case "gitlink index edit":
				localFixtureGit(t, root, "update-index", "--cacheinfo", "160000,"+strings.Repeat("3", 40)+",third-party/a")
			case "submodule config":
				localFixtureGit(t, root, "config", "submodule.a.active", "true")
			case "worktree edit", "staged edit":
				write(descriptor, "# edited\n")
				if state == "staged edit" {
					localFixtureGit(t, root, "add", ".gitmodules")
				}
			case "untracked descriptor":
				localFixtureGit(t, root, "update-index", "--force-remove", ".gitmodules")
			case "symlink descriptor":
				if err := os.Remove(descriptor); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink("input.txt", descriptor); err != nil {
					t.Fatal(err)
				}
			case "missing descriptor":
				if err := os.Remove(descriptor); err != nil {
					t.Fatal(err)
				}
			case "no HEAD descriptor":
				localFixtureGit(t, root, "update-index", "--force-remove", ".gitmodules")
				localFixtureGit(t, root, "-c", "commit.gpgsign=false", "commit", "-qm", "remove descriptor")
				localFixtureGit(t, root, "add", ".gitmodules")
				commit = localFixtureGit(t, root, "rev-parse", "HEAD")
			case "missing entry", "extra entry":
				body := "[submodule \"a\"]\n path = third-party/a\n"
				if state == "extra entry" {
					body += "[submodule \"z\"]\n path = third-party/z\n[submodule \"extra\"]\n path = third-party/extra\n"
				}
				write(descriptor, body)
				localFixtureGit(t, root, "add", ".gitmodules")
				localFixtureGit(t, root, "-c", "commit.gpgsign=false", "commit", "-qm", "mismatched descriptor")
				commit = localFixtureGit(t, root, "rev-parse", "HEAD")
			case "gitlink symlink":
				if err := os.MkdirAll(filepath.Dir(module), 0755); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(t.TempDir(), module); err != nil {
					t.Fatal(err)
				}
			case "ancestor symlink":
				if err := os.Symlink(t.TempDir(), filepath.Dir(module)); err != nil {
					t.Fatal(err)
				}
			case "selected gitlink":
				paths = []string{"third-party/a"}
			case "selected child":
				paths = []string{"third-party/a/payload"}
			}
			for _, route := range []string{"local", "checkout"} {
				var err error
				if route == "local" {
					cmd, commandErr := LocalCommand(t.Context(), os.Environ(), root, "status", "--porcelain")
					err = commandErr
					if err == nil && (cmd == nil || !strings.Contains(strings.Join(cmd.Args, " "), "submodule.recurse=false")) {
						t.Fatal("submodule recursion override missing")
					}
				} else {
					err = VerifyCheckout(t.Context(), os.Environ(), root, commit, paths, 100)
				}
				admit := state == "absent" || state == "empty" || (route == "local" && strings.HasPrefix(state, "selected "))
				if admit {
					if err != nil {
						t.Fatalf("%s refused inert submodules: %v", route, err)
					}
				} else if errorCode(err) != e.CodeEngineCapability {
					t.Fatalf("%s: got %v, want capability refusal", route, err)
				}
			}
		})
	}
}

func TestSubmoduleHEADOnlyGitlink(t *testing.T) {
	for _, descriptor := range []bool{false, true} {
		t.Run(fmt.Sprintf("descriptor=%t", descriptor), func(t *testing.T) {
			root, commit := localFixtureRepository(t)
			localFixtureGit(t, root, "update-index", "--add", "--cacheinfo", "160000,"+commit+",hidden")
			if descriptor {
				if err := os.WriteFile(filepath.Join(root, ".gitmodules"), []byte("# no declared submodules\n"), 0644); err != nil {
					t.Fatal(err)
				}
				localFixtureGit(t, root, "add", ".gitmodules")
			}
			localFixtureGit(t, root, "-c", "commit.gpgsign=false", "commit", "-qm", "undeclared gitlink")
			commit = localFixtureGit(t, root, "rev-parse", "HEAD")
			localFixtureGit(t, root, "update-index", "--force-remove", "hidden")
			for _, route := range []string{"local", "checkout"} {
				var err error
				if route == "local" {
					_, err = LocalCommand(t.Context(), os.Environ(), root, "status", "--porcelain")
				} else {
					err = VerifyCheckout(t.Context(), os.Environ(), root, commit, []string{"input.txt"}, 100)
				}
				if errorCode(err) != e.CodeEngineCapability {
					t.Fatalf("%s admitted HEAD-only gitlink: %v", route, err)
				}
			}
		})
	}
}

func TestSubmoduleDescriptorParsesAuthenticatedBytes(t *testing.T) {
	for _, test := range []struct {
		name, replacement string
		invalidOriginal   bool
	}{
		{"replacement omits paths", "# replacement\n", false},
		{"replacement is invalid", "[invalid", false},
		{"replacement cannot bless original", "[submodule \"a\"]\n path = third-party/a\n[submodule \"z\"]\n path = third-party/z\n", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			root, _ := inertSubmoduleFixture(t)
			if test.invalidOriginal {
				if err := os.WriteFile(filepath.Join(root, ".gitmodules"), []byte("# no path declarations\n"), 0644); err != nil {
					t.Fatal(err)
				}
				localFixtureGit(t, root, "add", ".gitmodules")
				localFixtureGit(t, root, "-c", "commit.gpgsign=false", "commit", "-qm", "undeclared gitlinks")
			}
			realGit, err := exec.LookPath("git")
			if err != nil {
				t.Fatal(err)
			}
			wrapper := filepath.Join(t.TempDir(), "git-query")
			// Substitute only when the parser is about to run, after HEAD/index
			// byte correspondence. Git still owns the real config parsing.
			script := "#!/bin/sh\ncase \" $* \" in *' --get-regexp '*) printf '%s' \"$REPLACEMENT\" > \"$DESCRIPTOR\" ;; esac\nexec \"$REAL_GIT\" \"$@\"\n"
			if err := os.WriteFile(wrapper, []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			env, err := Baseline(os.Getenv("PATH"))
			if err != nil {
				t.Fatal(err)
			}
			env = append(env, "REAL_GIT="+realGit, "REPLACEMENT="+test.replacement, "DESCRIPTOR="+filepath.Join(root, ".gitmodules"))
			paths, err := CheckSubmodules(t.Context(), root, wrapper, env, []string{"-C", root})
			if test.invalidOriginal {
				if errorCode(err) != e.CodeEngineCapability {
					t.Fatalf("replacement blessed unauthenticated declarations: %v", err)
				}
			} else if err != nil || !slices.Equal(paths, []string{"third-party/a", "third-party/z"}) {
				t.Fatalf("parser did not consume authenticated bytes: %v / %v", paths, err)
			}
			if raw, err := os.ReadFile(filepath.Join(root, ".gitmodules")); err != nil || string(raw) != test.replacement {
				t.Fatalf("fixture did not replace descriptor at parser boundary: %q / %v", raw, err)
			}
		})
	}
}

func TestIndexGitlinkAncestorConflicts(t *testing.T) {
	for _, paths := range [][]string{{"a", "a/c"}, {"a", "a-b", "a/c"}, {"a-b", "a/c"}} {
		t.Run(strings.Join(paths, ","), func(t *testing.T) {
			raw := []byte("160000\t" + strings.Join(paths, "\x00160000\t") + "\x00")
			_, err := IndexGitlinks(raw)
			if paths[0] == "a" {
				if errorCode(err) != e.CodeEngineCapability {
					t.Fatalf("admitted ancestors: %v", err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestIndexGitlinkPathEncoding(t *testing.T) {
	for _, test := range []struct {
		name, path string
		invalid    bool
	}{
		{"ASCII", "third-party/a", false},
		{"Unicode", "third-party/日本語", false},
		{"replacement rune", "third-party/\ufffd", false},
		{"invalid byte", "third-party/\xff", true},
		{"continuation byte", "third-party/\x80", true},
		{"truncated sequence", "third-party/\xe2\x82", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			paths, err := IndexGitlinks([]byte("160000\t" + test.path + "\x00"))
			if test.invalid {
				if errorCode(err) != e.CodeEngineCapability || paths != nil {
					t.Fatalf("invalid UTF-8 path admitted: %q / %v", paths, err)
				}
			} else if err != nil || !slices.Equal(paths, []string{test.path}) {
				t.Fatalf("valid path changed or refused: %q / %v", paths, err)
			}
		})
	}
}

func TestSubmoduleDescriptorPaths(t *testing.T) {
	for _, test := range []struct {
		name, descriptor string
		paths            []string
		refuse           bool
	}{
		{name: "empty"},
		{name: "invalid Git escape", descriptor: "[submodule \"a\"]\npath = \"third-party/\\141\"\n", refuse: true},
		{name: "quoted value", descriptor: "[submodule \"z\"]\npath = third-party/z\n[submodule \"a\"]\npath = \"third-party/a\" # comment\n", paths: []string{"third-party/a", "third-party/z"}},
		{name: "includes disabled", descriptor: "[include]\npath = /absent-must-not-be-read\n[submodule \"a\"]\npath = third-party/a\n", paths: []string{"third-party/a"}},
		{name: "malformed", descriptor: "[invalid\n", refuse: true},
		{name: "duplicate", descriptor: "[submodule \"a\"]\npath = third-party/a\npath = third-party/a\n", refuse: true},
		{name: "ancestor", descriptor: "[submodule \"a\"]\npath = third-party/a\n[submodule \"b\"]\npath = third-party/a/b\n", refuse: true},
		{name: "escape", descriptor: "[submodule \"a\"]\npath = ../third-party/a\n", refuse: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			if test.name == "includes disabled" {
				included := filepath.Join(t.TempDir(), "included.config")
				if err := os.WriteFile(included, []byte("[invalid\n"), 0600); err != nil {
					t.Fatal(err)
				}
				test.descriptor = fmt.Sprintf("[include]\npath = %q\n[submodule \"a\"]\npath = third-party/a\n", included)
			}
			paths, err := SubmoduleDescriptorPaths(t.Context(), os.Environ(), []byte(test.descriptor))
			if test.refuse {
				if errorCode(err) != e.CodeEngineCapability || paths != nil || !strings.Contains(err.Error(), ".gitmodules") && !strings.Contains(err.Error(), "descriptor") {
					t.Fatalf("invalid descriptor admitted: %v / %v", paths, err)
				}
			} else if err != nil || !slices.Equal(paths, test.paths) {
				t.Fatalf("descriptor paths = %v / %v, want %v", paths, err, test.paths)
			}
		})
	}
}

func TestSubmoduleFreeLocalAdmission(t *testing.T) {
	for _, state := range []string{"worktree", "modules", "config"} {
		t.Run(state, func(t *testing.T) {
			root, _ := localFixtureRepository(t)
			if state == "worktree" {
				checkout := filepath.Join(t.TempDir(), "checkout")
				localFixtureGit(t, root, "worktree", "add", "--detach", checkout)
				root = checkout
			}
			descriptor := filepath.Join(root, ".gitmodules")
			if err := os.WriteFile(descriptor, []byte("# no submodules\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			localFixtureGit(t, root, "add", ".gitmodules")
			localFixtureGit(t, root, "commit", "-qm", "descriptor")
			if err := os.Rename(descriptor, descriptor+".saved"); err != nil {
				t.Fatal(err)
			}
			localFixtureGit(t, root, "add", "-u")
			localFixtureGit(t, root, "commit", "-qm", "remove descriptor")
			if state == "modules" {
				if err := os.MkdirAll(filepath.Join(root, ".git/modules/old"), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			if state == "config" {
				localFixtureGit(t, root, "config", "submodule.old.url", "https://example.test/old")
			}
			if _, err := LocalCommand(t.Context(), os.Environ(), root, "status", "--porcelain"); err != nil {
				t.Fatalf("submodule-free %s refused: %v", state, err)
			}
			if err := os.Rename(descriptor+".saved", descriptor); err != nil {
				t.Fatal(err)
			}
			localFixtureGit(t, root, "add", ".gitmodules")
			localFixtureGit(t, root, "commit", "-qm", "restore descriptor")
			if _, err := LocalCommand(t.Context(), os.Environ(), root, "status", "--porcelain"); errorCode(err) != e.CodeEngineCapability {
				t.Fatalf("descriptor with %s admitted: %v", state, err)
			}
		})
	}
}

func TestSubmoduleFreeLargeIndex(t *testing.T) {
	root, _ := localFixtureRepository(t)
	blob := localFixtureGit(t, root, "hash-object", "-w", "input.txt")
	var index strings.Builder
	for i := range 90000 {
		fmt.Fprintf(&index, "100644 %s\t%06d%s\n", blob, i, strings.Repeat("x", 184))
	}
	command := exec.CommandContext(t.Context(), "git", "-C", root, "update-index", "--index-info")
	command.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull}
	command.Stdin = strings.NewReader(index.String())
	if out, err := command.CombinedOutput(); err != nil {
		t.Fatalf("large index: %v / %s", err, out)
	}
	localFixtureGit(t, root, "commit", "-qm", "large tree")
	runLocalFixture(t, os.Environ(), root, "rev-parse", "HEAD")
}

func TestSubmoduleRawHEADPaths(t *testing.T) {
	root, commit := localFixtureRepository(t)
	for name, body := range map[string]string{
		".gitmodules":       "[submodule \"cafe\"]\npath = deps/café\n",
		"ordinary,filename": "ordinary file",
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	localFixtureGit(t, root, "add", ".")
	localFixtureGit(t, root, "update-index", "--add", "--cacheinfo", "160000,"+commit+",deps/café")
	localFixtureGit(t, root, "commit", "-qm", "unicode gitlink")
	paths, err := LocalSubmodules(t.Context(), os.Environ(), root)
	if err != nil || !slices.Equal(paths, []string{"deps/café"}) {
		t.Fatalf("raw HEAD paths: %v / %v", paths, err)
	}
}

func TestSubmoduleDescriptorIgnoresWorkingDirectory(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, ".git"), []byte("gitdir: /nonexistent\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)
	paths, err := SubmoduleDescriptorPaths(t.Context(), os.Environ(), []byte("[submodule \"a\"]\npath = deps/a\n"))
	if err != nil || !slices.Equal(paths, []string{"deps/a"}) {
		t.Fatalf("descriptor depended on working directory: %v / %v", paths, err)
	}
}

func TestSubmoduleDescriptorIgnoresWorkingDirectoryWithRelativeTemp(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, ".git"), []byte("gitdir: /nonexistent\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)
	t.Setenv("TMPDIR", ".")
	paths, err := SubmoduleDescriptorPaths(t.Context(), os.Environ(), []byte("[submodule \"a\"]\npath = deps/a\n"))
	if err != nil || !slices.Equal(paths, []string{"deps/a"}) {
		t.Fatalf("descriptor depended on working directory: %v / %v", paths, err)
	}
}

func TestTreeGitlinks(t *testing.T) {
	for _, test := range []struct {
		name, record string
		refuse       bool
	}{
		{"unicode", "160000 commit " + strings.Repeat("1", 40) + "\tdeps/café\x00", false},
		{"ordinary path", "100644 blob " + strings.Repeat("1", 40) + "\tordinary,\tfile\x00", false},
		{"missing terminator", "160000 commit hash\tdeps/a", true},
		{"missing tab", "160000 commit hash deps/a\x00", true},
		{"wrong type", "160000 blob hash\tdeps/a\x00", true},
		{"backslash", "160000 commit hash\tdeps/a\\b\x00", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			paths, err := treeGitlinks([]byte(test.record))
			if test.refuse {
				if errorCode(err) != e.CodeEngineCapability {
					t.Fatalf("invalid tree admitted: %v", err)
				}
			} else if err != nil || test.name == "unicode" && !slices.Equal(paths, []string{"deps/café"}) || test.name == "ordinary path" && len(paths) != 0 {
				t.Fatalf("tree paths: %v / %v", paths, err)
			}
		})
	}
}
