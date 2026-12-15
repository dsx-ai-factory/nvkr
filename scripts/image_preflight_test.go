// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package scripts_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestImageReferencePreflight(t *testing.T) {
	// A valid reference must reach runtime discovery, but neither script may
	// reach the host's tools or replace the helper's prior output.
	root := t.TempDir()
	const helper = "toolchains/nvkr-exec/build-nvkr-exec.sh"
	const demo = "scripts/demo-m1-local.sh"
	for _, name := range []string{helper, demo, "scripts/_demo-common.sh"} {
		raw, err := os.ReadFile(filepath.Join("..", name))
		if err != nil {
			t.Fatal(err)
		}
		dst := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dst, raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	dirname, err := exec.LookPath("dirname")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dirname, filepath.Join(root, "dirname")); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(root, filepath.Dir(helper), "out")
	if err := os.Mkdir(out, 0o700); err != nil {
		t.Fatal(err)
	}
	files := []string{filepath.Join(out, "keep"), filepath.Join(filepath.Dir(out), "helper-image.lock.json")}
	for _, path := range files {
		if err := os.WriteFile(path, []byte("previous"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	pin := "@sha256:" + strings.Repeat("a", 64)
	for _, tc := range []struct {
		ref   string
		valid bool
	}{
		{"localhost:5001/registry" + pin, true},
		{"[::1]:5001/registry" + pin, true},
		{"[2001:db8::1]/mirror/podman:stable" + pin, true},
		{"[::1]:5001/registry:3", false},
		{"[::1/registry" + pin, false},
		{"-registry" + pin, false},
		{"registry@sha256:abc", false},
	} {
		for _, script := range []struct {
			path, variable, missing string
			args                    []string
		}{
			{demo, "REGISTRY_IMAGE", "missing required command: docker", nil},
			{helper, "RUNTIME_BASE", "--image requires Podman or Docker", []string{"--image"}},
		} {
			t.Run(script.variable+"/"+tc.ref, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
				defer cancel()
				cmd := exec.CommandContext(ctx, "bash", append([]string{script.path}, script.args...)...)
				cmd.Dir = root
				cmd.Env = []string{"PATH=" + root, "ATTEMPT=test", script.variable + "=" + tc.ref}
				output, err := cmd.CombinedOutput()
				want := script.variable
				if tc.valid {
					want = script.missing
				}
				if err == nil || !strings.Contains(string(output), want) {
					t.Fatalf("expected failure containing %q, got %v: %s", want, err, output)
				}
				for _, path := range files {
					if body, err := os.ReadFile(path); err != nil || string(body) != "previous" {
						t.Fatalf("preflight changed %s: %q, %v", path, body, err)
					}
				}
			})
		}
	}
}
