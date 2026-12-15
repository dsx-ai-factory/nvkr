// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/execution"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
)

// Deliberately construct the shared admission boundary independently of catalog
// validation, including acquire instructions whose catalog authoring is closed.
func arcTimeoutProbe(t *testing.T, kind string, request *execution.Requirements) (*Plan, *ir.Node, *Node) {
	t.Helper()
	p := arcTestPlan(t, "linux/amd64")
	b := &p.Builds[0]
	b.Components = append(b.Components, "timeout-probe")
	b.ResolvedComponents = append(b.ResolvedComponents, catalog.NamedComponent{Name: "timeout-probe", Component: catalog.Component{
		BuilderType: ir.BuilderOCIHermetic, BuildRequirements: execution.Clone(request),
	}})
	b.Graph.Nodes = append(b.Graph.Nodes, ir.Node{ID: "timeout-probe", Component: "timeout-probe", Kind: kind,
		BuilderType: ir.BuilderOCIHermetic, Requirements: execution.Clone(request)})
	nodeKind := NodeBuild
	if kind == ir.KindPull {
		nodeKind = NodeAcquire
	}
	p.Graph.Nodes = append(p.Graph.Nodes, Node{ID: b.Name + "/timeout-probe", IRNode: "timeout-probe", BuildTarget: b.Name, Kind: nodeKind})
	return p, &b.Graph.Nodes[len(b.Graph.Nodes)-1], &p.Graph.Nodes[len(p.Graph.Nodes)-1]
}

func TestARCProducerTimeoutAdmissionAndProjection(t *testing.T) {
	for _, kind := range []string{ir.KindBuild, ir.KindPull} {
		for _, seconds := range []uint64{0, 1, 600, 3600} {
			t.Run(fmt.Sprintf("%s/%d", kind, seconds), func(t *testing.T) {
				var request *execution.Requirements
				if seconds != 0 {
					request = &execution.Requirements{TimeoutSeconds: seconds}
				}
				p, _, raw := arcTimeoutProbe(t, kind, request)
				if err := admitSharedExecutionRequirements(p, "test"); err != nil {
					t.Fatal(err)
				}
				projected, err := p.GitHubExecutionFor(*raw)
				if err != nil || !execution.Equal(projected.Requirements, request) || projected.ExecutionBinding != nil || raw.Requirements != nil {
					t.Fatalf("projection lost request or gained authority: %+v, %v", projected, err)
				}
				if seconds == 0 {
					seconds = 3600
				}
				charged, err := githubDiskProducerTimeoutSeconds(projected)
				if err != nil || charged != seconds {
					t.Fatalf("charge=%d, want %d: %v", charged, seconds, err)
				}
				stages, _, err := githubStages(p)
				if err != nil {
					t.Fatal(err)
				}
				for _, stage := range stages {
					if stage.DiskOutput == "" {
						continue
					}
					roots, found := 0, false
					for _, node := range stage.Nodes {
						if node.ExecutionBinding != nil {
							roots++
						}
						found = found || node.ID == raw.ID && execution.Equal(node.Requirements, request)
					}
					if roots != 1 || !found {
						t.Fatalf("roots=%d, projected producer=%v", roots, found)
					}
				}
			})
		}
	}
}

