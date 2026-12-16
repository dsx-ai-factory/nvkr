// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"context"
	"errors"
	"fmt"
	"io"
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

func TestLocalTimedBuildLimits(t *testing.T) {
	for _, tc := range []struct {
		name    string
		seconds uint64
		want    string
	}{
		{"one hour", 3600, ""},
		{"over one hour", 3601, "node"},
		{"over class limit", 60, "node"},
		{"non-local environment", 60, "node"},
		{"ordinary Plan node with requirements", 60, "node"},
		{"component without admitted node", 3601, "component"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan := buildOnlyPlan(t, "ubuntu-24.04")
			index := bindFirstTestPlanExecution(t, plan, &execution.Requirements{TimeoutSeconds: tc.seconds})
			node := plan.Graph.Nodes[index]
			build, instruction, err := plan.producerInstruction(node)
			if err != nil {
				t.Fatal(err)
			}
			// Exercise each admission boundary independently of Plan validation.
			name := instruction.ID
			switch tc.name {
			case "over class limit":
				instruction.ExecutionBinding.Class.MaxTimeoutSeconds = tc.seconds - 1
			case "non-local environment":
				plan.Environment.GitHubARC = "native-kvm-v1"
			case "ordinary Plan node with requirements":
				name = node.ID
				plan.Graph.Nodes[index].Requirements = execution.Clone(instruction.Requirements)
			case "component without admitted node":
				name = instruction.Component
				for i := range build.Graph.Nodes {
					if build.Graph.Nodes[i].ID == instruction.ID {
						build.Graph.Nodes[i].Requirements = nil
					}
				}
			}
			err = rejectUnsupportedLocalPlanRequirements(plan, "local")
			if tc.want == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			assertFactoryErrorCode(t, err, e.CodeEngineCapability)
			if !strings.Contains(err.Error(), `cannot enforce execution requirements for `+tc.want+` "`+name+`"`) {
				t.Fatal(err)
			}
			if tc.name == "non-local environment" {
				if strings.Contains(err.Error(), "timeoutSeconds") {
					t.Fatalf("non-local refusal advertised local timeout support: %v", err)
				}
			} else if !strings.Contains(err.Error(), "only buildRequirements.timeoutSeconds from 1 to 3600 seconds within the bound class limit") {
				t.Fatal(err)
			}
		})
	}
}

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
	t.Run("local utility with resource request", func(t *testing.T) {
		other := buildOnlyPlan(t, "ubuntu-24.04")
		bindFirstTestPlanExecution(t, other, &execution.Requirements{
			Resources: testExecutionRequirements().Resources, TimeoutSeconds: 60,
		})
		_, err := admitExecutionNode(t.Context(), other, utility, true)
		assertFactoryErrorCode(t, err, e.CodeEngineCapability)
	})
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
			if strings.Count(err.Error(), context.DeadlineExceeded.Error()) != 1 {
				t.Fatalf("expected the bare deadline error exactly once: %v", err)
			}
		})
	}
}

