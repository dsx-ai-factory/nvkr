// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package client_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestIndependentModuleAdmission runs a separate consumer using the root's
// dependency graph, so dependency updates have only one manifest to maintain.
func TestIndependentModuleAdmission(t *testing.T) {
	repo, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	fixture := filepath.Join(repo, "client", "v1", "testdata", "independent")
	for _, name := range []string{"go.mod", "admission_test.go"} {
		data, err := os.ReadFile(filepath.Join(fixture, name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	rootMod, err := os.ReadFile(filepath.Join(repo, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	// Retain the consumer's module identity while reusing the exact root graph.
	parts := strings.SplitN(string(rootMod), "\n", 2)
	if len(parts) != 2 || parts[0] != "module github.com/dsx-ai-factory/nvkr" {
		t.Fatal("unexpected root module declaration")
	}
	fixtureMod, err := os.ReadFile(filepath.Join(dir, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	manifest := string(fixtureMod) + "\n" + parts[1]
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	sums, err := os.ReadFile(filepath.Join(repo, "go.sum"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "go.sum"), sums, 0o600); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "go", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GOWORK=off", "GOPROXY=off", "GOSUMDB=off", "GOTOOLCHAIN=local", "GOFLAGS=")
		output, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("independent consumer go %v: %v\n%s", args, err, output)
		}
	}
	run("mod", "edit", "-require=github.com/dsx-ai-factory/nvkr@v0.0.0", "-replace=github.com/dsx-ai-factory/nvkr="+repo)
	run("test", "-mod=mod", "-count=1", ".")
}
