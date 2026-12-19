// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package packer_test

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/dsx-ai-factory/nvkr/internal/ownedcmd"
	"github.com/dsx-ai-factory/nvkr/internal/sourcegit"
	"github.com/dsx-ai-factory/nvkr/internal/testutil"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
)

// The argument check alone can pass while CI still builds older source bytes.
// Compare the actual source selection, without requiring a full-history checkout.
func TestRuntimeSourcePinMatchesCheckout(t *testing.T) {
	resolved, err := catalog.LoadContext(t.Context(), catalog.Dir("../../inputs/catalogs/tools/packer-runtime"))
	if err != nil {
		t.Fatal(err)
	}
	component := resolved.Components["nvkr-packer-runtime"]
	nightly := resolved.Components["nvkr-packer-runtime-nightly"]
	if component.Commit != nightly.Commit || component.Repo != nightly.Repo {
		t.Fatal("normal and nightly runtimes must select the same source pin")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	repo := root
	if _, err := runtimeSourceGit(ctx, repo, "cat-file", "-e", component.Commit+"^{commit}"); err != nil {
		// A reviewed pin can be outside the checkout's ancestry, even with
		// full history. Only the extended test may acquire missing objects.
		if !testutil.Extended() {
			shallow, checkErr := runtimeSourceGit(ctx, repo, "rev-parse", "--is-shallow-repository")
			if checkErr == nil && string(shallow) == "true\n" {
				testutil.RequireExtended(t)
			}
			t.Fatalf("missing runtime source %s in local history; fetch the %s history or run with NVKR_TEST_EXTENDED=1: %v", component.Commit, component.Repo, err)
		}
		if os.Getenv("GIT_ALLOW_PROTOCOL") == "file" {
			t.Fatalf("prefetch did not supply runtime source %s: %v", component.Commit, err)
		}
		repo = fetchRuntimeSource(t, ctx, component.Repo, component.Commit)
	}
	for _, file := range []string{"Dockerfile", "ubuntu-sources.sh", "toolchain.lock.json", "nightly-packer.lock.json"} {
		t.Run(file, func(t *testing.T) {
			pinned, err := runtimeSourceGit(ctx, repo, "cat-file", "blob", component.Commit+":toolchains/nvkr-packer/"+file)
			if err != nil {
				t.Fatalf("read %s at runtime source %s: %v: %s", file, component.Commit, err, pinned)
			}
			current, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(pinned, current) {
				t.Fatalf("%s differs from nvkr-runtime source %s; advance the source pin and regenerate dependent Plans", file, component.Commit)
			}
		})
	}
}

func runtimeSourceGit(ctx context.Context, repo string, args ...string) ([]byte, error) {
	env, err := sourcegit.Baseline(os.Getenv("PATH"))
	if err != nil {
		return nil, err
	}
	command := exec.CommandContext(ctx, "git", append([]string{"--no-replace-objects", "-c", "core.hooksPath=/dev/null", "-C", repo}, args...)...)
	command.Env = append(env, "GIT_NO_LAZY_FETCH=1")
	// Baseline clears the parent environment, including the shard's Git policy.
	if !testutil.Extended() {
		command.Env = append(command.Env, "GIT_ALLOW_PROTOCOL=file")
	}
	var output, diagnostic bytes.Buffer
	command.Stdout, command.Stderr = &output, &diagnostic
	if err := ownedcmd.Run(ctx, command); err != nil {
		return diagnostic.Bytes(), err
	}
	return output.Bytes(), nil
}

func fetchRuntimeSource(t *testing.T, ctx context.Context, remote, commit string) string {
	t.Helper()
	repo := t.TempDir()
	for _, args := range [][]string{
		{"init", "--bare", "--quiet"},
		{"remote", "add", "origin", remote},
		{"fetch", "--quiet", "--no-tags", "--depth=1", "--no-recurse-submodules", "origin", commit},
	} {
		if output, err := runtimeSourceGit(ctx, repo, args...); err != nil {
			t.Fatalf("fetch pinned runtime source %s: %v: %s", commit, err, output)
		}
	}
	return repo
}
