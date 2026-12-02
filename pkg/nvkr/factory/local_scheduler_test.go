// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	authored "github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
)

func TestFailedLocalDependency(t *testing.T) {
	artifacts := []Artifact{{ID: "a", Producer: "z"}, {ID: "b", Producer: "z"}, {ID: "c", Producer: "a"}}
	producers := artifactProducers(artifacts)
	if len(producers) != len(artifacts) {
		t.Fatalf("index contains %d entries, want %d", len(producers), len(artifacts))
	}
	for _, artifact := range artifacts {
		if got, ok := producers[artifact.ID]; !ok || got != artifact.Producer {
			t.Fatalf("index[%q] = %q, present %v; want %q", artifact.ID, got, ok, artifact.Producer)
		}
	}
	for _, tc := range []struct {
		name   string
		inputs []string
		status map[string]string
		want   string
	}{
		{"root", nil, nil, ""},
		{"first unmet in input order", []string{"a", "c"}, nil, "z"},
		{"second unmet", []string{"a", "b", "c"}, map[string]string{"z": "ok"}, "a"},
		{"distinct sibling outputs", []string{"a", "b", "c"}, map[string]string{"z": "cached", "a": "ok"}, ""},
		{"both cached", []string{"a", "c"}, map[string]string{"z": "cached", "a": "cached"}, ""},
		{"empty", []string{"a"}, map[string]string{"z": ""}, "z"},
		{"failed", []string{"a"}, map[string]string{"z": "failed"}, "z"},
		{"canceled", []string{"a"}, map[string]string{"z": "canceled"}, "z"},
		{"skipped", []string{"a"}, map[string]string{"z": "skipped"}, "z"},
		{"dry-run", []string{"a"}, map[string]string{"z": "dry-run"}, "z"},
		{"unknown", []string{"a"}, map[string]string{"z": "other"}, "z"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := failedLocalDependency(producers, Node{Inputs: tc.inputs}, tc.status); got != tc.want {
				t.Fatalf("dependency = %q, want %q", got, tc.want)
			}
		})
	}
	if allocs := testing.AllocsPerRun(100, func() {
		_ = failedLocalDependency(producers, Node{Inputs: []string{"a", "b", "c"}}, map[string]string{"z": "ok", "a": "ok"})
	}); allocs != 0 {
		t.Fatalf("probe allocated %g times", allocs)
	}
}

