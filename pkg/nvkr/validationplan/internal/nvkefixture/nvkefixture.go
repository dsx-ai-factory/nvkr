// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package nvkefixture builds the part of an NVKE source repository that the
// planner's strategies read, as a real Git repository with one commit. Tests
// use it so a plan resolves against a commit that exists.
package nvkefixture

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// Repository is a one-commit repository and the identity of that commit.
type Repository struct {
	Dir    string
	Commit string
	Tree   string
}

// ToolVersions is what make/tool-versions.mk pins.
const ToolVersions = "KIND_VERSION ?= v0.31.0\nCAPI_VERSION ?= v1.11.0\nNERDCTL_VERSION ?= 2.2.0\n"

// Locks lists the versions locked for both architectures, by lock directory.
var Locks = map[string][]string{
	"os-image/packages/kubeadm-distro/lock": {"v1.35.3", "v1.36.3"},
	"os-image/packages/cni-ovn/lock":        {"2.4.2"},
}

var shared struct {
	sync.Mutex
	on   bool
	dir  string
	repo Repository
	made bool
}

// Share makes Repo build the default repository once for the whole test binary
// and hand every test the same one, and returns the function that removes it. A
// test binary that calls it from TestMain pays for the repository's Git commands
// once and not in each test. A test must not change a repository it is handed.
func Share() (cleanup func()) {
	shared.Lock()
	defer shared.Unlock()
	shared.on = true
	// The directory is chosen now, before a test can point TMPDIR elsewhere, so
	// the repository is never made inside a directory a test inspects.
	if dir, err := os.MkdirTemp("", "nvke-fixture-"); err == nil {
		shared.dir = dir
	}
	return func() {
		shared.Lock()
		defer shared.Unlock()
		shared.on = false
		if shared.dir != "" {
			_ = os.RemoveAll(shared.dir)
		}
	}
}

// Repo returns the default repository. With Share in effect it is built once,
// outside any test's temporary directory. Otherwise it is written under t's.
func Repo(t testing.TB) Repository {
	t.Helper()
	shared.Lock()
	defer shared.Unlock()
	if !shared.on {
		return RepoWith(t, ToolVersions)
	}
	if !shared.made {
		if shared.dir == "" {
			t.Fatal("the shared fixture directory could not be created")
		}
		shared.repo = writeRepo(t, shared.dir, ToolVersions)
		shared.made = true
	}
	return shared.repo
}

// RepoWith writes the repository with the given make/tool-versions.mk.
func RepoWith(t testing.TB, toolVersions string) Repository {
	t.Helper()
	return writeRepo(t, t.TempDir(), toolVersions)
}

func writeRepo(t testing.TB, dir, toolVersions string) Repository {
	t.Helper()
	write := func(path, content string) {
		full := filepath.Join(dir, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("make/tool-versions.mk", toolVersions)
	for lockDir, versions := range Locks {
		for _, arch := range []string{"amd64", "arm64"} {
			for _, v := range versions {
				write(lockDir+"/"+arch+"/"+v+".lock", "locked\n")
			}
		}
	}
	git := func(args ...string) string {
		cmd := exec.Command("git", append([]string{
			"-c", "user.name=fixture", "-c", "user.email=fixture@example.test",
			"-c", "commit.gpgsign=false", "-c", "core.hooksPath=" + os.DevNull,
		}, args...)...)
		cmd.Dir = dir
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull,
			"GIT_AUTHOR_DATE=2026-01-01T00:00:00Z", "GIT_COMMITTER_DATE=2026-01-01T00:00:00Z"}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q", "-b", "main")
	git("add", "-A")
	git("commit", "-q", "-m", "fixture")
	return Repository{Dir: dir, Commit: git("rev-parse", "HEAD"), Tree: git("rev-parse", "HEAD^{tree}")}
}

// ClearGitConfigEnv removes the GIT_CONFIG_COUNT, GIT_CONFIG_KEY_n and
// GIT_CONFIG_VALUE_n variables from the process, so a test does not depend on
// the caller's Git configuration. Source import refuses any such entry that is
// not an insteadOf redirect.
func ClearGitConfigEnv() {
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if name == "GIT_CONFIG_COUNT" || strings.HasPrefix(name, "GIT_CONFIG_KEY_") || strings.HasPrefix(name, "GIT_CONFIG_VALUE_") {
			_ = os.Unsetenv(name)
		}
	}
}
