// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package transportarchive

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/internal/securepath"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestTransportSubmodulesStayBoundToHeldCheckout(t *testing.T) {
	for _, descriptor := range []bool{false, true} {
		name := "without descriptor"
		if descriptor {
			name = "with descriptor"
		}
		t.Run(name, func(t *testing.T) {
			parent := t.TempDir()
			rootPath := filepath.Join(parent, "workspace")
			replacement := filepath.Join(parent, "replacement")

			for _, root := range []string{rootPath, replacement} {
				dir := filepath.Join(root, "source")
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatal(err)
				}
				transportFixtureGit(t, dir, "init", "-q")
				if root == rootPath {
					if err := os.WriteFile(filepath.Join(dir, "payload"), []byte("held checkout"), 0o644); err != nil {
						t.Fatal(err)
					}
					if descriptor {
						if err := os.WriteFile(filepath.Join(dir, ".gitmodules"), nil, 0o644); err != nil {
							t.Fatal(err)
						}
					}
				} else {
					if err := os.WriteFile(filepath.Join(dir, ".gitmodules"), []byte("[submodule \"payload\"]\n path = payload\n"), 0o644); err != nil {
						t.Fatal(err)
					}
				}
				transportFixtureGit(t, dir, "add", ".")
				if root == replacement {
					transportFixtureGit(t, dir, "update-index", "--add", "--cacheinfo", "160000,1111111111111111111111111111111111111111,payload")
				}
				transportFixtureGit(t, dir, "-c", "user.name=Test", "-c", "user.email=test@example.test", "-c", "commit.gpgsign=false", "commit", "-qm", "fixture")
			}
			root, _, err := securepath.OpenDirectory(rootPath)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			if err := os.Rename(rootPath, filepath.Join(parent, "held")); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(replacement, rootPath); err != nil {
				t.Fatal(err)
			}
			entries, err := enumerateTransportEntriesWithSeed(t.Context(), root, []string{"source"}, maxTransportEntries, false, true)
			if err != nil {
				if transportCode(err) != e.CodeEngineCapability {
					t.Fatalf("uncoded checkout replacement failure: %v", err)
				}
				return
			}
			for _, entry := range entries {
				if entry.relative == "source/payload" && entry.kind == "file" {
					return
				}
			}
			t.Fatal("replacement checkout omitted the held checkout's payload")
		})
	}
}

func TestGenericPackPreservesCheckoutContent(t *testing.T) {
	root := t.TempDir()
	for _, dir := range []string{"source/.git/modules/old", "source/deps/sub"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for name, body := range map[string]string{
		".gitmodules":      "[submodule \"old\"]\npath = deps/sub\n",
		".git/config":      "[submodule \"old\"]\nurl = https://example.test/old\n",
		"deps/sub/payload": "ordinary content",
	} {
		if err := os.WriteFile(filepath.Join(root, "source", name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	archive := filepath.Join(root, "with-git.tar")
	if err := Pack(t.Context(), archive, root, []string{"source"}); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(root, "source/.git"), filepath.Join(root, "metadata")); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(root, "without-git.tar")
	if err := Pack(t.Context(), other, root, []string{"source"}); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(archive)
	if err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(other)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("Git metadata changed generic carrier bytes: %v", err)
	}
	restored := t.TempDir()
	if err := Unpack(t.Context(), archive, restored, []string{"source"}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{".gitmodules", "deps/sub/payload"} {
		want, err := os.ReadFile(filepath.Join(root, "source", name))
		if err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(filepath.Join(restored, "source", name))
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("generic member %s changed: %q / %v", name, got, err)
		}
	}
	if _, err := os.Lstat(filepath.Join(restored, "source/.git")); !os.IsNotExist(err) {
		t.Fatalf("generic carrier retained immediate Git metadata: %v", err)
	}
}

func transportFixtureGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	command := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir, "-c", "user.name=Test", "-c", "user.email=test@example.test", "-c", "commit.gpgsign=false"}, args...)...)
	command.Env = []string{"PATH=" + os.Getenv("PATH"), "LC_ALL=C", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_TERMINAL_PROMPT=0"}
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("fixture Git: %v\n%s", err, output)
	}
	return strings.TrimSpace(string(output))
}

func TestTransportFixtureIgnoresAmbientIndex(t *testing.T) {
	foreign := filepath.Join(t.TempDir(), "foreign.index")
	t.Setenv("GIT_INDEX_FILE", foreign)
	TestTransportSubmodulesStayBoundToHeldCheckout(t)
	if _, err := os.Lstat(foreign); !os.IsNotExist(err) {
		t.Fatalf("fixture wrote ambient index: %v", err)
	}
}

func TestSourceCarrierOmissionsRespectEntryLimit(t *testing.T) {
	var previous []string
	for _, empty := range []bool{false, true} {
		t.Run(fmt.Sprintf("empty=%t", empty), func(t *testing.T) {
			root := t.TempDir()
			source := filepath.Join(root, "source")
			if err := os.MkdirAll(filepath.Join(source, "deps"), 0o755); err != nil {
				t.Fatal(err)
			}
			transportFixtureGit(t, source, "init", "-q")
			if err := os.WriteFile(filepath.Join(source, ".gitmodules"), []byte("[submodule \"sub\"]\npath = deps/sub\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			transportFixtureGit(t, source, "add", ".gitmodules")
			transportFixtureGit(t, source, "update-index", "--add", "--cacheinfo", "160000,1111111111111111111111111111111111111111,deps/sub")
			transportFixtureGit(t, source, "commit", "-qm", "fixture")
			if empty {
				if err := os.Mkdir(filepath.Join(source, "deps/sub"), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			held, _, err := securepath.OpenDirectory(root)
			if err != nil {
				t.Fatal(err)
			}
			defer held.Close()
			entries, err := enumerateTransportEntriesWithSeed(t.Context(), held, []string{"source"}, 3, false, true)
			if err != nil {
				t.Fatal(err)
			}
			var names []string
			for _, entry := range entries {
				names = append(names, entry.relative)
			}
			slices.Sort(names)
			if !slices.Equal(names, []string{"source", "source/.gitmodules", "source/deps"}) || previous != nil && !slices.Equal(names, previous) {
				t.Fatalf("retained entries: %v", names)
			}
			previous = names
			archive := filepath.Join(root, "source.tar")
			if err := PackSource(t.Context(), archive, root, []string{"source"}); err != nil {
				t.Fatal(err)
			}
			restored := t.TempDir()
			if err := Unpack(t.Context(), archive, restored, []string{"source"}); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Lstat(filepath.Join(restored, "source/deps/sub")); !os.IsNotExist(err) {
				t.Fatalf("source carrier retained gitlink: %v", err)
			}
			if _, err := os.Stat(filepath.Join(restored, "source/.gitmodules")); err != nil {
				t.Fatal(err)
			}
		})
	}
}