func TestLocalSchedulerJoinsBlockedTeardown(t *testing.T) {
	t.Chdir(t.TempDir())
	base, err := catalog.LoadContext(t.Context(), testCatalogProvider(t))
	if err != nil {
		t.Fatal(err)
	}
	stack, err := catalog.ApplyStack(base)
	if err != nil {
		t.Fatal(err)
	}
	definition, environment := fixtureInputs("join-control", "first", "")
	definition.Outputs[0].Components = []string{"kubectl"}
	sibling := definition.Outputs[0]
	sibling.Name = "second"
	definition.Outputs = append(definition.Outputs, sibling)
	plan, err := Compile(t.Context(), definition, environment, stack, "test")
	if err != nil {
		t.Fatal(err)
	}
	var roots []string
	for _, node := range plan.Graph.Nodes {
		if node.Kind == NodeFetch {
			roots = append(roots, node.ID)
		}
	}
	if len(roots) != 2 {
		t.Fatalf("expected two fetches: %v", roots)
	}
	slices.Sort(roots)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	started, canceled, release := make(chan string, 2), make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	defer unblock()
	var exited atomic.Int32
	cause := e.New(e.CodeVerifyFailed, "initiating failure")
	deps := localRunDeps{
		prepareRunner: func(context.Context, *Plan, LocalRunOptions, []string) (map[string]string, error) { return nil, nil },
	}
	// Separate trigger and teardown gates keep the sibling in cleanup after cancellation.
	trigger := make(chan struct{})
	deps.executeNode = func(ctx context.Context, _ *Plan, node Node, _ LocalRunOptions, _ map[string]string) error {
		if node.Kind != NodeFetch {
			t.Errorf("unexpected later operation %s", node.ID)
			return errors.New("later operation")
		}
		defer exited.Add(1)
		started <- node.ID
		if node.ID == roots[1] {
			select {
			case <-trigger:
				return cause
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		<-ctx.Done()
		close(canceled)
		<-release
		return e.Wrap(e.CodeVerifyFailed, ctx.Err(), "sibling canceled")
	}
	type outcome struct {
		result *LocalRunResult
		err    error
		exited int32
	}
	done := make(chan outcome, 1)
	go func() {
		result, err := runLocal(ctx, plan, withLocalDefaults(LocalRunOptions{Workspace: ".nvkr/join", Jobs: 2}), deps)
		done <- outcome{result, err, exited.Load()}
	}()
	defer func() { cancel(); unblock(); <-done }()
	for range 2 {
		select {
		case <-started:
		case got := <-done:
			done <- got // deferred join observes the already received result
			t.Fatalf("scheduler returned before workers started: result=%v err=%v", got.result, got.err)
		case <-ctx.Done():
			t.Fatal("workers did not start")
		}
	}
	close(trigger)
	select {
	case <-canceled:
	case <-ctx.Done():
		t.Fatal("sibling did not observe cancellation")
	}
	select {
	case got := <-done:
		done <- got // deferred join observes the already received result
		t.Fatalf("scheduler returned before blocked teardown was released: %+v", got)
	case <-time.After(100 * time.Millisecond):
	}
	unblock()
	got := <-done
	done <- got // deferred join observes the already received result
	if got.result != nil || got.exited != 2 || !errors.Is(got.err, cause) || !strings.Contains(got.err.Error(), roots[1]) {
		t.Fatalf("wrong outcome: %+v", got)
	}
	if _, err := os.Stat(".nvkr/join/run.json"); !os.IsNotExist(err) {
		t.Fatalf("unexpected run record: %v", err)
	}
}

func TestLocalSchedulerDeclaredDependencies(t *testing.T) {
	for _, jobs := range []int{1, 4, 100} {
		t.Run(fmt.Sprintf("jobs-%d", jobs), func(t *testing.T) {
			t.Chdir(t.TempDir())
			plan := githubTestPlan(t)
			parents := make(map[string][]string)
			for _, node := range plan.Graph.Nodes {
				t.Logf("%s inputs=%v outputs=%v", node.ID, node.Inputs, node.Outputs)
				for _, input := range node.Inputs {
					matches := 0
					for _, parent := range plan.Graph.Nodes {
						if slices.Contains(parent.Outputs, input) {
							parents[node.ID] = append(parents[node.ID], parent.ID)
							matches++
						}
					}
					if matches != 1 {
						t.Fatalf("input %q has %d declared producers", input, matches)
					}
				}
			}
			// The compiled graph has two independent chains converging at observation,
			// then branching through package and SBOM to the release package.
			for _, edge := range [][2]string{
				{"worker/terminal-observe", "worker/build-containerd"},
				{"worker/terminal-observe", "worker/build-kubelet"},
				{"package/worker", "worker/terminal-observe"},
				{"worker/sbom", "worker/terminal-observe"},
				{"package/release", "package/worker"},
				{"package/release", "worker/sbom"},
			} {
				if !slices.Contains(parents[edge[0]], edge[1]) {
					t.Fatalf("fixture missing edge %s <- %s", edge[0], edge[1])
				}
			}
			if count := slices.IndexFunc(plan.Graph.Nodes, func(node Node) bool {
				return node.ID == "worker/terminal-observe" && slices.Contains(node.Inputs, "artifact/worker/containerd") && slices.Contains(node.Inputs, "result/worker/containerd")
			}); count < 0 {
				t.Fatal("fixture lacks distinct sibling outputs from build-containerd")
			}
			digest, err := plan.Digest()
			if err != nil {
				t.Fatal(err)
			}
			var mu sync.Mutex
			finished, calls := map[string]bool{}, map[string]int{}
			batches := map[<-chan struct{}]int{}
			nodeBatch := map[string]int{}
			parentStarted, releaseParent := make(chan struct{}), make(chan struct{})
			var parentStartedOnce sync.Once
			deps := localRunDeps{
				prepareRunner: func(context.Context, *Plan, LocalRunOptions, []string) (map[string]string, error) { return nil, nil },
				executeNode: func(ctx context.Context, _ *Plan, node Node, _ LocalRunOptions, _ map[string]string) error {
					mu.Lock()
					batch, ok := batches[ctx.Done()]
					if !ok {
						batch = len(batches) + 1
						batches[ctx.Done()] = batch
					}
					nodeBatch[node.ID] = batch
					for _, parent := range parents[node.ID] {
						if !finished[parent] {
							t.Errorf("%s started before declared producer %s completed", node.ID, parent)
						}
					}
					calls[node.ID]++
					mu.Unlock()
					if node.ID == "worker/terminal-observe" {
						parentStartedOnce.Do(func() { close(parentStarted) })
						select {
						case <-releaseParent:
						case <-ctx.Done():
							return ctx.Err()
						}
					}
					mu.Lock()
					finished[node.ID] = true
					mu.Unlock()
					return nil
				},
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			type outcome struct {
				result *LocalRunResult
				err    error
			}
			done := make(chan outcome, 1)
			go func() {
				result, err := runLocal(ctx, plan, withLocalDefaults(LocalRunOptions{Workspace: ".nvkr/declared", Jobs: jobs}), deps)
				done <- outcome{result, err}
			}()
			select {
			case <-parentStarted:
				close(releaseParent)
			case got := <-done:
				t.Fatalf("scheduler returned before terminal observation started: result=%v err=%v", got.result, got.err)
			case <-ctx.Done():
				<-done
				t.Fatal("terminal observation did not start")
			}
			got := <-done
			result, err := got.result, got.err
			if err != nil {
				t.Fatal(err)
			}
			defer result.Close()
			if result.PlanDigest != digest || len(result.Nodes) != len(plan.Graph.Nodes) {
				t.Fatalf("wrong result digest or count: %+v", result)
			}
			expected := make(map[string]string, len(plan.Graph.Nodes))
			for _, node := range plan.Graph.Nodes {
				expected[node.ID] = node.Kind
			}
			// Remote kinds are listed here rather than taken from requiresPublication,
			// so the expectation does not depend on the predicate under test.
			remote := map[string]bool{NodePublish: true, NodeSign: true, NodeVerifyPublication: true, NodeAttestEvidence: true}
			skipped := 0
			for i, resultNode := range result.Nodes {
				if kind, ok := expected[resultNode.ID]; !ok || kind != resultNode.Kind {
					t.Errorf("unexpected result: %+v", resultNode)
				}
				delete(expected, resultNode.ID)
				if i > 0 && result.Nodes[i-1].ID >= resultNode.ID {
					t.Fatalf("result not sorted: %+v", result.Nodes)
				}
				if remote[resultNode.Kind] {
					skipped++
					if resultNode.Status != "skipped" || calls[resultNode.ID] != 0 {
						t.Errorf("publication called: %+v", resultNode)
					}
				} else if resultNode.Status != "ok" || calls[resultNode.ID] != 1 {
					t.Errorf("wrong operation result/calls: %+v calls=%d", resultNode, calls[resultNode.ID])
				}
			}
			if len(expected) != 0 {
				t.Errorf("missing results: %v", expected)
			}
			if skipped == 0 {
				t.Error("fixture has no publication operations to skip")
			}
			raw, err := os.ReadFile(".nvkr/declared/run.json")
			if err != nil {
				t.Fatal(err)
			}
			var persisted LocalRunResult
			if err := json.Unmarshal(raw, &persisted); err != nil {
				t.Fatal(err)
			}
			if persisted.PlanDigest != result.PlanDigest || !slices.Equal(persisted.Nodes, result.Nodes) {
				t.Fatal("persisted Run differs from returned results")
			}
			for child, inputs := range parents {
				if nodeBatch[child] == 0 {
					continue
				} // Publication was skipped.
				for _, parent := range inputs {
					if nodeBatch[parent] == 0 || nodeBatch[parent] >= nodeBatch[child] {
						t.Errorf("%s batch %d did not follow producer %s batch %d", child, nodeBatch[child], parent, nodeBatch[parent])
					}
				}
			}
		})
	}
}

func TestRunLocalRejectsInvalidGraphBeforeWork(t *testing.T) {
	for _, tc := range []struct {
		name, message string
		edit          func(*testing.T, *ArtifactGraph)
	}{
		{"duplicate node", "repeated", func(_ *testing.T, g *ArtifactGraph) { g.Nodes[1].ID = g.Nodes[0].ID }},
		{"duplicate artifact", "is invalid or repeated", func(_ *testing.T, g *ArtifactGraph) {
			duplicate := g.Artifacts[0]
			duplicate.Producer = g.Nodes[len(g.Nodes)-1].ID
			g.Artifacts = append(g.Artifacts[:1], append([]Artifact{duplicate}, g.Artifacts[1:]...)...)
		}},
		{"empty producer", "invalid or repeated", func(_ *testing.T, g *ArtifactGraph) { g.Artifacts[0].Producer = "" }},
		{"unknown producer", "unknown producer", func(_ *testing.T, g *ArtifactGraph) { g.Artifacts[0].Producer = "missing/producer" }},
		{"duplicate output", "repeats an input or output", func(_ *testing.T, g *ArtifactGraph) {
			g.Nodes[0].Outputs = append(g.Nodes[0].Outputs, g.Nodes[0].Outputs[0])
			slices.Sort(g.Nodes[0].Outputs)
		}},
		{"duplicate input", "repeats an input or output", func(_ *testing.T, g *ArtifactGraph) {
			for i := range g.Nodes {
				if len(g.Nodes[i].Inputs) > 0 {
					g.Nodes[i].Inputs = append(g.Nodes[i].Inputs, g.Nodes[i].Inputs[0])
					slices.Sort(g.Nodes[i].Inputs)
					return
				}
			}
		}},
		{"unknown input", "unknown artifact", func(_ *testing.T, g *ArtifactGraph) {
			g.Nodes[0].Inputs = append(g.Nodes[0].Inputs, "zz-missing")
			slices.Sort(g.Nodes[0].Inputs)
		}},
		{"self input", "own output", func(_ *testing.T, g *ArtifactGraph) {
			g.Nodes[0].Inputs = append(g.Nodes[0].Inputs, g.Nodes[0].Outputs[0])
			slices.Sort(g.Nodes[0].Inputs)
		}},
		{"wrong producer binding", "invalid producer binding", func(_ *testing.T, g *ArtifactGraph) {
			for i := range g.Artifacts {
				for _, node := range g.Nodes {
					if node.ID != g.Artifacts[i].Producer && node.BuildTarget == g.Artifacts[i].BuildTarget {
						g.Artifacts[i].Producer = node.ID
						return
					}
				}
			}
		}},
		{"cycle with ready sibling", "dataflow cycle", func(t *testing.T, g *ArtifactGraph) { addTestCycle(t, g, false) }},
		{"missing input precedes cycle", "unknown artifact", func(t *testing.T, g *ArtifactGraph) { addTestCycle(t, g, true) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			plan := githubTestPlan(t)
			tc.edit(t, &plan.Graph)
			var calls atomic.Int32
			deps := localRunDeps{
				prepareRunner: func(context.Context, *Plan, LocalRunOptions, []string) (map[string]string, error) {
					calls.Add(1)
					return nil, nil
				},
				executeNode: func(context.Context, *Plan, Node, LocalRunOptions, map[string]string) error { calls.Add(1); return nil },
			}
			result, err := runLocal(t.Context(), plan, withLocalDefaults(LocalRunOptions{Workspace: ".nvkr/invalid", Jobs: 2}), deps)
			assertFactoryErrorCode(t, err, e.CodeInvalidCatalog)
			if got := calls.Load(); !strings.Contains(err.Error(), tc.message) || result != nil || got != 0 {
				t.Fatalf("result=%v calls=%d error=%v, want %q", result, got, err, tc.message)
			}
			if _, err := os.Lstat(".nvkr/invalid"); !os.IsNotExist(err) {
				t.Fatalf("workspace exists or cannot be checked: %v", err)
			}
		})
	}
}

func addTestCycle(t *testing.T, g *ArtifactGraph, missing bool) {
	t.Helper()
	roots := 0
	for _, node := range g.Nodes {
		if len(node.Inputs) == 0 {
			roots++
		}
	}
	if roots < 2 {
		t.Fatal("cycle fixture lacks an independent ready root")
	}
	for i := range g.Nodes {
		root := &g.Nodes[i]
		if len(root.Inputs) != 0 {
			continue
		}
		for _, child := range g.Nodes {
			for _, input := range child.Inputs {
				if slices.Contains(root.Outputs, input) {
					root.Inputs = append(root.Inputs, child.Outputs[0])
					if missing {
						root.Inputs = append(root.Inputs, "zz-missing")
					}
					slices.Sort(root.Inputs)
					return
				}
			}
		}
	}
	t.Fatal("fixture has no root-to-child edge")
}

func TestLocalSchedulerCachedToolUnlocksDependent(t *testing.T) {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("fixture targets linux/amd64 and requires Linux held executables")
	}
	t.Chdir(t.TempDir())
	raw := []byte("fixture executable")
	digest := pipeline.FileDigest(raw)
	definition, environment, stack := pinnedToolFactoryInputs(t, func(cat *catalog.Catalog, _ *authored.Definition) {
		component := cat.Components["recipe"]
		pin := *component.ToolExecutable
		pin.ExecutableDigest = digest
		component.ToolExecutable = &pin
		cat.Components["recipe"] = component
	})
	plan, err := Compile(t.Context(), definition, environment, stack, "test")
	if err != nil {
		t.Fatal(err)
	}
	var tool Node
	var toolArtifact Artifact
	var dependent string
	for _, node := range plan.Graph.Nodes {
		if node.ID == "tool/aicr" {
			tool = node
		}
		if slices.Contains(node.Inputs, "tool/aicr") {
			dependent = node.ID
		}
	}
	for _, artifact := range plan.Graph.Artifacts {
		if artifact.ID == "tool/aicr" {
			toolArtifact = artifact
		}
	}
	if tool.Kind != NodeAcquire || tool.IRNode != "" || len(tool.Outputs) != 1 || tool.ExecutableDigest != digest || dependent == "" || toolArtifact.Producer != tool.ID {
		t.Fatalf("unexpected cache fixture: tool=%+v artifact=%+v dependent=%q", tool, toolArtifact, dependent)
	}
	for run := 0; run < 2; run++ {
		calls := map[string]int{}
		deps := localRunDeps{
			prepareRunner: func(context.Context, *Plan, LocalRunOptions, []string) (map[string]string, error) { return nil, nil },
			executeNode: func(_ context.Context, _ *Plan, node Node, options LocalRunOptions, _ map[string]string) error {
				calls[node.ID]++
				if node.ID != tool.ID {
					return nil
				}
				path, err := relocatedFactoryPath(toolArtifact.Path, options.Workspace)
				if err != nil {
					return err
				}
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					return err
				}
				return os.WriteFile(path, raw, 0o555)
			},
		}
		result, err := runLocal(t.Context(), plan, withLocalDefaults(LocalRunOptions{Workspace: ".nvkr/cache-test", Jobs: 1}), deps)
		if err != nil {
			t.Fatalf("run %d: %v", run, err)
		}
		want := "ok"
		if run == 1 {
			want = "cached"
		}
		toolResults := 0
		for _, node := range result.Nodes {
			if node.ID != tool.ID {
				continue
			}
			toolResults++
			if node.Status != want {
				t.Errorf("run %d tool status %q, want %q", run, node.Status, want)
			}
		}
		if toolResults != 1 {
			t.Errorf("run %d recorded %d results for tool %s, want 1", run, toolResults, tool.ID)
		}
		if calls[tool.ID] != 1-run || calls[dependent] != 1 {
			t.Errorf("run %d calls: %v", run, calls)
		}
		if err := result.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
