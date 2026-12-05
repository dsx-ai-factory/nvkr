// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestPinExportFileArgvAdmission(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"name before flags", []string{"spec", "--catalog", "missing", "--source", "s", "--commit", strings.Repeat("a", 40), "--path", "spec.yaml"}},
		{"missing name", []string{"--catalog", "missing", "--source", "s", "--commit", strings.Repeat("a", 40), "--path", "spec.yaml"}},
		{"missing catalog", []string{"--source", "s", "--commit", strings.Repeat("a", 40), "--path", "spec.yaml", "spec"}},
		{"extra name", []string{"--catalog", "missing", "--source", "s", "--commit", strings.Repeat("a", 40), "--path", "spec.yaml", "spec", "extra"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := append([]string{"nvkr", "catalog", "pin-export-file"}, tc.args...)
			_, err := runCLIWithCapturedStdout(t, newApp(), args...)
			assertLifecycleCommandCode(t, err, e.CodeUsage)
		})
	}
	for _, leaf := range cmdCatalog().Subcommands {
		if leaf.Name == "pin-export-file" {
			if leaf.Category != "pin" {
				t.Fatalf("category=%s", leaf.Category)
			}
			return
		}
	}
	t.Fatal("missing pin-export-file leaf")
}

func TestPinExportFileWriterIntegration(t *testing.T) {
	repo, dir := t.TempDir(), t.TempDir()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "url."+repo+".insteadOf")
	t.Setenv("GIT_CONFIG_VALUE_0", "https://example.invalid/export-source")
	t.Setenv("GIT_AUTHOR_DATE", "1733939955 +0000")
	t.Setenv("GIT_COMMITTER_DATE", "1733939955 +0000")
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", repo}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("fixture: %s: %v", out, err)
		}
		return strings.TrimSpace(string(out))
	}
	run("init", "--template=", "-q")
	if err := os.WriteFile(filepath.Join(repo, "spec.yaml"), []byte("consumer-owned bytes"), 0600); err != nil {
		t.Fatal(err)
	}
	run("add", ".")
	run("-c", "user.name=Export Test", "-c", "user.email=export@example.invalid", "-c", "commit.gpgsign=false", "commit", "-qm", "fixture")
	commit := run("rev-parse", "HEAD")
	tree := run("rev-parse", "HEAD^{tree}")
	registry := "apiVersion: nvkr.dev/catalog/v3\nkind: SourceBuildRegistry\nsources:\n  consumer: {repo: https://example.invalid/export-source}\ncomponents:\n  excluded: {platforms: [linux/amd64], fromSource: false, exclusionReason: fixture}\n"
	if err := os.WriteFile(filepath.Join(dir, catalog.RegistryFile), []byte(registry), 0600); err != nil {
		t.Fatal(err)
	}
	lock := "apiVersion: nvkr.dev/lock/v1\nkind: PinLock\npins:\n  consumer: {tag: v1.0.0, commit: " + commit + ", treeHash: " + tree + ", sourceDateEpoch: 1733939955}\n"
	if err := os.WriteFile(filepath.Join(dir, catalog.LockFile), []byte(lock), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name     string
		check    bool
		conflict bool
	}{{"create", false, false}, {"check", true, false}, {"update", false, false}, {"conflict", false, true}} {
		t.Run(tc.name, func(t *testing.T) {
			before, err := os.ReadFile(filepath.Join(dir, catalog.LockFile))
			if err != nil {
				t.Fatal(err)
			}
			args := []string{"nvkr", "catalog", "pin-export-file", "--catalog", dir, "--source", "consumer", "--commit", commit, "--path", "spec.yaml"}
			if tc.check {
				args = append(args, "--check")
			}
			if tc.name != "create" {
				dialect := "https://example.invalid/schema"
				if tc.conflict {
					dialect += "/conflict"
				}
				args = append(args, "--dialect", dialect)
			}
			args = append(args, "install-spec")
			if tc.conflict {
				guard, err := os.OpenFile(filepath.Join(dir, "."+catalog.LockFile+".lock"), os.O_CREATE|os.O_RDWR, 0600)
				if err != nil {
					t.Fatal(err)
				}
				defer guard.Close()
				if err := syscall.Flock(int(guard.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
					t.Fatal(err)
				}
				defer syscall.Flock(int(guard.Fd()), syscall.LOCK_UN)
				_, err = runCLIWithCapturedStdout(t, newApp(), args...)
				assertLifecycleCommandCode(t, err, e.CodeWriteConflict)
				return
			}
			if _, err := runCLIWithCapturedStdout(t, newApp(), args...); err != nil {
				t.Fatal(err)
			}
			after, err := os.ReadFile(filepath.Join(dir, catalog.LockFile))
			if err != nil {
				t.Fatal(err)
			}
			if tc.check && !bytes.Equal(before, after) {
				t.Fatal("check wrote lock")
			}
			loaded, err := catalog.LoadLockContext(t.Context(), dir)
			if err != nil {
				t.Fatal(err)
			}
			if loaded.Pins["consumer"].Commit != commit {
				t.Fatal("unrelated source pin changed")
			}
			if loaded.ExportFiles["install-spec"].Commit != commit {
				t.Fatal("export pin missing")
			}
		})
	}
}