func TestARCProducerTimeoutRejectsEachGate(t *testing.T) {
	for _, test := range []struct {
		name string
		req  *execution.Requirements
	}{
		{"empty", &execution.Requirements{}},
		{"explicit zero", &execution.Requirements{TimeoutSeconds: 0}},
		{"over default", &execution.Requirements{TimeoutSeconds: 3601}},
		{"overflow", &execution.Requirements{TimeoutSeconds: ^uint64(0)}},
		{"host", &execution.Requirements{TimeoutSeconds: 600, AllowedHostPlatforms: []execution.HostPlatform{execution.HostPlatformLinuxAMD64}}},
		{"resources", &execution.Requirements{TimeoutSeconds: 600, Resources: &execution.ResourceRequest{CPUMillis: 1}}},
		{"capability", &execution.Requirements{TimeoutSeconds: 600, Capabilities: []execution.CapabilityRequirement{{Name: execution.CapabilityKVM, Policy: execution.CapabilityRequired}}}},
		{"empty host set", &execution.Requirements{TimeoutSeconds: 600, AllowedHostPlatforms: []execution.HostPlatform{}}},
		{"empty capability set", &execution.Requirements{TimeoutSeconds: 600, Capabilities: []execution.CapabilityRequirement{}}},
	} {
		for _, gate := range []string{"component", "instruction"} {
			t.Run(test.name+"/"+gate, func(t *testing.T) {
				p, instruction, _ := arcTimeoutProbe(t, ir.KindBuild, &execution.Requirements{TimeoutSeconds: 600})
				if gate == "component" {
					b := &p.Builds[0]
					b.ResolvedComponents[len(b.ResolvedComponents)-1].BuildRequirements = execution.Clone(test.req)
				} else {
					instruction.Requirements = execution.Clone(test.req)
				}
				assertFactoryErrorCode(t, admitSharedExecutionRequirements(p, "test"), e.CodeEngineCapability)
			})
		}
	}
}

func TestARCProducerTimeoutRejectsPlacementAndInjection(t *testing.T) {
	for _, test := range []struct {
		name string
		edit func(*Plan, *ir.Node, *Node)
	}{
		{"mismatch", func(_ *Plan, i *ir.Node, _ *Node) { i.Requirements.TimeoutSeconds++ }},
		{"missing IR request", func(_ *Plan, i *ir.Node, _ *Node) { i.Requirements = nil }},
		{"bound non-VM", func(_ *Plan, i *ir.Node, _ *Node) { i.ExecutionBinding = &execution.Binding{} }},
		{"raw request", func(_ *Plan, _ *ir.Node, n *Node) { n.Requirements = &execution.Requirements{TimeoutSeconds: 600} }},
		{"fetch", func(_ *Plan, i *ir.Node, n *Node) { i.Kind, n.Kind = ir.KindFetch, NodeFetch }},
		{"verify", func(_ *Plan, i *ir.Node, n *Node) { i.Kind, n.Kind = ir.KindVerify, NodeVerify }},
		{"sbom", func(_ *Plan, _ *ir.Node, n *Node) { n.Kind = NodeSBOM }},
		{"package", func(_ *Plan, _ *ir.Node, n *Node) { n.Kind = NodePackage }},
		{"nonmember", func(p *Plan, _ *ir.Node, _ *Node) { p.LifecycleOutputs = nil }},
		{"not selected", func(p *Plan, _ *ir.Node, _ *Node) { p.Builds[0].Components = nil }},
		{"pinned tool", func(_ *Plan, i *ir.Node, _ *Node) { i.BuilderType = ir.BuilderPinnedTool }},
		{"non-native", func(p *Plan, _ *ir.Node, _ *Node) { p.Environment.GitHubARC = "" }},
		{"invalid ARC", func(p *Plan, _ *ir.Node, _ *Node) { p.Environment.RunsOn = "self-hosted" }},
		{"no VM", func(p *Plan, _ *ir.Node, _ *Node) {
			for j := range p.Builds[0].Graph.Nodes {
				if p.Builds[0].Graph.Nodes[j].BuilderType == ir.BuilderVMImage {
					p.Builds[0].Graph.Nodes[j].BuilderType = ir.BuilderOCIHermetic
					p.Builds[0].Graph.Nodes[j].Requirements = nil
					p.Builds[0].Graph.Nodes[j].ExecutionBinding = nil
				}
			}
			for j := range p.Builds[0].ResolvedComponents {
				if p.Builds[0].ResolvedComponents[j].BuilderType == ir.BuilderVMImage {
					p.Builds[0].ResolvedComponents[j].BuilderType = ir.BuilderOCIHermetic
					p.Builds[0].ResolvedComponents[j].BuildRequirements = nil
				}
			}
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			p, instruction, node := arcTimeoutProbe(t, ir.KindBuild, &execution.Requirements{TimeoutSeconds: 600})
			test.edit(p, instruction, node)
			assertFactoryErrorCode(t, admitSharedExecutionRequirements(p, "test"), e.CodeEngineCapability)
			// Normal helper entry must reject before transfer, producer start or
			// filesystem work, even if the separate Plan validator rejects first.
			t.Chdir(t.TempDir())
			var progress bytes.Buffer
			options := GitHubStepOptions{Stdout: &progress, Stderr: &progress}
			if err := RunGitHubDisk(t.Context(), p, "node-image", options); factoryErrorCode(err) == "" {
				t.Fatal("invalid Plan reached helper work")
			}
			if err := RestoreGitHubInputs(t.Context(), p, "disk/node-image", options); factoryErrorCode(err) == "" {
				t.Fatal("invalid Plan reached transfer work")
			}
			entries, err := os.ReadDir(".")
			if err != nil || len(entries) != 0 || progress.Len() != 0 {
				t.Fatalf("admission started transfer/producer work: entries=%d, progress=%q, error=%v", len(entries), progress.String(), err)
			}
		})
	}
}

