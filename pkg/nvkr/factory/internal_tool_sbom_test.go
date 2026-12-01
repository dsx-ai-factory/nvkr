// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
)

func TestInternalToolSBOMOfflineLaunch(t *testing.T) {
	plan := acquiredInternalToolPlan(t, "linux/amd64", "https://example.test/helper", "sha256:"+strings.Repeat("a", 64))
	plan.Environment.Runtime.Runtime = "docker"
	var err error
	plan.EnvironmentDigest, err = plan.Environment.Digest()
	if err != nil {
		t.Fatal(err)
	}
	node := planNode(plan, "internal/inspector/sbom")
	root := t.TempDir()
	t.Chdir(root)
	t.Setenv("PATH", root+string(os.PathListSeparator)+os.Getenv("PATH"))
	calls := filepath.Join(root, "calls")
	t.Setenv("NVKR_TEST_RUNTIME_LOG", calls)
	script := "#!/bin/sh\nprintf '%s\n' CALL \"$@\" >> \"$NVKR_TEST_RUNTIME_LOG\"\n" + preparedUtilityRuntimeProtocol(node, "docker") + "exit 0\n"
	if err := os.WriteFile(filepath.Join(root, "docker"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	raw, err := canonical.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeFactoryFile(t.Context(), FactoryPlanPath, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := launchGitHubUtility(t.Context(), plan, node, GitHubStepOptions{}); err != nil {
		t.Fatal(err)
	}
	raw, err = os.ReadFile(calls)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"--network\nnone", node.Container + "\n/workspace/nvkr-exec", "--internal-tool-sbom", "--plan-digest"} {
		if !strings.Contains(string(raw), want) {
			t.Fatalf("missing %q in %s", want, raw)
		}
	}
	for _, tc := range []struct {
		name   string
		change func(*Node)
	}{
		{"online", func(n *Node) { n.Network = ir.NetworkDefault }},
		{"uncontained", func(n *Node) { n.Container = "" }},
		{"producer", func(n *Node) { n.IRNode = "producer" }},
		{"other output", func(n *Node) { n.Outputs = []string{"foreign"} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			changed := node
			tc.change(&changed)
			assertFactoryErrorCode(t, validateInternalToolSBOMNode(plan, changed), e.CodeEngineCapability)
		})
	}
}

func TestInternalToolSBOMHasSeparateDeadlineReserve(t *testing.T) {
	plan := acquiredInternalToolPlan(t, "linux/amd64", "https://example.test/helper", "sha256:"+strings.Repeat("a", 64))
	stages, _, err := githubStages(plan)
	if err != nil {
		t.Fatal(err)
	}
	for _, stage := range stages {
		if stage.DiskOutput == "" {
			continue
		}
		without := stage
		without.Nodes = nil
		for _, n := range stage.Nodes {
			if n.ID != "internal/inspector/sbom" {
				without.Nodes = append(without.Nodes, n)
			}
		}
		before, _, err := githubDiskStageBudget(plan, without)
		if err != nil {
			t.Fatal(err)
		}
		if stage.diskExecutionBudget-before != time.Hour {
			t.Fatal("scanner consumed the shared completion reserve")
		}
		seen := false
		err = executeGitHubDiskNodes(t.Context(), plan, stage, &LocalRunResult{}, GitHubStepOptions{}, func(ctx context.Context, n Node) error {
			if n.ID == "internal/inspector/sbom" {
				seen = true
				deadline, ok := ctx.Deadline()
				if !ok || time.Until(deadline) > time.Hour {
					t.Fatal("scanner lacks its bounded deadline")
				}
			}
			return nil
		}, func(context.Context) error { return nil })
		if err != nil || !seen {
			t.Fatalf("scanner dispatch: %v, seen=%v", err, seen)
		}
	}
}

// Runtime production is exercised separately; this fixture checks offline evidence routing.
func acquiredInternalToolPlan(t *testing.T, platform, _, _ string) *Plan {
	_, plan := internalRuntimePlanFixture(t, platform)
	return plan
}
