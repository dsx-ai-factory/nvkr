// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/factory"
)

// A local Run's helper names --local so execute-node admits the Plan's in-Run
// runtime with the Run's local rules; without it the hosted admission refuses.
func TestFactoryExecuteNodeLocalHelperAdmission(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	plan, _, err := factory.CaptureCompileFiles(t.Context(), root, "inputs/definitions/diagnostics/os-amd64.yaml",
		"inputs/environments/local-linux-amd64-kvm.yaml", "v0.0.0 (test)")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := canonical.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	digest, err := plan.Digest()
	if err != nil {
		t.Fatal(err)
	}
	const node = "internal/nvke-node-image-amd64-runtime/sbom"
	const hosted = "internal tools require an original native grouped executor"
	for _, test := range []struct {
		name string
		args []string
		want string
	}{
		{"hosted helper", []string{"--node", node}, hosted},
		// Admitted; the in-process dispatcher then keeps internal evidence with its Run.
		{"local helper", []string{"--local", "--node", node}, "internal tool evidence requires its original Run dispatcher"},
		{"hosted internal SBOM", []string{"--internal-tool-sbom", "--plan-digest", digest, "--node", node}, hosted},
		// Admitted; the empty workspace or a foreign host fails after admission.
		{"local internal SBOM", []string{"--local", "--internal-tool-sbom", "--plan-digest", digest, "--node", node}, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			if err := os.WriteFile("plan.json", raw, 0o600); err != nil {
				t.Fatal(err)
			}
			_, err := invokeLifecycleCLI(t, append([]string{"factory", "execute-node", "--plan", "plan.json"}, test.args...)...)
			if err == nil {
				t.Fatal("execute-node completed without its Run's inputs")
			}
			if test.want == "" {
				if strings.Contains(err.Error(), hosted) {
					t.Fatalf("local helper kept the hosted admission: %v", err)
				}
				return
			}
			assertLifecycleCommandCode(t, err, e.CodeEngineCapability)
			if !strings.Contains(err.Error(), test.want) {
				t.Fatalf("error = %v, want %q", err, test.want)
			}
		})
	}
}
