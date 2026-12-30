// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/internal/testutil"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
)

func nativeUtilityNode(t *testing.T, plan *Plan) Node {
	t.Helper()
	for _, node := range plan.Graph.Nodes {
		if node.IRNode == "" && node.Container != "" {
			return node
		}
	}
	t.Fatal("fixture has no utility container")
	return Node{}
}

func TestUtilityPlatformAdmissionBeforeNodeEffects(t *testing.T) {
	plan := nativeGitHubTestPlan(t, map[string]string{"linux/amd64": "ubuntu-24.04", "linux/arm64": "ubuntu-24.04-arm"})
	node := nativeUtilityNode(t, plan)
	for _, tc := range []struct {
		name, daemon, image, calls string
		code                       e.Code
	}{
		{"native", "amd64", "amd64", "info\nversion\nimage\n", ""},
		{"foreign daemon", "arm64", "amd64", "info\n", e.CodeEngineCapability},
		{"foreign image", "amd64", "arm64", "info\nversion\nimage\n", e.CodePreflightFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			work := t.TempDir()
			t.Chdir(work)
			tools := t.TempDir()
			log := filepath.Join(tools, "calls")
			runtimePath := filepath.Join(tools, "docker")
			script := "#!/bin/sh\nprintf '%s\\n' \"$1\" >> " + shellQuote(log) + "\ncase \"$1\" in\ninfo) printf '%s\\n' '{\"ID\":\"test-daemon\",\"OSType\":\"linux\",\"Architecture\":\"" + tc.daemon + "\"}';;\nversion) printf '%s\\n' '{}';;\npull) exit 0;;\nimage) printf '%s\\n' '{\"Id\":\"sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb\",\"Os\":\"linux\",\"Architecture\":\"" + tc.image + "\",\"RepoDigests\":[\"" + node.Container + "\"]}';;\n*) exit 99;;\nesac\n"
			if err := os.WriteFile(runtimePath, []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			err := checkNodePlatform(t.Context(), plan, node.ID, "linux/amd64", func(ctx context.Context, runtime, image, platform string, access ...pipeline.ImageAccess) error {
				if runtime != plan.Environment.RuntimeBinary() || image != node.Container || platform != node.Platform {
					t.Fatal("admission changed the selected utility")
				}
				return pipeline.CheckContainerPlatform(ctx, runtimePath, image, platform, access...)
			})
			if tc.code == "" {
				if err != nil {
					t.Fatal(err)
				}
			} else {
				assertFactoryErrorCode(t, err, tc.code)
			}
			calls, err := os.ReadFile(log)
			if err != nil || string(calls) != tc.calls {
				t.Fatalf("runtime calls: %q, %v", calls, err)
			}
			entries, err := os.ReadDir(work)
			if err != nil || len(entries) != 0 {
				t.Fatalf("preflight created node output: %v %v", entries, err)
			}
		})
	}
}

func TestNodePlatformRevalidatesPlanAndExactNode(t *testing.T) {
	for _, tc := range []struct {
		name     string
		mutate   func(*Plan, *string)
		observed string
		code     e.Code
	}{
		{"invalid full Plan", func(plan *Plan, _ *string) { plan.SchemaVersion = "other" }, "linux/amd64", e.CodeInvalidCatalog},
		{"missing selected node", func(_ *Plan, node *string) { *node = "absent" }, "linux/amd64", e.CodeInvalidCatalog},
		{"foreign helper", func(_ *Plan, _ *string) {}, "linux/arm64", e.CodeEngineCapability},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan := nativeGitHubTestPlan(t, map[string]string{"linux/amd64": "ubuntu-24.04", "linux/arm64": "ubuntu-24.04-arm"})
			selected := nativeUtilityNode(t, plan).ID
			tc.mutate(plan, &selected)
			called := false
			err := checkNodePlatform(t.Context(), plan, selected, tc.observed, func(context.Context, string, string, string, ...pipeline.ImageAccess) error {
				called = true
				return nil
			})
			assertFactoryErrorCode(t, err, tc.code)
			if called {
				t.Fatal("invalid selection reached runtime work")
			}
		})
	}
	assertFactoryErrorCode(t, CheckNodePlatform(t.Context(), nil, "node"), e.CodeUsage)
	assertFactoryErrorCode(t, CheckNodePlatform(testutil.NilContext(), nil, "node"), e.CodeUsage)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	assertFactoryErrorCode(t, CheckNodePlatform(ctx, nil, "node"), e.CodeTimeout)
}

func TestGitHubUtilityHostPreflightBeforeContainerLaunch(t *testing.T) {
	plan := nativeGitHubTestPlan(t, map[string]string{"linux/amd64": "ubuntu-24.04", "linux/arm64": "ubuntu-24.04-arm"})
	// Select a utility platform foreign to this test host. Admission must reject
	// before looking for the on-disk Plan, launching a runtime, or creating output.
	foreign := "linux/arm64"
	if runtime.GOOS+"/"+runtime.GOARCH == foreign {
		foreign = "linux/amd64"
	}
	node := nativeUtilityNode(t, plan)
	node.Platform = foreign
	t.Chdir(t.TempDir())
	err := executeGitHubNode(t.Context(), plan, node, GitHubStepOptions{})
	assertFactoryErrorCode(t, err, e.CodeEngineCapability)
	if !strings.Contains(err.Error(), "native helper platform") {
		t.Fatalf("wrong rejection: %v", err)
	}
	entries, err := os.ReadDir(".")
	if err != nil || len(entries) != 0 {
		t.Fatalf("foreign host created output: %v %v", entries, err)
	}
}

func TestNodePlatformDiagnosticRequiresNativeRoutes(t *testing.T) {
	plan := githubTestPlan(t)
	node := nativeUtilityNode(t, plan)
	called := false
	err := checkNodePlatform(t.Context(), plan, node.ID, "linux/amd64", func(context.Context, string, string, string, ...pipeline.ImageAccess) error {
		called = true
		return nil
	})
	assertFactoryErrorCode(t, err, e.CodeEngineCapability)
	if called || !strings.Contains(err.Error(), "requires explicit native GitHub routes") {
		t.Fatalf("no-route diagnostic reached runtime or wrong refusal: called=%t err=%v", called, err)
	}
}
