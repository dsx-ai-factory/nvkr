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

func TestManagementCRDOwnership(t *testing.T) {
	for _, tool := range []string{"bash", "jq", "yq"} {
		if _, err := exec.LookPath(tool); err != nil {
			if os.Getenv("NVKR_REQUIRE_SHELL_TOOLS") == "1" {
				t.Fatal(err)
			}
			t.Skipf("requires %s: %v", tool, err)
		}
	}
	const crd = "apiVersion: apiextensions.k8s.io/v1\nkind: CustomResourceDefinition\nmetadata:\n  name: fixtures.example.com\n"
	for _, tc := range []struct {
		name    string
		renders []string
		ok      bool
	}{
		{"List containing CRD", []string{"apiVersion: v1\nkind: List\nitems:\n  - apiVersion: apiextensions.k8s.io/v1\n    kind: CustomResourceDefinition\n    metadata: {name: fixtures.example.com}\n"}, false},
		{"single owner", []string{crd}, true},
		{"distinct owners", []string{crd, strings.ReplaceAll(crd, "fixtures", "others")}, true},
		{"chart without CRDs", []string{"apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: fixture\n"}, true},
		{"duplicate across charts", []string{crd, crd}, false},
		{"duplicate within chart", []string{crd + "---\n" + crd}, false},
		{"webhook conversion", []string{crd + "spec:\n  conversion:\n    strategy: Webhook\n"}, false},
		{"unknown conversion", []string{crd + "spec:\n  conversion:\n    strategy: Future\n"}, false},
		{"missing name", []string{"apiVersion: apiextensions.k8s.io/v1\nkind: CustomResourceDefinition\n"}, false},
		{"obsolete API", []string{strings.ReplaceAll(crd, "io/v1", "io/v1beta1")}, false},
		{"empty chart", []string{"# empty"}, false},
		{"malformed chart", []string{"spec: ["}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			args := []string{"check-management-crds.sh"}
			for i, render := range tc.renders {
				path := filepath.Join(root, string(rune('a'+i))+".yaml")
				swapWrite(t, path, render)
				args = append(args, path)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, "bash", args...)
			cmd.Env = append(os.Environ(), "TMPDIR="+root)
			cmd.WaitDelay = time.Second
			out, err := cmd.CombinedOutput()
			if tc.ok {
				if err != nil {
					t.Fatalf("expected valid ownership: %v\n%s", err, out)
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