func TestLocalTimedBuildPreservesFailures(t *testing.T) {
	plan := buildOnlyPlan(t, "ubuntu-24.04")
	node := plan.Graph.Nodes[bindFirstTestPlanExecution(t, plan, &execution.Requirements{TimeoutSeconds: 60})]
	producer := e.New(e.CodeVerifyFailed, "producer failed")
	cleanup := errors.New("closing material failed")
	failure := joinFactoryCleanupError(producer, cleanup, "producer cleanup")
	for _, tc := range []struct {
		name    string
		expired bool
		joined  bool
		code    e.Code
	}{
		{"before deadline", false, false, e.CodeVerifyFailed},
		{"after deadline", true, false, e.CodeTimeout},
		{"deadline joined with failures", true, true, e.CodeTimeout},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				session := localOperationSession(plan, withLocalDefaults(LocalRunOptions{}), nil, func(_ ir.Node, opts pipeline.RunOptions) (*pipeline.ArtifactResult, error) {
					if tc.expired {
						<-opts.Ctx.Done()
					}
					if tc.joined {
						return nil, errors.Join(opts.Ctx.Err(), failure)
					}
					return nil, failure
				})
				err := session.dispatch(t.Context(), plan, node)
				assertFactoryErrorCode(t, err, tc.code)
				if errors.Is(err, context.DeadlineExceeded) != tc.expired || !errors.Is(err, producer) || !errors.Is(err, cleanup) {
					t.Fatalf("lost producer, cleanup or deadline cause: %v", err)
				}
			})
		})
	}
	t.Run("singly wrapped deadline", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var producerErr error
			session := localOperationSession(plan, withLocalDefaults(LocalRunOptions{}), nil, func(_ ir.Node, opts pipeline.RunOptions) (*pipeline.ArtifactResult, error) {
				<-opts.Ctx.Done()
				producerErr = fmt.Errorf("collecting output: %w", opts.Ctx.Err())
				return nil, producerErr
			})
			err := session.dispatch(t.Context(), plan, node)
			assertFactoryErrorCode(t, err, e.CodeTimeout)
			if !errors.Is(err, producerErr) {
				t.Fatalf("lost the original producer error: %v", err)
			}
			if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "collecting output") {
				t.Fatalf("lost deadline cause or producer diagnostic: %v", err)
			}
		})
	})
}