func TestARCProducerTimeoutCompilerAndRender(t *testing.T) {
	repo, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(repo)
	const definitionPath = "inputs/definitions/nvke/disks.yaml"
	const environmentPath = "inputs/environments/github-development.yaml"
	d, err := definition.LoadDefinition(t.Context(), definitionPath)
	if err != nil {
		t.Fatal(err)
	}
	env, err := definition.LoadEnvironment(t.Context(), environmentPath)
	if err != nil {
		t.Fatal(err)
	}
	p, err := CompileDocuments(t.Context(), definitionPath, d, environmentPath, env, "dev (unknown)")
	if err != nil {
		t.Fatal(err)
	}
	p.DefinitionPath, p.EnvironmentPath = definitionPath, environmentPath
	if err := p.Validate(); err != nil {
		t.Fatal(err)
	}
	if _, err := RenderGitHub(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	stages, _, err := githubStages(p)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range stages {
		if s.DiskOutput == "" {
			continue
		}
		want := 1379
		if strings.HasSuffix(s.DiskOutput, "-amd64") {
			want = 1349
		}
		if s.diskExecutionBudget != time.Duration(want)*time.Minute || s.diskJobTimeoutMinutes != want+61 {
			t.Fatalf("timeout failed to reach disk budget: %s/%d", s.diskExecutionBudget, s.diskJobTimeoutMinutes)
		}
	}
}

func TestARCProducerTimeoutWholeOperation(t *testing.T) {
	for _, kind := range []string{NodeBuild, NodeAcquire} {
		for _, parentFirst := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/parent-first=%v", kind, parentFirst), func(t *testing.T) {
				ctx := t.Context()
				if parentFirst {
					var cancel context.CancelFunc
					ctx, cancel = context.WithTimeout(ctx, 50*time.Millisecond)
					defer cancel()
				}
				started := time.Now()
				owner := &LocalRunResult{}
				completed := false
				err := executeGitHubDiskNodes(ctx, &Plan{}, githubStage{Nodes: []Node{{ID: "bounded", Kind: kind,
					Requirements: &execution.Requirements{TimeoutSeconds: 1}}}}, owner, GitHubStepOptions{},
					func(operation context.Context, _ Node) error {
						deadline, ok := operation.Deadline()
						want := started.Add(time.Second)
						if parentFirst {
							want, _ = ctx.Deadline()
						}
						if !ok || deadline.Sub(want).Abs() > 20*time.Millisecond {
							t.Fatalf("deadline=%v, want %v", deadline, want)
						}
						// Two attempts share the same operation deadline, including
						// retry preparation. Neither gets a fresh producer allowance.
						for attempt := 0; attempt < 2; attempt++ {
							select {
							case <-operation.Done():
								return operation.Err()
							case <-time.After(600 * time.Millisecond):
							}
						}
						return nil
					}, func(context.Context) error { completed = true; return nil })
				assertFactoryErrorCode(t, err, e.CodeTimeout)
				if completed || len(owner.Nodes) != 0 {
					t.Fatal("timed out producer recorded success")
				}
			})
		}
	}
}
