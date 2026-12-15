// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"context"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/execution"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
)

func TestLocalTimedBuildDispatch(t *testing.T) {
	plan := buildOnlyPlan(t, "ubuntu-24.04")
	index := bindFirstTestPlanExecution(t, plan, &execution.Requirements{TimeoutSeconds: 60})
	node := plan.Graph.Nodes[index]
	if err := rejectUnsupportedLocalPlanRequirements(plan, "local"); err != nil {
		t.Fatal(err)
	}
	var utility string
	for _, candidate := range plan.Graph.Nodes {
		if candidate.Kind == NodeSBOM {
			utility = candidate.ID
			break
		}
	}
	if utility == "" {
		t.Fatal("missing SBOM utility")
	}
	for _, tc := range []struct {
		name, id string
		local    bool
		allowed  bool
	}{
		{"local utility", utility, true, true},
		{"standalone utility", utility, false, false},
		{"local producer outside Run", node.ID, true, false},
		{"standalone producer", node.ID, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := admitExecutionNode(t.Context(), plan, tc.id, tc.local)
			if !tc.allowed {
				assertFactoryErrorCode(t, err, e.CodeEngineCapability)
			} else if err != nil {
				t.Fatal(err)
			}
		})
	}
	for _, earlier := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
			defer cancel()
			want := time.Minute
			if earlier {
				want = 5 * time.Second
				var stop context.CancelFunc
				ctx, stop = context.WithTimeout(ctx, want)
				defer stop()
			}
			called := false
			session := localOperationSession(plan, withLocalDefaults(LocalRunOptions{}), nil, func(n ir.Node, options pipeline.RunOptions) (*pipeline.ArtifactResult, error) {
				called = true
				deadline, ok := options.Ctx.Deadline()
				if !ok || time.Until(deadline) != want || n.Requirements != nil || n.ExecutionBinding != nil {
					t.Fatal("launcher did not receive the bounded instruction")
				}
				<-options.Ctx.Done()
				return nil, options.Ctx.Err()
			})
			err := session.dispatch(ctx, plan, node)
			assertFactoryErrorCode(t, err, e.CodeTimeout)
			if !called || !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("producer deadline not enforced: %v", err)
			}
		})
	}
}

func TestLocalTimedDiskAndRuntimeLaunch(t *testing.T) {
	t.Chdir("../../..")
	const dPath = "inputs/definitions/diagnostics/os-amd64.yaml"
	const envPath = "inputs/environments/local-linux-amd64-kvm.yaml"
	d, err := definition.LoadDefinition(t.Context(), dPath)
	if err != nil {
		t.Fatal(err)
	}
	env, err := definition.LoadEnvironment(t.Context(), envPath)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := compileDocumentsWithLoader(t.Context(), dPath, d, envPath, env, "dev (unknown)",
		func(ctx context.Context, spec definition.Catalog) (*catalog.Stack, error) {
			stack, err := loadFactoryCatalogStack(ctx, dPath, spec)
			if err != nil {
				return nil, err
			}
			for _, name := range []string{"nvke-node-sysconfig", "nvkr-packer-runtime"} {
				if component, ok := stack.Catalog.Components[name]; ok {
					component.BuildRequirements = &execution.Requirements{TimeoutSeconds: 600}
					stack.Catalog.Components[name] = component
				}
			}
			return catalog.ApplyStack(stack.Catalog)
		})
	if err != nil {
		t.Fatal(err)
	}
	if err := rejectUnsupportedLocalPlanRequirements(plan, "local"); err != nil {
		t.Fatal(err)
	}
	tool := plan.InternalTools[0]
	if _, err := admitExecutionNode(t.Context(), plan, tool.BuildTarget+"/sbom", true); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	for _, id := range []string{d.Outputs[0].Name + "/build-nvke-node-sysconfig", tool.BuildTarget + "/build-" + tool.Component} {
		node := planNode(plan, id)
		build, original, err := plan.producerInstruction(node)
		if err != nil {
			t.Fatal(err)
		}
		launch, graph, err := producerLaunch(ctx, plan, node, build.Graph, original)
		if err != nil || launch.Requirements != nil || launch.ExecutionBinding != nil {
			t.Fatalf("launch %s: %v", id, err)
		}
		if strings.HasPrefix(id, "internal/") {
			if graph == build.Graph {
				t.Fatal("tool launcher retained the original graph")
			}
			for _, n := range graph.Nodes {
				if n.ID == original.ID && (n.Requirements != nil || n.ExecutionBinding != nil) {
					t.Fatal("tool graph retained consumed execution requirements")
				}
			}
			if err := pipeline.ValidateProducedImageProducer(graph, build.BuildDigest, tool.Component); err != nil {
				t.Fatal(err)
			}
		}
		_, retained, err := plan.producerInstruction(node)
		if err != nil || retained.ExecutionBinding == nil || retained.Requirements == nil || retained.Requirements.TimeoutSeconds != 600 {
			t.Fatalf("launch mutated Plan for %s: %v", id, err)
		}
	}
}

func TestLocalTimedBuildMatchesDarwinHost(t *testing.T) {
	env, err := definition.LoadEnvironment(t.Context(), "../../../inputs/environments/local-native-mac.json")
	if err != nil {
		t.Fatal(err)
	}
	build := ir.Node{Kind: ir.KindBuild, BuilderType: ir.BuilderOCIHermetic, Platform: "linux/arm64",
		Requirements: &execution.Requirements{TimeoutSeconds: 60}}
	binding, err := matchBuildExecution(build, env)
	if err != nil || binding == nil || binding.Class.HostPlatform != execution.HostPlatformDarwinARM64 {
		t.Fatalf("expected local Darwin host for timed Linux build: %v, %v", binding, err)
	}
}

func TestProducerLaunchRejectsUnsupportedRequirementsUnderShortDeadline(t *testing.T) {
	plan := buildOnlyPlan(t, "ubuntu-24.04")
	node := plan.Graph.Nodes[bindFirstTestPlanExecution(t, plan, &execution.Requirements{TimeoutSeconds: 60})]
	build, instruction, err := plan.producerInstruction(node)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	for _, tc := range []string{"VM", "resources", "non-disk ARC", "Tekton", "hosted runners", "class limit"} {
		t.Run(tc, func(t *testing.T) {
			p, n := *plan, instruction
			switch tc {
			case "VM":
				n.BuilderType = ir.BuilderVMImage
			case "resources":
				n.Requirements = testExecutionRequirements()
			case "non-disk ARC":
				p.Environment.GitHubARC = "native-kvm-v1"
			case "Tekton":
				p.Environment.Tekton = &definition.TektonExecution{}
			case "hosted runners":
				p.Environment.GitHubRunners = map[string]string{"linux/amd64": "ubuntu-24.04"}
			case "class limit":
				n.ExecutionBinding = execution.CloneBinding(n.ExecutionBinding)
				n.ExecutionBinding.Class.MaxTimeoutSeconds = 59
			}
			_, _, err := producerLaunch(ctx, &p, node, build.Graph, n)
			assertFactoryErrorCode(t, err, e.CodeEngineCapability)
		})
	}
}
