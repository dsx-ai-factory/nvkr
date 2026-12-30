// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Execute the real workflow transfer against a shallow Git checkout. The
// canonical repository override serves the one exact pinned source commit.
func TestOSWorkflowTransfersExactSourceCommit(t *testing.T) {
	workflow := osValidationWorkflow(t)
	workspace := filepath.Dir(filepath.Dir(demoScript(t, "nvke-os-local.sh")))
	var fetchStep, packageStep, unpackStep osWorkflowStep
	for _, step := range workflow["fetch-nvke-source"].Steps {
		if step.Name == "Check out exact pinned NVKE source" {
			fetchStep = step
		}
		if step.Name == "Authenticate and package credential-free source" {
			packageStep = step
		}
	}
	for _, step := range workflow["validate-full"].Steps {
		if step.Name == "Authenticate and unpack pinned NVKE source" {
			unpackStep = step
		}
	}
	if fetchStep.Run == "" || packageStep.Run == "" || unpackStep.Run == "" {
		t.Fatal("source package or unpack step is missing")
	}
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	git := func(directory string, args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir, cmd.WaitDelay = directory, 5*time.Second
		output, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git fixture operation: %v: %s", err, output)
		}
		return strings.TrimSpace(string(output))
	}
	origin := t.TempDir()
	git(origin, "init", "-q")
	git(origin, "config", "user.name", "Workflow Fixture")
	git(origin, "config", "user.email", "workflow@example.invalid")
	if err := os.WriteFile(filepath.Join(origin, "version"), []byte("old\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git(origin, "add", "version")
	git(origin, "-c", "commit.gpgsign=false", "commit", "-qm", "old fixture")
	if err := os.WriteFile(filepath.Join(origin, "version"), []byte("release\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git(origin, "add", "version")
	git(origin, "-c", "commit.gpgsign=false", "commit", "-qm", "release fixture")
	primary, primaryTree := git(origin, "rev-parse", "HEAD"), git(origin, "rev-parse", "HEAD^{tree}")
	sources, err := json.Marshal([]map[string]string{{"commit": primary, "treeHash": primaryTree}})
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("NVKE_SOURCES", string(sources))
	git(origin, "branch", "primary")
	t.Run("fetch rejects wrong tree", func(t *testing.T) {
		root := t.TempDir()
		wrongTree := strings.Repeat("f", 40)
		wrongSources, err := json.Marshal([]map[string]string{{"commit": primary, "treeHash": wrongTree}})
		if err != nil {
			t.Fatal(err)
		}
		fetch := strings.ReplaceAll(fetchStep.Run, "https://github.com/dsx-ai-factory/nvke", `"$TEST_NVKE_REPOSITORY"`)
		cmd := exec.CommandContext(t.Context(), "bash", "-euc", fetch)
		cmd.Dir, cmd.WaitDelay = root, 5*time.Second
		cmd.Env = append(os.Environ(), "GITHUB_WORKSPACE="+workspace, "TEST_NVKE_REPOSITORY=file://"+origin,
			"NVKE_REF="+primary, "NVKE_TREE="+wrongTree, "NVKE_SOURCES="+string(wrongSources))
		if output, err := cmd.CombinedOutput(); err == nil {
			t.Fatalf("fetch accepted a wrong Git tree: %s", output)
		}
		if git(root, "-C", ".trusted/nvke", "rev-parse", "HEAD^{tree}") != primaryTree {
			t.Fatal("wrong-tree fixture did not reach the fetched Git tree")
		}
	})
	for _, scenario := range []string{"exact source", "wrong tree"} {
		t.Run(scenario, func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(root, ".trusted", "nvke")
			fetch := strings.ReplaceAll(fetchStep.Run, "https://github.com/dsx-ai-factory/nvke", `"$TEST_NVKE_REPOSITORY"`)
			fetchCmd := exec.CommandContext(t.Context(), "bash", "-euc", fetch)
			fetchCmd.Dir, fetchCmd.WaitDelay = root, 5*time.Second
			fetchCmd.Env = append(os.Environ(), "GITHUB_WORKSPACE="+workspace, "TEST_NVKE_REPOSITORY=file://"+origin,
				"NVKE_REF="+primary, "NVKE_TREE="+primaryTree)
			if output, err := fetchCmd.CombinedOutput(); err != nil {
				t.Fatalf("exact source fetch: %v: %s", err, output)
			}
			if git(path, "rev-list", "--count", "HEAD") != "1" {
				t.Fatal("source fixture must be shallow")
			}
			wantTree := primaryTree
			if scenario == "wrong tree" {
				wantTree = strings.Repeat("f", 40)
			}
			packageSources, err := json.Marshal([]map[string]string{{"commit": primary, "treeHash": wantTree}})
			if err != nil {
				t.Fatal(err)
			}
			cmd := exec.CommandContext(t.Context(), "bash", "-euc", packageStep.Run)
			cmd.Dir, cmd.WaitDelay = root, 5*time.Second
			cmd.Env = append(os.Environ(), "GITHUB_WORKSPACE="+workspace, "NVKE_COMMIT="+primary, "NVKE_TREE="+wantTree,
				"NVKE_SOURCES="+string(packageSources), "GITHUB_OUTPUT="+filepath.Join(root, "outputs"))
			output, err := cmd.CombinedOutput()
			if scenario != "exact source" {
				if err == nil {
					t.Fatal("substituted source tree was transferred")
				}
				if _, err := os.Stat(filepath.Join(root, ".handoff")); !os.IsNotExist(err) {
					t.Fatal("substituted source performed transfer work")
				}
				return
			}
			if err != nil {
				t.Fatalf("exact source transfer: %v: %s", err, output)
			}
			handoff := filepath.Join(root, ".handoff", "nvke")
			if git(handoff, "rev-parse", "HEAD") != primary {
				t.Fatal("source handoff lost the exact pin")
			}
			outputs, err := os.ReadFile(filepath.Join(root, "outputs"))
			if err != nil {
				t.Fatal(err)
			}
			digest, ok := strings.CutPrefix(strings.TrimSpace(string(outputs)), "archive_digest=")
			if !ok || len(digest) != 64 {
				t.Fatal("source package did not report its archive digest")
			}
			archive, err := os.ReadFile(filepath.Join(root, ".handoff", "nvke-source.tar"))
			if err != nil {
				t.Fatal(err)
			}
			consumer := t.TempDir()
			if err := os.Mkdir(filepath.Join(consumer, ".trusted-transfer"), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(consumer, ".trusted-transfer", "nvke-source.tar"), archive, 0o600); err != nil {
				t.Fatal(err)
			}
			// A wrong digest must fail before creating the extraction directory.
			wrongDigest := strings.Repeat("0", 64)
			if wrongDigest == digest {
				wrongDigest = strings.Repeat("1", 64)
			}
			cmd = exec.CommandContext(t.Context(), "bash", "-euc", unpackStep.Run)
			cmd.Dir, cmd.WaitDelay = consumer, 5*time.Second
			cmd.Env = append(os.Environ(), "GITHUB_WORKSPACE="+workspace, "NVKE_COMMIT="+primary, "NVKE_TREE="+primaryTree,
				"SOURCE_ARCHIVE_DIGEST="+wrongDigest)
			if output, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(output), "FAILED") {
				t.Fatalf("receiver did not reject the archive digest: %v: %s", err, output)
			}
			if _, err := os.Stat(filepath.Join(consumer, ".trusted")); !os.IsNotExist(err) {
				t.Fatal("receiver extracted an archive with the wrong digest")
			}
			cmd = exec.CommandContext(t.Context(), "bash", "-euc", unpackStep.Run)
			cmd.Dir, cmd.WaitDelay = consumer, 5*time.Second
			cmd.Env = append(os.Environ(), "GITHUB_WORKSPACE="+workspace, "NVKE_COMMIT="+primary, "NVKE_TREE="+primaryTree,
				"SOURCE_ARCHIVE_DIGEST="+digest)
			if output, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("exact source unpack: %v: %s", err, output)
			}
			receiver := t.TempDir()
			git(receiver, "init", "-q")
			git(receiver, "fetch", "--quiet", "--depth=1", "file://"+filepath.Join(consumer, ".trusted", "nvke"), primary)
			if git(receiver, "rev-parse", "FETCH_HEAD") != primary {
				t.Fatal("canonical transport cannot fetch the exact selected commit")
			}
		})
	}
}
