// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"context"
	"fmt"
	"io"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
)

var (
	benchmarkProducerSink   map[string]string
	benchmarkDependencySink string
)

// benchmarkCatalogStack loads the layered test catalog shared by the benchmarks.
func benchmarkCatalogStack(b *testing.B) *catalog.Stack {
	b.Helper()
	_, source, _, ok := runtime.Caller(0)
	if !ok {
		b.Fatal("locate test catalog")
	}
	provider := catalog.Dir(filepath.Join(filepath.Dir(source), "..", "..", "..", "testdata", "catalogs", "kubernetes-layered")).(catalog.ContextDataProvider)
	base, err := catalog.LoadContext(b.Context(), provider)
	if err != nil {
		b.Fatal(err)
	}
	stack, err := catalog.ApplyStack(base)
	if err != nil {
		b.Fatal(err)
	}
	return stack
}

// benchmarkLayeredPlan compiles outputs copies of the worker output; components
// overrides the first output's component list when non-empty.
func benchmarkLayeredPlan(b *testing.B, outputs int, components []string) *Plan {
	b.Helper()
	definition, environment := fixtureInputs("shape-benchmark", "worker", "")
	if len(components) > 0 {
		definition.Outputs[0].Components = components
	}
	for i := 1; i < outputs; i++ {
		output := definition.Outputs[0]
		output.Name = fmt.Sprintf("worker-%03d", i)
		definition.Outputs = append(definition.Outputs, output)
	}
	plan, err := Compile(b.Context(), definition, environment, benchmarkCatalogStack(b), "test")
	if err != nil {
		b.Fatal(err)
	}
	return plan
}

// benchmarkMaterialPlan compiles count components joined by authored material
// edges: a chain, or a shared parent when shared is set.
func benchmarkMaterialPlan(b *testing.B, count int, shared bool) *Plan {
	b.Helper()
	component := catalog.Component{Platforms: []string{"linux/amd64"}, FromSource: true, BuilderType: catalog.BuilderOCIHermetic, OutputType: "tarball", Repo: "https://example.test/source", Tag: "v1.0.0", Commit: strings.Repeat("a", 40), TreeHash: strings.Repeat("b", 40), SourceDate: 1, ToolchainImage: "example.test/toolchains/go@sha256:" + strings.Repeat("c", 64), BuildCommand: []string{"sh", "build.sh"}, WriteDir: "out", ArtifactPath: "out/result.tar.gz"}
	cat := &catalog.Catalog{Components: map[string]catalog.Component{}}
	definition, environment := fixtureInputs("material-shape", "worker", "")
	definition.Outputs[0].Components = nil
	for i := range count {
		name := fmt.Sprintf("component-%04d", i)
		built := component
		if i > 0 {
			parent := 0
			if !shared {
				parent = i - 1
			}
			built.Materials = map[string]string{"input": fmt.Sprintf("component-%04d", parent)}
		}
		cat.Components[name] = built
		definition.Outputs[0].Components = append(definition.Outputs[0].Components, name)
	}
	stack, err := catalog.ApplyStack(cat)
	if err != nil {
		b.Fatal(err)
	}
	plan, err := Compile(b.Context(), definition, environment, stack, "test")
	if err != nil {
		b.Fatal(err)
	}
	return plan
}

// requireBenchmarkShape fails setup unless the plan has the structure its name claims.
func requireBenchmarkShape(b *testing.B, name string, plan *Plan, count int, material, shared bool) {
	b.Helper()
	producer := artifactProducers(plan.Graph.Artifacts)
	if material {
		nodes := make(map[string]Node, len(plan.Graph.Nodes))
		for _, node := range plan.Graph.Nodes {
			nodes[node.ID] = node
		}
		for i := 1; i < count; i++ {
			parent := 0
			if !shared {
				parent = i - 1
			}
			artifact := fmt.Sprintf("artifact/worker/component-%04d", parent)
			child := fmt.Sprintf("worker/build-component-%04d", i)
			if !slices.Contains(nodes[child].Inputs, artifact) {
				b.Fatalf("%s missing authored material edge %s <- %s", name, child, artifact)
			}
		}
	}
	depth := map[string]int{}
	children := map[string]map[string]bool{}
	sibling := false
	roots, maxDepth, maxChildren := 0, 0, 0
	for _, node := range topologicalFactoryNodes(plan.Graph) {
		if len(node.Inputs) == 0 {
			roots++
		}
		nodeDepth := 1
		seen := map[string]bool{}
		for _, input := range node.Inputs {
			parent := producer[input]
			if seen[parent] {
				sibling = true
			}
			seen[parent] = true
			if children[parent] == nil {
				children[parent] = map[string]bool{}
			}
			children[parent][node.ID] = true
			nodeDepth = max(nodeDepth, depth[parent]+1)
		}
		depth[node.ID] = nodeDepth
		maxDepth = max(maxDepth, nodeDepth)
	}
	for _, set := range children {
		maxChildren = max(maxChildren, len(set))
	}
	if maxDepth < 3 || (strings.HasPrefix(name, "chain") && maxDepth < count) || (strings.HasPrefix(name, "wide") && roots < count) || (shared && (maxChildren < count-1 || !sibling)) {
		b.Fatalf("shape %s lacks required structure: roots=%d depth=%d children=%d sibling=%t", name, roots, maxDepth, maxChildren, sibling)
	}
}

