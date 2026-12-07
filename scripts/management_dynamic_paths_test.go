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

func TestManagementDynamicPaths(t *testing.T) {
	for _, tool := range []string{"bash", "jq", "yq"} {
		if _, err := exec.LookPath(tool); err != nil {
			if os.Getenv("NVKR_REQUIRE_SHELL_TOOLS") == "1" {
				t.Fatal(err)
			}
			t.Skipf("requires %s: %v", tool, err)
		}
	}
	for _, tc := range []struct {
		name  string
		paths []string
		file  string
		ok    bool
	}{
		{"existing scalar", []string{"controller:secrets.dbSecretName"}, "components/controller/values.yaml", true},
		{"existing array", []string{"controller:imagePullSecrets"}, "components/controller/values.yaml", true},
		{"existing null leaf", []string{"controller:optional"}, "components/controller/values.yaml", true},
		{"unknown path", []string{"controller:does.not.exist"}, "components/controller/values.yaml", false},
		{"unselected component", []string{"other:secrets.dbSecretName"}, "components/controller/values.yaml", false},
		{"duplicate export", []string{"controller:imagePullSecrets", "controller:imagePullSecrets"}, "components/controller/values.yaml", false},
		{"empty segment", []string{"controller:secrets..dbSecretName"}, "components/controller/values.yaml", false},
		{"missing separator", []string{"controller"}, "components/controller/values.yaml", false},
		{"path traversal", []string{"controller:secrets.dbSecretName"}, "components/../../values.yaml", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parent := t.TempDir()
			root := filepath.Join(parent, "recipes")
			if err := os.MkdirAll(filepath.Join(root, "components", "controller"), 0700); err != nil {
				t.Fatal(err)
			}
			swapWrite(t, filepath.Join(root, "components", "controller", "values.yaml"), "secrets:\n  dbSecretName: existing\nimagePullSecrets: []\noptional: null\n")
			// The traversal target exists and contains the requested path.
			swapWrite(t, filepath.Join(parent, "values.yaml"), "secrets:\n  dbSecretName: outside\n")
			data, err := json.Marshal(map[string]any{"spec": map[string]any{"bundle": map[string]any{"deployment": map[string]any{"dynamic": tc.paths}}}})
			if err != nil {
				t.Fatal(err)
			}
			swapWrite(t, filepath.Join(root, "config.json"), string(data))
			swapWrite(t, filepath.Join(root, "recipe.yaml"), "componentRefs:\n- name: controller\n  valuesFile: "+tc.file+"\n")
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, "bash", "check-management-dynamic-paths.sh", filepath.Join(root, "config.json"), root, filepath.Join(root, "recipe.yaml"))
			cmd.Env = append(os.Environ(), "TMPDIR="+root)
			cmd.WaitDelay = time.Second
			out, err := cmd.CombinedOutput()
			if tc.ok {
				if err != nil {
					t.Fatalf("expected existing path to pass: %v\n%s", err, out)
				}
				return
			}
			if tc.name == "path traversal" && !strings.Contains(string(out), "unsafe values path") {
				t.Fatalf("expected traversal-specific refusal: %v\n%s", err, out)
			}
			exit, ok := err.(*exec.ExitError)
			if !ok || exit.ExitCode() != 16 || !strings.Contains(string(out), "NVKR-E-INVALID-CATALOG") {
				t.Fatalf("expected coded refusal, got %v\n%s", err, out)
			}
		})
	}
}
