// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"runtime"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/buildgraph"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	authored "github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
)

func cloneRuntimePlan(t *testing.T, plan *Plan) *Plan {
	t.Helper()
	raw, err := canonical.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	var copy Plan
	if err := canonical.UnmarshalExact(raw, &copy); err != nil {
		t.Fatal(err)
	}
	return &copy
}

// Run the same executable boundaries for pinned-tool and source consumers, on
// both architecture plans. Each mutation is otherwise a complete valid Plan.
func testRuntimeBoundaries(t *testing.T, original *Plan) {
	t.Helper()
	t.Run("native selection", func(t *testing.T) {
		for _, host := range []string{"linux/amd64", "linux/arm64"} {
			operations, err := ClassifyNativeOperations(original, host)
			if err != nil {
				t.Fatal(err)
			}
			selection := &localNativeSelection{operations: map[string]NativeOperation{}}
			for _, operation := range operations {
				selection.operations[operation.ID] = operation
			}
			tool := original.InternalTools[0]
			producer := artifactProducers(original.Graph.Artifacts)[tool.ArtifactID]
			want := OperationNative
			if tool.Platform != host {
				want = OperationForeign
			}
			if got := selection.operations[producer].Class; got != want {
				t.Fatalf("runtime %s on %s = %s, want %s", producer, host, got, want)
			}
			if want == OperationForeign {
				for _, node := range original.Graph.Nodes {
					if len(node.InternalTools) != 0 && selection.includes(node.ID) {
						t.Fatalf("consumer %s selected without its Run-built runtime", node.ID)
					}
				}
				if err := admitLocalInternalToolsFor(original, selection); err != nil {
					t.Fatalf("foreign runtime reached host admission: %v", err)
				}
			}
		}
	})
	t.Run("local native admission", func(t *testing.T) {
		want := e.CodeEngineCapability
		if runtime.GOOS == "linux" && original.InternalTools[0].Platform == "linux/"+runtime.GOARCH {
			want = ""
		}
		if err := admitLocalInternalTools(original); factoryErrorCode(err) != want {
			t.Fatalf("error=%v, want %s", err, want)
		}
	})
	t.Run("GitLab runtime owner unavailable", func(t *testing.T) {
		err := ValidateGitLabPlan(t.Context(), original)
		assertFactoryErrorCode(t, err, e.CodeEngineCapability)
		if !strings.Contains(err.Error(), "Run-built runtime owner") {
			t.Fatal(err)
		}
	})
	t.Run("source credential inside runtime group", func(t *testing.T) {
		plan := cloneRuntimePlan(t, original)
		var source Node
		for _, build := range plan.Builds {
			if !strings.HasPrefix(build.Name, "internal/") {
				continue
			}
			for _, instruction := range build.Graph.Nodes {
				if instruction.Kind != ir.KindFetch {
					continue
				}
				plan.Environment.SourceAccess = map[string]authored.SourceAccess{instruction.Repo: {CredentialRef: "github:SYNTHETIC", Mirror: "https://example.test/source"}}
				source = Node{Kind: NodeFetch, BuildTarget: build.Name, IRNode: instruction.ID}
				break
			}
		}
		if len(githubSourceEnvironment(plan, source)) == 0 {
			t.Fatal("fixture lacks source authority")
		}
		_, _, err := projectExecutionStages(plan, func(n Node) (Node, error) {
			projected, err := plan.GitHubExecutionFor(n)
			if projected.ID == "internal/runtime/sbom" {
				projected.Kind, projected.BuildTarget, projected.IRNode = source.Kind, source.BuildTarget, source.IRNode
			}
			return projected, err
		}, true)
		assertFactoryErrorCode(t, err, e.CodeEngineCapability)
		if !strings.Contains(err.Error(), "credential-free native GitHub placement") {
			t.Fatal(err)
		}
	})
	t.Run("foreign runtime architecture", func(t *testing.T) {
		selected, err := runtimeProducerSelections(original.Definition, original.Builds)
		if err != nil {
			t.Fatal(err)
		}
		for name, producer := range selected {
			if producer.Platform == "linux/amd64" {
				producer.Platform = "linux/arm64"
			} else {
				producer.Platform = "linux/amd64"
			}
			selected[name] = producer
		}
		for _, build := range original.Builds {
			if strings.HasPrefix(build.Name, "internal/") {
				continue
			}
			resolved := &buildgraph.Resolved{Platform: build.Platform, Components: build.ResolvedComponents}
			_, err := buildgraph.CompileForRuntimeProducers(resolved, nil, selected)
			assertFactoryErrorCode(t, err, e.CodeEngineCapability)
		}
	})
	t.Run("substituted producer Build digest", func(t *testing.T) {
		plan := cloneRuntimePlan(t, original)
		plan.InternalTools[0].BuildDigest = "sha256:" + strings.Repeat("f", 64)
		nodes, artifacts := planIndex(plan)
		assertFactoryErrorCode(t, bindInternalToolUses(*plan, nodes, artifacts), e.CodeEngineCapability)
	})
	t.Run("nested runtime", func(t *testing.T) {
		plan := cloneRuntimePlan(t, original)
		for i := range plan.Builds {
			build := &plan.Builds[i]
			if !strings.HasPrefix(build.Name, "internal/") {
				continue
			}
			for j := range build.Graph.Nodes {
				n := &build.Graph.Nodes[j]
				if n.Kind != ir.KindBuild {
					continue
				}
				n.Toolchain, n.ToolchainPlatform = "", ""
				n.ToolchainProducer = &ir.RuntimeProducer{Name: "outer", Component: "outer", Platform: build.Platform, BuildDigest: "sha256:" + strings.Repeat("e", 64)}
			}
			var err error
			build.BuildDigest, err = build.Graph.Digest()
			if err != nil {
				t.Fatal(err)
			}
			if err := pipeline.ValidateProducedRuntimeProducer(build.Graph, build.BuildDigest, "runtime"); err != nil {
				t.Fatalf("fixture must reach nested producer check: %v", err)
			}
		}
		_, err := runtimeProducerSelections(plan.Definition, plan.Builds)
		assertFactoryErrorCode(t, err, e.CodeEngineCapability)
	})
	for _, kind := range []string{NodePublish, NodeSign} {
		t.Run("hosted authority "+kind, func(t *testing.T) {
			_, _, err := projectExecutionStages(original, func(n Node) (Node, error) {
				projected, err := original.GitHubExecutionFor(n)
				if projected.ID == "internal/runtime/sbom" {
					projected.Kind = kind
				}
				return projected, err
			}, true)
			assertFactoryErrorCode(t, err, e.CodeEngineCapability)
			if !strings.Contains(err.Error(), "credential-free native GitHub placement") {
				t.Fatalf("wrong refusal boundary: %v", err)
			}
		})
	}
	t.Run("hosted foreign platform", func(t *testing.T) {
		_, _, err := projectExecutionStages(original, func(n Node) (Node, error) {
			projected, err := original.GitHubExecutionFor(n)
			if projected.ID == "internal/runtime/sbom" {
				projected.Platform = "darwin/arm64"
			}
			return projected, err
		}, true)
		assertFactoryErrorCode(t, err, e.CodeEngineCapability)
	})
	for _, key := range []string{sourceTokenEnv, githubImageToken, "NVKR_CREDENTIAL", "ACTIONS_ID_TOKEN_REQUEST_TOKEN"} {
		t.Run("hosted credential "+key, func(t *testing.T) {
			if err := admitGitHubPlan(t.Context(), original); err != nil {
				t.Fatalf("fixture must reach credential gate: %v", err)
			}
			t.Setenv(key, "synthetic-test-credential")
			err := RunGitHubRuntime(t.Context(), original, "absent-stage", GitHubStepOptions{})
			assertFactoryErrorCode(t, err, e.CodeEngineCapability)
			if !strings.Contains(err.Error(), "unrelated credential") {
				t.Fatalf("credential reached stage selection: %v", err)
			}
		})
	}
	t.Run("borrow original owner", func(t *testing.T) {
		digest, err := original.IdentityDigest()
		if err != nil {
			t.Fatal(err)
		}
		tool := original.InternalTools[0]
		selected := &ir.RuntimeProducer{Name: tool.Name, Component: tool.Component, Platform: tool.Platform, BuildDigest: tool.BuildDigest}
		consumer := Node{InternalTools: []string{tool.Name}}
		for _, tc := range []struct {
			name  string
			owner *LocalRunResult
			want  e.Code
		}{
			{"caller supplied receipt", &LocalRunResult{PlanDigest: digest}, e.CodeVerifyFailed},
			{"foreign Plan", &LocalRunResult{PlanDigest: "sha256:" + strings.Repeat("f", 64)}, e.CodeVerifyFailed},
			{"closed owner", &LocalRunResult{PlanDigest: digest, diskClosed: true}, e.CodeGateUnmet},
		} {
			t.Run("retain/"+tc.name, func(t *testing.T) {
				assertFactoryErrorCode(t, tc.owner.retainInternalRuntime(t.Context(), original, tool, &pipeline.ProducedRuntime{}), tc.want)
			})
		}
		for _, tc := range []struct {
			name  string
			owner *LocalRunResult
			want  e.Code
		}{
			{"missing production", &LocalRunResult{PlanDigest: digest}, e.CodeGateUnmet},
			{"foreign Plan", &LocalRunResult{PlanDigest: "sha256:" + strings.Repeat("f", 64)}, e.CodeVerifyFailed},
			{"closed owner", &LocalRunResult{PlanDigest: digest, diskClosed: true, internalRuntimes: map[string]*pipeline.ProducedRuntime{tool.Name: {}}}, e.CodeGateUnmet},
		} {
			t.Run(tc.name, func(t *testing.T) {
				_, err := tc.owner.borrowInternalRuntime(t.Context(), original, consumer, selected)
				assertFactoryErrorCode(t, err, tc.want)
			})
		}
	})
}
