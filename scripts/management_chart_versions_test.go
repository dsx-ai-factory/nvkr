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

func TestManagementChartVersions(t *testing.T) {
	for _, tool := range []string{"bash", "jq", "yq"} {
		if _, err := exec.LookPath(tool); err != nil {
			if os.Getenv("NVKR_REQUIRE_SHELL_TOOLS") == "1" {
				t.Fatal(err)
			}
			t.Skipf("requires %s: %v", tool, err)
		}
	}
	for _, tc := range []struct {
		name, inventoryVersion, overlayVersion, component string
		ok                                                bool
	}{
		{"exact version", "v1.21.1", "v1.21.1", "cert-manager", true},
		{"wrong inventory", "v1.22.0", "v1.21.1", "cert-manager", false},
		{"wrong overlay", "v1.21.1", "v1.22.0", "cert-manager", false},
		{"same wrong versions", "v1.22.0", "v1.22.0", "cert-manager", false},
		{"range overlay", "v1.21.1", ">=1.21.0", "cert-manager", false},
		{"missing overlay version", "v1.21.1", "", "cert-manager", false},
		{"leading v matters", "1.21.1", "v1.21.1", "cert-manager", false},
		{"unknown binding component", "v1.21.1", "v1.21.1", "missing", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			for _, dir := range []string{"artifacts", "overlays"} {
				if err := os.Mkdir(filepath.Join(root, dir), 0700); err != nil {
					t.Fatal(err)
				}
			}
			swapWrite(t, filepath.Join(root, "registry.yaml"), "components:\n- name: cert-manager\n  helm:\n    defaultVersion: v1.21.1\n")
			swapWrite(t, filepath.Join(root, "artifacts", "bindings.yaml"), "charts:\n  chart:\n    component: "+tc.component+"\n")
			swapWrite(t, filepath.Join(root, "inventory.yaml"), "artifacts:\n- name: chart\n  type: chart\n  version: "+tc.inventoryVersion+"\n")
			swapWrite(t, filepath.Join(root, "overlays", "site.yaml"), "spec:\n  componentRefs:\n  - name: cert-manager\n    type: Helm\n    version: '"+tc.overlayVersion+"'\n")
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, "bash", "check-management-chart-versions.sh", root, filepath.Join(root, "inventory.yaml"))
			cmd.Env = append(os.Environ(), "TMPDIR="+root)
			cmd.WaitDelay = time.Second
			out, err := cmd.CombinedOutput()
			if tc.ok {
				if err != nil {
					t.Fatalf("expected checked versions to pass: %v\n%s", err, out)
				}
				return
			}
			exit, ok := err.(*exec.ExitError)
			if !ok || exit.ExitCode() != 16 || !strings.Contains(string(out), "NVKR-E-INVALID-CATALOG") {
				t.Fatalf("expected coded refusal, got %v\n%s", err, out)
			}
		})
	}
}
