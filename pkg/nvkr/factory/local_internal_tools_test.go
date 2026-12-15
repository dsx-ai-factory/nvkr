// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

// localNVKEOSPlan compiles a maintained native KVM Definition that
// scripts/nvke-os-local.sh runs. It builds its Packer runtime inside the Run.
func localNVKEOSPlan(t *testing.T, definition, arch string) *Plan {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	plan, _, err := CaptureCompileFiles(t.Context(), root, definition,
		"inputs/environments/local-linux-"+arch+"-kvm.yaml", "v0.0.0 (test)")
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.InternalTools) != 1 || !plan.usesProducedImage(plan.InternalTools[0].Name) {
		t.Fatalf("fixture lost its in-Run Packer runtime: %+v", plan.InternalTools)
	}
	if plan.Environment.GitHubARC != "" || len(plan.Environment.PackageInspectionProfiles) != 0 {
		t.Fatal("fixture must have no hosted grouped executor")
	}
	return plan
}

// A local Run admits its in-Run runtime once for the whole Plan. It acquires
// the runtime's pinned scanner itself; the helpers it launches apply the same
// local admission, while every hosted executor keeps requiring its original
// native grouped executor for the same Plan.
func TestLocalRunAdmitsInRunRuntimeOperations(t *testing.T) {
	for _, arch := range []string{"amd64", "arm64"} {
		for _, definition := range []string{"inputs/definitions/diagnostics/os-" + arch + ".yaml",
			"inputs/definitions/diagnostics/ubuntu24/definition-" + arch + ".yaml"} {
			t.Run(definition, func(t *testing.T) {
				plan := localNVKEOSPlan(t, definition, arch)
				session := localOperationSession(plan, withLocalDefaults(LocalRunOptions{}), nil, nil)
				_, artifacts := planIndex(plan)
				scanners, helpers := 0, 0
				for _, node := range plan.Graph.Nodes {
					if node.Kind == NodeVerify && plan.hasCompiledDiskTarget(node.BuildTarget, artifacts) {
						continue // The Run observes its held disk without this session.
					}
					route := session.route(node)
					if _, internal := plan.internalToolForTarget(node.BuildTarget); internal && node.Kind == NodeSBOM {
						// Owned by the Run, then computed by the helper it launches.
						helpers++
						if route != routeOwned {
							t.Fatalf("internal SBOM %s routes %s", node.ID, route)
						}
						if err := validateInternalToolSBOMNode(plan, node); err != nil {
							t.Fatal(err)
						}
						if _, err := admitExecutionNode(t.Context(), plan, node.ID, true); err != nil {
							t.Fatalf("local internal SBOM helper %s: %v", node.ID, err)
						}
						if _, err := admitOperation(t.Context(), plan, node.ID, true); err != nil {
							t.Fatalf("local helper %s: %v", node.ID, err)
						}
						_, err := admitExecutionNode(t.Context(), plan, node.ID, false)
						assertFactoryErrorCode(t, err, e.CodeEngineCapability)
						_, err = admitOperation(t.Context(), plan, node.ID, false)
						assertFactoryErrorCode(t, err, e.CodeEngineCapability)
						continue
					}
					if node.Kind == NodeAcquire && node.IRNode == "" {
						scanners++
						if !localInternalToolScanner(plan, node) || route != routeOwned {
							t.Fatalf("in-Run runtime scanner %s routes %s, want %s", node.ID, route, routeOwned)
						}
						continue
					}
					if route != routeOwned {
						t.Fatalf("unexpected %s operation %s", route, node.ID)
					}
				}
				if scanners != 1 || helpers != 1 {
					t.Fatalf("fixture has %d scanner acquisitions and %d internal SBOM helpers, want one each", scanners, helpers)
				}
			})
		}
	}
}

// Only an in-Run tool's SBOM input is a local Run's own scanner acquisition.
func TestLocalInternalToolScannerSelection(t *testing.T) {
	plan := localNVKEOSPlan(t, "inputs/definitions/diagnostics/os-amd64.yaml", "amd64")
	scanner := planNode(plan, "tool/syft-amd64")
	for _, tc := range []struct {
		name string
		plan *Plan
		node func(Node) Node
		want bool
	}{
		{"scanner", plan, func(n Node) Node { return n }, true},
		{"no Plan", nil, func(n Node) Node { return n }, false},
		{"producer pull", plan, func(n Node) Node { n.IRNode = "pull-tool"; return n }, false},
		{"other kind", plan, func(n Node) Node { n.Kind = NodeFetch; return n }, false},
		{"unconsumed output", plan, func(n Node) Node { n.Outputs = []string{"tool/other"}; return n }, false},
		{"several outputs", plan, func(n Node) Node { n.Outputs = append(n.Outputs, "tool/other"); return n }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := localInternalToolScanner(tc.plan, tc.node(scanner)); got != tc.want {
				t.Fatalf("scanner selection = %t, want %t", got, tc.want)
			}
		})
	}
}

// The local admission does not relax the in-Run tool contract itself.
func TestLocalRunInRunRuntimeOperationsKeepToolContract(t *testing.T) {
	plan := localNVKEOSPlan(t, "inputs/definitions/diagnostics/os-amd64.yaml", "amd64")
	tool := plan.InternalTools[0]
	for i := range plan.Graph.Nodes {
		if containsString(plan.Graph.Nodes[i].InternalTools, tool.Name) {
			plan.Graph.Nodes[i].InternalTools = nil
		}
	}
	assertFactoryErrorCode(t, admitLocalInternalToolExecution(plan), e.CodeEngineCapability)
}

// Only a local Run tells its helper to apply the local admission; hosted
// helper steps launch the same child without it.
func TestLocalUtilityLaunchSelectsLocalAdmission(t *testing.T) {
	plan, node, calls := githubRunnerRuntimeFixture(t, "exit 0\n")
	options := LocalRunOptions{Workspace: t.TempDir(), Runtime: plan.Environment.RuntimeBinary(), Stdout: io.Discard, Stderr: io.Discard}
	if err := launchLocalUtility(t.Context(), plan, node, options, map[string]string{node.Platform: "runner"}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(calls)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "execute-node\n") || !strings.Contains(string(raw), "\n--local\n") {
		t.Fatalf("local helper launch lacks --local:\n%s", raw)
	}
	if err := os.Remove(calls); err != nil {
		t.Fatal(err)
	}
	if err := launchGitHubUtility(t.Context(), plan, node, GitHubStepOptions{}); err != nil {
		t.Fatal(err)
	}
	if raw, err = os.ReadFile(calls); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "execute-node\n") || strings.Contains(string(raw), "\n--local\n") {
		t.Fatalf("hosted helper launch selected local admission:\n%s", raw)
	}
}