func BenchmarkLocalShapeScheduling(b *testing.B) {
	for _, tc := range []struct {
		name     string
		count    int
		shared   bool
		material bool
	}{
		{"chain-small", 8, false, true},
		{"chain-large", 1024, false, true},
		{"wide-small", 16, false, false},
		{"wide-large", 256, false, false},
		{"shared-small", 8, true, true},
		{"shared-large", 1024, true, true},
	} {
		b.Run(tc.name, func(b *testing.B) {
			var plan *Plan
			if tc.material {
				plan = benchmarkMaterialPlan(b, tc.count, tc.shared)
			} else {
				plan = benchmarkLayeredPlan(b, tc.count, []string{"kubectl"})
			}
			requireBenchmarkShape(b, tc.name, plan, tc.count, tc.material, tc.shared)
			b.Run("index", func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					benchmarkProducerSink = artifactProducers(plan.Graph.Artifacts)
				}
			})
			for _, jobs := range []int{1, 4} {
				b.Run(fmt.Sprintf("jobs%d", jobs), func(b *testing.B) {
					b.Chdir(b.TempDir())
					options := withLocalDefaults(LocalRunOptions{Workspace: ".nvkr/bench", Jobs: jobs, Stdout: io.Discard, Stderr: io.Discard})
					deps := localRunDeps{
						prepareRunner: func(context.Context, *Plan, LocalRunOptions, []string) (map[string]string, error) { return nil, nil },
						executeNode:   func(context.Context, *Plan, Node, LocalRunOptions, map[string]string) error { return nil },
					}
					b.ReportAllocs()
					for b.Loop() {
						result, err := runLocal(b.Context(), plan, options, deps)
						if err != nil {
							b.Fatal(err)
						}
						if len(result.Nodes) != len(plan.Graph.Nodes) {
							b.Fatalf("scheduled %d of %d nodes", len(result.Nodes), len(plan.Graph.Nodes))
						}
						if err := result.Close(); err != nil {
							b.Fatal(err)
						}
					}
				})
			}
		})
	}
}

func BenchmarkLocalDependencyProbe(b *testing.B) {
	plan := benchmarkLayeredPlan(b, 1, nil)
	index := artifactProducers(plan.Graph.Artifacts)
	var root, selected Node
	for _, node := range plan.Graph.Nodes {
		if len(node.Inputs) == 0 && root.ID == "" {
			root = node
		}
		if len(node.Inputs) > 1 && selected.ID == "" {
			for _, input := range node.Inputs[1:] {
				if index[input] != index[node.Inputs[0]] {
					selected = node
					break
				}
			}
		}
	}
	if root.ID == "" || selected.ID == "" {
		b.Fatal("fixture lacks root or distinct-parent probe")
	}
	lastStatus, allStatus, seen := map[string]string{}, map[string]string{}, map[string]bool{}
	lastParent := ""
	for _, input := range selected.Inputs {
		parent := index[input]
		allStatus[parent] = "ok"
		if !seen[parent] {
			lastParent = parent
			seen[parent] = true
		}
	}
	for parent := range seen {
		if parent != lastParent {
			lastStatus[parent] = "ok"
		}
	}
	allStatus[lastParent] = "cached"
	for _, tc := range []struct {
		name   string
		node   Node
		status map[string]string
		want   string
	}{
		{"root", root, nil, ""},
		{"first-blocked", selected, nil, index[selected.Inputs[0]]},
		{"last-blocked", selected, lastStatus, lastParent},
		{"all-satisfied", selected, allStatus, ""},
	} {
		b.Run(tc.name, func(b *testing.B) {
			if got := failedLocalDependency(index, tc.node, tc.status); got != tc.want {
				b.Fatalf("probe=%q want %q", got, tc.want)
			}
			b.ReportAllocs()
			for b.Loop() {
				benchmarkDependencySink = failedLocalDependency(index, tc.node, tc.status)
			}
		})
	}
}
