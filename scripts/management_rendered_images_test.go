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

func requireManagementShellTools(t *testing.T) {
	t.Helper()
	for _, tool := range []string{"bash", "jq", "yq"} {
		if _, err := exec.LookPath(tool); err != nil {
			if os.Getenv("NVKR_REQUIRE_SHELL_TOOLS") == "1" || os.Getenv("CI") != "" {
				t.Fatal(err)
			}
			t.Skipf("requires %s: %v", tool, err)
		}
	}
}

func TestManagementRenderedImages(t *testing.T) {
	requireManagementShellTools(t)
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
		{"ConfigMap image data is not a workload", inventory, "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: fixture}\ndata: {image: arbitrary-text}\n", true},
		{"bound digest", inventory, pod + image, true},
		{"tag alongside bound digest", inventory, pod + "registry.example.com/server:v0.23.0@" + digest, true},
		{"registry port with tag and digest", strings.ReplaceAll(inventory, "registry.example.com", "registry.example.com:5000"), pod + "registry.example.com:5000/server:v0.23.0@" + digest, true},
		{"wrong registry port", inventory, pod + "registry.example.com:5000/server:v0.23.0@" + digest, false},
		{"tag with wrong digest", inventory, pod + "registry.example.com/server:v0.23.0@" + strings.ReplaceAll(digest, "aaaa", "bbbb"), false},
		{"tag with wrong repository", inventory, pod + "registry.example.com/other:v0.23.0@" + digest, false},
		{"empty tag with digest", inventory, pod + "registry.example.com/server:@" + digest, false},
		{"invalid tag with digest", inventory, pod + "registry.example.com/server:-bad@" + digest, false},
		{"multiple tags with digest", inventory, pod + "registry.example.com/server:first:second@" + digest, false},
		{"init container", inventory, strings.ReplaceAll(pod, "containers:", "initContainers:") + image, true},
		{"operator resource", inventory, "apiVersion: opentelemetry.io/v1beta1\nkind: OpenTelemetryCollector\nspec:\n  image: " + image, true},
		{"bound ACME solver argument", inventory, pod + image + "\n      args: [--acme-http01-solver-image=" + image + "]", true},
		{"bound collector argument", inventory, pod + image + "\n      args: [--collector-image=" + image + "]", true},
		{"upstream collector argument", inventory, pod + image + "\n      args: [--collector-image=docker.io/otel/opentelemetry-collector-k8s@" + digest + "]", false},
		{"unbound allocator argument", inventory, pod + image + "\n      args: [--target-allocator-image=registry.example.com/other@" + digest + "]", false},
		{"unbound ACME solver argument", inventory, pod + image + "\n      args: [--acme-http01-solver-image=quay.io/jetstack/cert-manager-acmesolver:v1.21.1]", false},
		{"empty ACME solver argument", inventory, pod + image + "\n      args: [--acme-http01-solver-image=]", false},
		{"CRD image schema is not a workload", inventory, "apiVersion: apiextensions.k8s.io/v1\nkind: CustomResourceDefinition\nmetadata: {name: fixtures.example.com}\nspec:\n  versions:\n    - schema:\n        openAPIV3Schema:\n          properties:\n            image: {type: string}\n", true},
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

func TestManagementTemporalException(t *testing.T) {
	requireManagementShellTools(t)
	const inventory = `apiVersion: aicr.run/v1beta1
kind: ArtifactInventory
artifacts:
  - name: temporal
    type: chart
    version: "0.74.0"
    archiveDigest: sha256:14a8efe1cc92c91befac151db91f20f9a13962788e9d710c86655add6d966d37
`
	for _, tc := range []struct {
		name, image, chartLabel string
		optIn, wrongArchive, ok bool
	}{
		{"server", "temporalio/server:1.30.3", "temporal-0.74.0", true, false, true},
		{"admin tools", "temporalio/admin-tools:1.30.3", "temporal-0.74.0", true, false, true},
		{"web", "temporalio/ui:2.48.1", "temporal-0.74.0", true, false, true},
		{"no opt-in", "temporalio/server:1.30.3", "temporal-0.74.0", false, false, false},
		{"different tag", "temporalio/server:1.30.4", "temporal-0.74.0", true, false, false},
		{"different registry", "registry.example.com/temporalio/server:1.30.3", "temporal-0.74.0", true, false, false},
		{"different image", "busybox:1.36", "temporal-0.74.0", true, false, false},
		{"different chart", "temporalio/server:1.30.3", "other-0.74.0", true, false, false},
		{"different chart version", "temporalio/server:1.30.3", "temporal-0.75.0", true, false, false},
		{"different chart archive", "temporalio/server:1.30.3", "temporal-0.74.0", true, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			inv := inventory
			if tc.wrongArchive {
				inv = strings.ReplaceAll(inv, "sha256:14a8", "sha256:ffff")
			}
			inventoryPath, renderedPath := filepath.Join(root, "inventory.yaml"), filepath.Join(root, "rendered.yaml")
			swapWrite(t, inventoryPath, inv)
			swapWrite(t, renderedPath, "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  labels:\n    helm.sh/chart: "+tc.chartLabel+"\nspec:\n  template:\n    spec:\n      containers:\n        - name: temporal\n          image: "+tc.image+"\n")
			args := []string{"check-management-rendered-images.sh"}
			if tc.optIn {
				args = append(args, "--allow-temporal-0.74.0-tags")
			}
			args = append(args, inventoryPath, renderedPath)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, "bash", args...)
			cmd.Env = append(os.Environ(), "TMPDIR="+root)
			cmd.WaitDelay = time.Second
			out, err := cmd.CombinedOutput()
			if tc.ok {
				if err != nil {
					t.Fatalf("expected exact Temporal exception to pass: %v\n%s", err, out)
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
