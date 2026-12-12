// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
)

func TestLocalDiskRuntimeUtilityRouting(t *testing.T) {
	for _, platform := range []string{"linux/amd64", "linux/arm64"} {
		t.Run(platform, func(t *testing.T) {
			t.Chdir(t.TempDir())
			payload := []byte("pinned scanner fixture")
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write(payload)
			}))
			defer server.Close()
			transport := http.DefaultTransport
			http.DefaultTransport = server.Client().Transport
			t.Cleanup(func() { http.DefaultTransport = transport })
			_, baseline := internalRuntimePlanFixture(t, platform)
			env := baseline.Environment.Clone()
			env.Publication, env.Signing = nil, nil
			definition := baseline.Definition.Clone()
			definition.InternalTools[0].SBOMTool = "scanner"
			scanner := baseline.CatalogSnapshot.Tools["cosign"]
			scanner.Platform = platform
			scanner.Format, scanner.URL = ToolFormatRaw, server.URL
			scanner.ArchiveDigest, scanner.ExecutableDigest = pipeline.FileDigest(payload), pipeline.FileDigest(payload)
			baseline.CatalogSnapshot.Tools["scanner"] = scanner
			stack, err := catalog.ApplyStack(baseline.CatalogSnapshot)
			if err != nil {
				t.Fatal(err)
			}
			plan, err := Compile(t.Context(), definition, env, stack, "test")
			if err != nil {
				t.Fatal(err)
			}
			local := localOperationSession(plan, withLocalDefaults(LocalRunOptions{}), nil, nil)
			acquisitions := 0
			for _, node := range plan.Graph.Nodes {
				if node.Kind == NodeAcquire && node.IRNode == "" {
					acquisitions++
					if got := local.route(node); got != routeOwned {
						t.Errorf("local acquisition %s routes %s, want original Run owner", node.ID, got)
					}
					if err := local.execute(t.Context(), node); err != nil {
						t.Errorf("local scanner acquisition: %v", err)
					} else {
						_, artifacts := planIndex(plan)
						raw, err := os.ReadFile(artifacts[node.Outputs[0]].Path)
						if err != nil || string(raw) != string(payload) {
							t.Fatalf("scanner bytes changed: %q, %v", raw, err)
						}
					}
				}
			}
			if acquisitions == 0 {
				t.Fatal("fixture lacks scanner acquisition")
			}
			if _, err := admitExecutionNode(t.Context(), plan, "internal/inspector/sbom"); err != nil {
				t.Errorf("offline scanner child rejected the local runtime Plan: %v", err)
			}
			// Descriptive child operations cannot produce, consume or complete a
			// runtime, or observe/package the disk without its original owner.
			for _, id := range []string{"internal/inspector/build-helper", "internal/inspector/terminal-observe", "node-image/build-image", "node-image/terminal-observe"} {
				assertFactoryErrorCode(t, ExecuteNode(t.Context(), plan, id, io.Discard, io.Discard), e.CodeEngineCapability)
			}
		})
	}
}

// TestOperationSessionRouteInventory freezes where each target places every
// operation kind. Owned work was admitted by the local Run's whole Plan;
// admitted work passes the execute-node gate in process; contained work
// launches the pinned execute-node child. Hosted source fetch reaches its
// credential-scoped owner before the session, and hosted admission refuses raw
// Debian outputs, so neither has a hosted row.
func TestOperationSessionRouteInventory(t *testing.T) {
	ordinary := githubTestPlan(t)
	raw, _, _, _, _ := rawDebianFixture(t)
	for _, test := range []struct {
		name          string
		plan          *Plan
		local, hosted map[string]operationRoute
	}{
		{name: "ordinary", plan: ordinary,
			local: map[string]operationRoute{NodeFetch: routeOwned, NodeBuild: routeOwned, NodeVerify: routeAdmitted,
				NodeSBOM: routeContained, NodePackage: routeContained, NodePublish: routeAdmitted},
			hosted: map[string]operationRoute{NodeBuild: routeAdmitted, NodeVerify: routeContained,
				NodeSBOM: routeContained, NodePackage: routeContained, NodePublish: routeAdmitted}},
		{name: "raw debian", plan: raw,
			local: map[string]operationRoute{NodeFetch: routeOwned, NodeBuild: routeOwned, NodeVerify: routeOwned, NodeSBOM: routeOwned}},
	} {
		t.Run(test.name, func(t *testing.T) {
			local := localOperationSession(test.plan, withLocalDefaults(LocalRunOptions{}), nil, nil)
			hosted := githubOperationSession(test.plan, GitHubStepOptions{})
			kinds := map[string]bool{}
			for _, node := range test.plan.Graph.Nodes {
				kinds[node.Kind] = true
				if got, want := local.route(node), test.local[node.Kind]; got != want {
					t.Errorf("local %s routes %s, want %s", node.ID, got, want)
				}
				if test.hosted == nil || node.Kind == NodeFetch {
					continue
				}
				execution, err := test.plan.GitHubExecutionFor(node)
				if err != nil {
					t.Fatal(err)
				}
				if got, want := hosted.route(execution), test.hosted[node.Kind]; got != want {
					t.Errorf("hosted %s routes %s, want %s", node.ID, got, want)
				}
			}
			if len(kinds) != len(test.local) {
				t.Fatalf("fixture kinds %v differ from the frozen inventory %v", kinds, test.local)
			}
		})
	}
}