func TestLocalTimedBuildSuccessKeepsResultContract(t *testing.T) {
	t.Chdir(t.TempDir())
	plan := buildOnlyPlan(t, "ubuntu-24.04")
	node := plan.Graph.Nodes[bindFirstTestPlanExecution(t, plan, &execution.Requirements{TimeoutSeconds: 60})]
	_, original, err := plan.producerInstruction(node)
	if err != nil {
		t.Fatal(err)
	}
	_, artifacts := planIndex(plan)
	key := node.BuildTarget + "/" + original.Component
	planned, slot := artifacts["artifact/"+key], artifacts["result/"+key]
	const payload = "timed producer output"
	session := localOperationSession(plan, withLocalDefaults(LocalRunOptions{}), nil, func(n ir.Node, opts pipeline.RunOptions) (*pipeline.ArtifactResult, error) {
		deadline, ok := opts.Ctx.Deadline()
		if !ok || time.Until(deadline) > time.Minute || n.Requirements != nil || n.ExecutionBinding != nil {
			t.Fatal("producer did not receive a bounded launch copy")
		}
		if err := writeFactoryFile(opts.Ctx, planned.Path, []byte(payload), 0o644); err != nil {
			return nil, err
		}
		digest, err := digestFactoryPath(opts.Ctx, planned.Path)
		if err != nil {
			return nil, err
		}
		return &pipeline.ArtifactResult{Component: n.Component, OutputType: n.OutputType, AbsPath: planned.Path,
			Path: n.ArtifactPath, Qualification: pipeline.ArtifactUnqualified, SHA256: digest, Size: int64(len(payload))}, nil
	})
	if err := session.dispatch(t.Context(), plan, node); err != nil {
		t.Fatal(err)
	}
	digest, err := digestFactoryPath(t.Context(), planned.Path)
	if err != nil {
		t.Fatal(err)
	}
	result, err := readProducerResult(t.Context(), slot.Path)
	if err != nil || result.Component != original.Component || result.OutputType != original.OutputType ||
		result.Path != original.ArtifactPath || result.SHA256 != digest || result.Size != int64(len(payload)) {
		t.Fatalf("planned artifact not recorded in %s: %+v, %v", slot.Path, result, err)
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
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	for _, id := range []string{d.Outputs[0].Name + "/build-nvke-node-sysconfig", tool.BuildTarget + "/build-" + tool.Component} {
		node := planNode(plan, id)
		build, original, err := plan.producerInstruction(node)
		if err != nil {
			t.Fatal(err)
		}
		if node.BuildTarget == tool.BuildTarget {
			checkTimedToolLaunch(ctx, t, plan, node, build, original, "image")
			continue
		}
		launch, _, err := producerLaunch(ctx, plan, node, build.Graph, original)
		if err != nil || launch.Requirements != nil || launch.ExecutionBinding != nil {
			t.Fatalf("launch %s: %v", id, err)
		}
		_, retained, err := plan.producerInstruction(node)
		if err != nil || retained.ExecutionBinding == nil || retained.Requirements == nil || retained.Requirements.TimeoutSeconds != 600 {
			t.Fatalf("launch mutated Plan for %s: %v", id, err)
		}
	}
}

func TestLocalTimedRuntimeLauncher(t *testing.T) {
	d, env, stack := runtimeInventoryInputs(t, "linux/amd64")
	env.GitHubRunners = nil
	env.ExecutionClasses = testExecutionClasses()
	// The launcher needs the producing component, not the tool name.
	const toolName = "runtime-tool"
	d.InternalTools[0].Name = toolName
	for _, name := range []string{"recipe", "consumer"} {
		consumer := stack.Catalog.Components[name]
		consumer.ToolchainTool = toolName
		stack.Catalog.Components[name] = consumer
	}
	producer := stack.Catalog.Components["runtime"]
	producer.BuildRequirements = &execution.Requirements{TimeoutSeconds: 600}
	stack.Catalog.Components["runtime"] = producer
	stack, err := catalog.ApplyStack(stack.Catalog)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := Compile(t.Context(), d, env, stack, "test")
	if err != nil {
		t.Fatal(err)
	}
	if err := rejectUnsupportedLocalPlanRequirements(plan, "local"); err != nil {
		t.Fatal(err)
	}
	_, recipe, err := plan.producerInstruction(planNode(plan, "inventory/build-recipe"))
	if err != nil {
		t.Fatal(err)
	}
	node := planNode(plan, "internal/"+toolName+"/build-runtime")
	build, original, err := plan.producerInstruction(node)
	if err != nil {
		t.Fatal(err)
	}
	if use := recipe.ToolchainProducer; use == nil || use.Name != toolName ||
		use.Component != original.Component || use.BuildDigest != build.BuildDigest || plan.usesProducedImage(use.Name) {
		t.Fatalf("recipe must consume the selected runtime, not a disk image: %+v", use)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	checkTimedToolLaunch(ctx, t, plan, node, build, original, "runtime")
}

func TestLocalTimedExecutableLauncher(t *testing.T) {
	plan := buildOnlyPlan(t, "ubuntu-24.04")
	node := plan.Graph.Nodes[bindFirstTestPlanExecution(t, plan, &execution.Requirements{TimeoutSeconds: 60})]
	build, instruction, err := plan.producerInstruction(node)
	if err != nil {
		t.Fatal(err)
	}
	// Exercise only the launcher with a real regular-file graph. No current
	// consumer selects an internal executable in a complete local Run.
	tool := InternalToolPlan{BuildTarget: node.BuildTarget, Format: definition.OutputExecutable,
		BuildDigest: build.BuildDigest, Component: instruction.Component}
	plan.InternalTools = []InternalToolPlan{tool}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	_, launchGraph, err := producerLaunch(ctx, plan, node, build.Graph, instruction)
	if err != nil {
		t.Fatal(err)
	}
	stop := errors.New("stop before tool production")
	access := producerRuntimeAccess{
		produceExecutable: func(g *ir.Graph, digest, component string, opts pipeline.RunOptions) (*pipeline.ArtifactResult, *pipeline.ProducedExecutable, error) {
			if g != launchGraph || g == build.Graph || digest != build.BuildDigest ||
				component != instruction.Component || opts.Ctx != ctx {
				t.Fatal("executable launcher lost the bounded launch graph or its identity")
			}
			for _, n := range g.Nodes {
				if n.ID == instruction.ID && (n.Requirements != nil || n.ExecutionBinding != nil) {
					t.Fatal("executable launcher received unconsumed requirements")
				}
			}
			if err := pipeline.ValidateProducedExecutableProducer(g, digest, component); err != nil {
				t.Fatal(err)
			}
			return nil, nil, stop
		},
	}
	_, _, _, _, err = access.launchTool(tool, false, launchGraph, pipeline.RunOptions{Ctx: ctx})
	if !errors.Is(err, stop) {
		t.Fatalf("timed tool did not reach its launcher: %v", err)
	}
}

func checkTimedToolLaunch(ctx context.Context, t *testing.T, plan *Plan, node Node, build BuildPlan, original ir.Node, want string) {
	t.Helper()
	if original.ExecutionBinding == nil || original.Requirements == nil || original.Requirements.TimeoutSeconds != 600 {
		t.Fatalf("%s producer must have a bound 600-second timeout", want)
	}
	before, err := plan.Digest()
	if err != nil {
		t.Fatal(err)
	}
	if plan.identityDigest != "" && plan.identityDigest != before {
		t.Fatal("timed tool launch fixture requires an unrelocated Plan")
	}
	owner := &LocalRunResult{PlanDigest: before}
	stop := e.New(e.CodeEngineCapability, "stop before BuildKit")
	admitted := false
	check := func(kind string, graph *ir.Graph, buildDigest, component string, opts pipeline.RunOptions) {
		t.Helper()
		if kind != want {
			t.Fatalf("selected %s launcher, want %s", kind, want)
		}
		if !admitted || opts.Ctx != ctx || graph == build.Graph || component != original.Component || buildDigest != build.BuildDigest {
			t.Fatal("tool launcher lost the bounded launch graph or its identity")
		}
		if deadline, ok := opts.Ctx.Deadline(); !ok || time.Until(deadline) > time.Minute || opts.Ctx.Err() != nil {
			t.Fatal("tool launcher lost the earlier one-minute caller deadline")
		}
		for _, n := range graph.Nodes {
			if n.ID == original.ID && (n.Requirements != nil || n.ExecutionBinding != nil) {
				t.Fatal("tool graph retained consumed execution requirements")
			}
		}
	}
	access := producerRuntimeAccess{
		admitNested: func(c context.Context, p *Plan, b BuildPlan, n ir.Node, runtime string, images pipeline.ImageAccess) (*pipeline.NestedBuildAdmission, error) {
			if c != ctx || n.ID != original.ID || n.Requirements != nil || n.ExecutionBinding != nil {
				t.Fatal("nested admission lost the bounded launch instruction")
			}
			admitted = true
			return admitProducerNestedBuild(c, p, b, n, runtime, images)
		},
		produceImage: func(graph *ir.Graph, buildDigest, component string, opts pipeline.RunOptions) (*pipeline.ArtifactResult, *pipeline.ProducedImage, error) {
			check("image", graph, buildDigest, component, opts)
			if err := pipeline.ValidateProducedImageProducer(graph, buildDigest, component); err != nil {
				t.Fatal(err)
			}
			return nil, nil, stop
		},
		produceRuntime: func(graph *ir.Graph, buildDigest, component string, opts pipeline.RunOptions) (*pipeline.ArtifactResult, *pipeline.ProducedRuntime, error) {
			check("runtime", graph, buildDigest, component, opts)
			if err := pipeline.ValidateProducedRuntimeProducer(graph, buildDigest, component); err != nil {
				t.Fatal(err)
			}
			return nil, nil, stop
		},
	}
	err = executeProducerWithRuntime(ctx, plan, node, "docker", 1, io.Discard, io.Discard, nil, owner, access)
	if !errors.Is(err, stop) {
		t.Fatalf("timed tool failed before %s launch: %v", want, err)
	}
	after, err := plan.Digest()
	if err != nil {
		t.Fatalf("%s launch left an invalid Plan: %v", want, err)
	}
	if after != before {
		t.Fatalf("%s launch changed the Plan: before=%s after=%s", want, before, after)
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
