// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package scripts_test

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestManagementImageValues(t *testing.T) {
	for _, tool := range []string{"bash", "jq", "yq"} {
		if _, err := exec.LookPath(tool); err != nil {
			if os.Getenv("NVKR_REQUIRE_SHELL_TOOLS") == "1" {
				t.Fatal(err)
			}
			t.Skipf("requires %s", tool)
		}
	}
	const digest = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	for _, tc := range []struct {
		name, format, mutation string
		valid                  bool
	}{
		{"tag and digest", "tag-digest", "", true},
		{"digest field", "digest", "", true},
		{"missing index", "tag-digest", "index", false},
		{"missing child", "tag-digest", "child", false},
		{"single platform", "tag-digest", "platform", false},
		{"stale artifact release", "tag-digest", "release", false},
		{"unknown format", "unknown", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			componentDir := filepath.Join(root, "management-clusters", "recipes", "components", "example")
			sourceDir := filepath.Join(root, "source")
			for _, dir := range []string{componentDir, sourceDir} {
				if err := os.MkdirAll(dir, 0755); err != nil {
					t.Fatal(err)
				}
			}
			catalog := "components:\n  server:\n    source: upstream\n    platforms: [linux/amd64, linux/arm64]\n    prebuilt: {image: example/server:v1}\n"
			lock := "pins:\n  upstream: {tag: v1}\nartifacts:\n  server:\n    tag: v1\n    imageParentDigest: " + digest + "\n    digests:\n      amd64: " + digest + "\n      arm64: " + digest + "\n"
			switch tc.mutation {
			case "release":
				lock = strings.ReplaceAll(lock, "    tag: v1", "    tag: v0")
			case "index":
				lock = strings.ReplaceAll(lock, "    imageParentDigest: "+digest+"\n", "")
			case "child":
				lock = strings.ReplaceAll(lock, "      arm64: "+digest+"\n", "")
			case "platform":
				catalog = strings.ReplaceAll(catalog, ", linux/arm64", "")
			}
			swapWrite(t, filepath.Join(sourceDir, "registry.yaml"), catalog)
			swapWrite(t, filepath.Join(sourceDir, "pins.lock.yaml"), lock)
			swapWrite(t, filepath.Join(componentDir, "site-base.yaml"), "replicas: 2\n")
			swapWrite(t, filepath.Join(componentDir, "image-pins.yaml"), "images:\n- catalog: source\n  component: server\n  valuesPath: [image]\n  format: "+tc.format+"\n  registryField: true\n")
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			run := func(mode string) ([]byte, error) {
				cmd := exec.CommandContext(ctx, "bash", "generate-management-image-values.sh", mode, root)
				cmd.Env = append(os.Environ(), "TMPDIR="+root)
				cmd.WaitDelay = time.Second
				return cmd.CombinedOutput()
			}
			out, err := run("--write")
			if !tc.valid {
				exit, ok := err.(*exec.ExitError)
				if !ok || exit.ExitCode() != 16 || !strings.Contains(string(out), "NVKR-E-INVALID-CATALOG") {
					t.Fatalf("expected coded refusal: %v\n%s", err, out)
				}
				return
			}
			if err != nil {
				t.Fatalf("generate: %v\n%s", err, out)
			}
			raw, err := exec.CommandContext(ctx, "yq", "-o=json", ".", filepath.Join(componentDir, "site-values.yaml")).Output()
			if err != nil {
				t.Fatal(err)
			}
			var values struct {
				Replicas int
				Image    struct{ Repository, Tag, Digest, Registry string }
			}
			if err := json.Unmarshal(raw, &values); err != nil {
				t.Fatal(err)
			}
			if values.Replicas != 2 || values.Image.Repository != "example/server" || values.Image.Registry != "docker.io" {
				t.Fatalf("unexpected values: %s", raw)
			}
			if tc.format == "tag-digest" && values.Image.Tag != "v1@"+digest {
				t.Fatalf("missing tag@digest: %s", raw)
			}
			if tc.format == "digest" && (values.Image.Digest != digest || values.Image.Tag != "") {
				t.Fatalf("missing digest field: %s", raw)
			}
			if out, err := run("--check"); err != nil {
				t.Fatalf("fresh values drift: %v\n%s", err, out)
			}
			swapWrite(t, filepath.Join(componentDir, "site-values.yaml"), "replicas: 99\n")
			if out, err := run("--check"); err == nil || !strings.Contains(string(out), "generated values drift") {
				t.Fatalf("failed to detect drift: %v\n%s", err, out)
			}
		})
	}
}
