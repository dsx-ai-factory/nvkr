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
	// With only dirname on PATH, the diagnostic tells us whether reference
	// validation and runtime discovery happened before any build commands.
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
	placeholder := "[::1]:5001/registry@sha256:" + strings.Repeat("0", 64)
	for _, tc := range []struct {
		ref   string
		valid bool
	}{
		{"localhost:5001/registry" + pin, true},
		{"[::1]:5001/registry" + pin, true},
		{"[2001:db8::1]/mirror/podman:stable" + pin, true},
		{"Registry.example.com/team/runtime" + pin, true},
		{"registry.example.com/Team/runtime" + pin, false},
		{"[::1]:5001/mirror//podman" + pin, false},
		{"registry.example.com/podman/" + pin, false},
		{"registry.example.com/team/a__b" + pin, true},
		{"registry.example.com/team/a___b" + pin, false},
		{"registry-.example.com/team/runtime" + pin, false},
		{"registry.example.com/team/runtime:" + strings.Repeat("t", 128) + pin, true},
		{"registry.example.com/team/runtime:" + strings.Repeat("t", 129) + pin, false},
		{"registry.example.com/team/runtime:.t" + pin, false},
		{"registry.example.com/team/runtime@sha256:" + strings.Repeat("A", 64), false},
		{"[::1]:5001/registry:3", false},
		{"[::1/registry" + pin, false},
		{"[::ffff:127.0.0.1]:5001/registry" + pin, false},
		{placeholder, false},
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
				// The helper reserves the zero digest; the demo accepts it.
				if tc.valid || (tc.ref == placeholder && script.path == demo) {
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

// Split a tagged reference with a registry port into the helper's build arguments, and
// require its Dockerfile to join them back into the same FROM reference on both platforms.
func TestHelperImageBuildArguments(t *testing.T) {
	// The helper uses associative arrays; stock macOS bash 3.2 lacks them.
	if exec.CommandContext(t.Context(), "bash", "-c", "declare -A x").Run() != nil {
		t.Skip("the image helper needs bash 4 or later")
	}
	root := t.TempDir()
	const helper = "toolchains/nvkr-exec/build-nvkr-exec.sh"
	for _, name := range []string{helper, "toolchains/nvkr-exec/Dockerfile", ".go-version"} {
		raw, err := os.ReadFile(filepath.Join("..", name))
		if err != nil {
			t.Fatal(err)
		}
		dst := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dst, raw, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	bin := filepath.Join(root, "bin")
	if err := os.Mkdir(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	version, err := os.ReadFile(filepath.Join(root, ".go-version"))
	if err != nil {
		t.Fatal(err)
	}
	stubs := map[string]string{
		// The fake compiler writes the same bytes for every build, so the determinism gate passes.
		"go": "#!/bin/sh\n[ \"$1\" = version ] && { echo 'go version go" + strings.TrimSpace(string(version)) + " linux/amd64'; exit 0; }\n" +
			"while [ $# -gt 0 ]; do [ \"$1\" = -o ] && { printf x > \"$2\"; exit 0; }; shift; done\nexit 1\n",
		"podman": "#!/bin/sh\nprintf '%s\\0' \"$@\" >> \"$CAPTURE\"\nprintf '\\n' >> \"$CAPTURE\"\n",
	}
	for name, body := range stubs {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(body), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	capture := filepath.Join(root, "capture")
	ref := "registry.example.com:5000/team/podman:stable@sha256:" + strings.Repeat("a", 64)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "bash", filepath.Join(root, helper), "--image")
	cmd.Dir = root
	cmd.Env = []string{"PATH=" + bin + ":/usr/bin:/bin", "CAPTURE=" + capture,
		"RUNTIME_BASE=" + ref}
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("helper failed: %v: %s", err, output)
	}
	raw, err := os.ReadFile(capture)
	if err != nil {
		t.Fatal(err)
	}
	// Each stub call is NUL-terminated arguments followed by a newline; inspect calls are ignored.
	var platforms []string
	for _, call := range strings.Split(strings.TrimSuffix(string(raw), "\x00\n"), "\x00\n") {
		args := strings.Split(call, "\x00")
		if args[0] != "build" {
			continue
		}
		flags := map[string][]string{}
		for i := 1; i+1 < len(args) && strings.HasPrefix(args[i], "-"); i += 2 {
			flags[args[i]] = append(flags[args[i]], args[i+1])
		}
		if len(flags["--platform"]) != 1 || len(flags["-f"]) != 1 || len(flags["--build-arg"]) != 2 {
			t.Fatalf("unexpected build invocation %q", args)
		}
		platforms = append(platforms, flags["--platform"][0])
		values := map[string]string{}
		for _, arg := range flags["--build-arg"] {
			name, value, _ := strings.Cut(arg, "=")
			values[name] = value
		}
		dockerfile, err := os.ReadFile(flags["-f"][0])
		if err != nil {
			t.Fatal(err)
		}
		if want, err := os.ReadFile(filepath.Join(root, "toolchains/nvkr-exec/Dockerfile")); err != nil || string(dockerfile) != string(want) {
			t.Fatalf("build must use toolchains/nvkr-exec/Dockerfile, got %s: %v", flags["-f"][0], err)
		}
		// The image is built from the last stage, so require exactly one FROM and resolve it
		// with the build arguments the Dockerfile declares before it.
		declared := map[string]bool{}
		from := ""
		for line := range strings.Lines(string(dockerfile)) {
			fields := strings.Fields(line)
			if len(fields) == 2 && fields[0] == "ARG" {
				declared[fields[1]] = true
			} else if len(fields) > 0 && strings.EqualFold(fields[0], "FROM") {
				if from != "" || len(fields) != 2 {
					t.Fatalf("expected a single-stage Dockerfile, got %q", line)
				}
				from = os.Expand(fields[1], func(name string) string {
					if !declared[name] {
						t.Fatalf("FROM uses undeclared argument %q", name)
					}
					return values[name]
				})
			}
		}
		if len(values) != 2 || from != ref {
			t.Fatalf("FROM resolves to %q from %q, want %q", from, flags["--build-arg"], ref)
		}
	}
	if strings.Join(platforms, " ") != "linux/amd64 linux/arm64" {
		t.Fatalf("expected one build per platform, got %q", platforms)
	}
}
