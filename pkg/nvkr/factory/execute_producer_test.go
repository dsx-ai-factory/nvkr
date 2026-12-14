// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
)

func TestLocalVendoringFetchDeadline(t *testing.T) {
	for _, arch := range []string{"amd64", "arm64"} {
		t.Run(arch, func(t *testing.T) {
			plan := localNVKEOSPlan(t, "inputs/definitions/diagnostics/os-"+arch+".yaml", arch)
			var selected Node
			for _, node := range plan.Graph.Nodes {
				if node.Kind != NodeFetch {
					continue
				}
				_, instruction, err := plan.producerInstruction(node)
				if err != nil {
					t.Fatal(err)
				}
				if len(instruction.VendorCmd) != 0 && instruction.ProducedToolchain == nil {
					selected = node
					break
				}
			}
			if selected.ID == "" {
				t.Fatal("maintained OS Plan has no pinned-image vendoring fetch")
			}
			for _, tc := range []struct {
				name   string
				parent time.Duration
				reject bool
			}{
				{name: "unbounded caller"},
				{name: "earlier caller", parent: time.Minute},
				{name: "later caller", parent: 2 * time.Hour},
				{name: "vendor rejection", reject: true},
			} {
				t.Run(tc.name, func(t *testing.T) {
					ctx := context.WithoutCancel(t.Context()) // Test runner deadlines must not hide the regression.
					if tc.parent != 0 {
						var cancel context.CancelFunc
						ctx, cancel = context.WithTimeout(ctx, tc.parent)
						defer cancel()
					}
					started := time.Now()
					budget := time.Duration(githubNodeTimeoutMinutes(selected)) * time.Minute
					called := false
					var observed context.Context
					session := localOperationSession(plan, withLocalDefaults(LocalRunOptions{}), nil,
						func(instruction ir.Node, options pipeline.RunOptions) (*pipeline.ArtifactResult, error) {
							called, observed = true, options.Ctx
							if instruction.Kind != ir.KindFetch || len(instruction.VendorCmd) == 0 || !options.Launch {
								t.Fatal("local execution lost launched vendoring fetch")
							}
							deadline, ok := observed.Deadline()
							if !ok {
								t.Fatal("local vendoring fetch has no deadline")
							}
							if parent, ok := ctx.Deadline(); ok && tc.parent < budget {
								if !deadline.Equal(parent) {
									t.Fatalf("caller deadline changed: got %v want %v", deadline, parent)
								}
							} else if deadline.Before(started.Add(budget)) || deadline.After(time.Now().Add(budget)) {
								t.Fatalf("fetch deadline %v does not use hosted budget %v", deadline, budget)
							}
							if tc.reject {
								return nil, e.New(e.CodeEngineCapability, "vendor admission rejected")
							}
							return nil, nil
						})
					err := session.execute(ctx, selected)
					if tc.reject {
						assertFactoryErrorCode(t, err, e.CodeEngineCapability)
					} else if err != nil {
						t.Fatal(err)
					}
					if !called {
						t.Fatal("local producer was not called")
					}
					if observed.Err() != context.Canceled {
						t.Fatal("fetch context was not canceled after producer return")
					}
				})
			}
		})
	}
}

func TestProducerExecutionBindsInstructionWorkspaceAndResult(t *testing.T) {
	for _, tc := range []struct {
		name, runtime string
		mutate        func(*pipeline.ArtifactResult) *pipeline.ArtifactResult
		code          e.Code
	}{
		{name: "docker", runtime: "docker"},
		{name: "podman", runtime: "podman"},
		{name: "missing", runtime: "docker", mutate: func(*pipeline.ArtifactResult) *pipeline.ArtifactResult { return nil }, code: e.CodeVerifyFailed},
		{name: "wrong component", runtime: "docker", mutate: func(r *pipeline.ArtifactResult) *pipeline.ArtifactResult { r.Component = "sibling"; return r }, code: e.CodeVerifyFailed},
		{name: "wrong format", runtime: "docker", mutate: func(r *pipeline.ArtifactResult) *pipeline.ArtifactResult { r.OutputType = "other"; return r }, code: e.CodeVerifyFailed},
		{name: "wrong path", runtime: "docker", mutate: func(r *pipeline.ArtifactResult) *pipeline.ArtifactResult { r.AbsPath = ".nvkr/other"; return r }, code: e.CodePipelineDrift},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			plan, err := relocateFactoryPlan(githubTestPlan(t), ".nvkr/alternate")
			if err != nil {
				t.Fatal(err)
			}
			var selected Node
			for _, node := range plan.Graph.Nodes {
				if node.Kind == NodeBuild {
					selected = node
					break
				}
			}
			_, instruction, err := plan.producerInstruction(selected)
			if err != nil {
				t.Fatal(err)
			}
			_, artifacts := planIndex(plan)
			planned := artifacts["artifact/"+selected.BuildTarget+"/"+instruction.Component]
			resultPath := artifacts["result/"+selected.BuildTarget+"/"+instruction.Component].Path
			called := false
			run := func(node ir.Node, options pipeline.RunOptions) (*pipeline.ArtifactResult, error) {
				called = true
				if node.ID != instruction.ID || node.Toolchain != instruction.Toolchain || node.Network != instruction.Network ||
					!options.Launch || options.Runtime != tc.runtime || options.Jobs != 3 || filepath.ToSlash(options.SourceRoot) != ".nvkr/alternate/worker/src" {
					t.Errorf("producer execution lost exact instruction or options: %+v %+v", node, options)
				}
				r := &pipeline.ArtifactResult{Component: node.Component, OutputType: node.OutputType, AbsPath: planned.Path,
					Qualification: pipeline.ArtifactUnqualified, SHA256: "sha256:" + strings.Repeat("a", 64)}
				if tc.mutate != nil {
					r = tc.mutate(r)
				}
				return r, nil
			}
			err = executeProducer(context.Background(), plan, selected, tc.runtime, 3, io.Discard, io.Discard, run, nil)
			if !called {
				t.Fatal("producer was not invoked")
			}
			if tc.code != "" {
				assertFactoryErrorCode(t, err, tc.code)
				if _, err := os.Stat(resultPath); !os.IsNotExist(err) {
					t.Fatalf("rejected result was persisted: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			raw, err := os.ReadFile(resultPath)
			if err != nil {
				t.Fatal(err)
			}
			var got pipeline.ArtifactResult
			if err := canonical.UnmarshalExact(raw, &got); err != nil {
				t.Fatal(err)
			}
			if got.Component != instruction.Component {
				t.Fatal("wrong result slot")
			}
		})
	}
}
