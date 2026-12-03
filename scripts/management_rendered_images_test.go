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

func TestManagementRenderedImages(t *testing.T) {
	for _, tool := range []string{"bash", "jq", "yq"} {
		if _, err := exec.LookPath(tool); err != nil {
			if os.Getenv("NVKR_REQUIRE_SHELL_TOOLS") == "1" {
				t.Fatal(err)
			}
			t.Skipf("requires %s: %v", tool, err)
		}
	}
	const digest = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	const image = "registry.example.com/server@" + digest
	const inventory = `apiVersion: aicr.run/v1beta1
kind: ArtifactInventory
artifacts:
  - name: server
    type: image
    reference: oci://registry.example.com/server
    manifestDigest: ` + digest + "\n"
	const pod = "apiVersion: v1\nkind: Pod\nspec:\n  containers:\n    - name: server\n      image: "
	for _, tc := range []struct {
		name, inventory, rendered string
		ok                        bool
	}{
		{"bound digest", inventory, pod + image, true},
		{"init container", inventory, strings.ReplaceAll(pod, "containers:", "initContainers:") + image, true},
		{"operator resource", inventory, "apiVersion: opentelemetry.io/v1beta1\nkind: OpenTelemetryCollector\nspec:\n  image: " + image, true},
		{"CRD without images", inventory, "apiVersion: apiextensions.k8s.io/v1\nkind: CustomResourceDefinition\nmetadata:\n  name: fixtures.example.com", true},
		{"unused shared inventory entry", inventory + "  - name: unused\n    type: image\n    reference: oci://registry.example.com/unused\n    manifestDigest: " + digest + "\n", pod + image, true},
		{"mutable tag", inventory, pod + "registry.example.com/server:1.0", false},
		{"wrong digest", inventory, pod + strings.ReplaceAll(image, "aaaa", "bbbb"), false},
		{"wrong repository", inventory, pod + "registry.example.com/other@" + digest, false},
		{"Temporal split binding", inventory, pod + `"registry.example.com/server:"`, false},
		{"Temporal full reference binding", inventory, pod + `"` + image + `:"`, false},
		{"later document unbound", inventory, pod + image + "\n---\n" + pod + "unknown:latest", false},
		{"non-string image", inventory, pod + "{repository: unknown}", false},
		{"empty image", inventory, pod + "null", false},
		{"empty render", inventory, "# no resources", false},
		{"scalar render", inventory, "not a resource", false},
		{"malformed render", inventory, "spec: [", false},
		{"native child inventory", inventory + "    platform: {os: linux, architecture: arm64}\n", pod + image, false},
		{"missing inventory kind", strings.ReplaceAll(inventory, "kind: ArtifactInventory\n", ""), pod + image, false},
		{"duplicate inventory documents", inventory + "---\n" + inventory, pod + image, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			inventoryPath, renderedPath := filepath.Join(root, "inventory.yaml"), filepath.Join(root, "rendered.yaml")
			swapWrite(t, inventoryPath, tc.inventory)
			swapWrite(t, renderedPath, tc.rendered)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, "bash", "check-management-rendered-images.sh", inventoryPath, renderedPath)
			cmd.Env = append(os.Environ(), "TMPDIR="+root)
			cmd.WaitDelay = time.Second
			out, err := cmd.CombinedOutput()
			if tc.ok {
				if err != nil {
					t.Fatalf("expected inventory-bound images to pass: %v\n%s", err, out)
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
