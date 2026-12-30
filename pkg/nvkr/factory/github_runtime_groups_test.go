// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	authored "github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestGitHubRuntimeGroupLimit(t *testing.T) {
	base, err := catalog.LoadContext(t.Context(), testCatalogProvider(t))
	if err != nil {
		t.Fatal(err)
	}
	const platform = "linux/amd64"
	runtimeNames := []string{"chart-runtime", "provider-runtime"}
	aggregate := func(cat *catalog.Catalog, d *authored.Definition) {
		image := cat.Components["component-0"]
		image.OutputType, image.ArtifactPath = "oci-image", "out/image.tar"
		cat.Components["component-0"] = image
		d.Outputs = append(d.Outputs[1:], authored.DefinitionOutput{
			Name: "internal", Platforms: []string{platform}, Format: authored.OutputOCI, Components: []string{"component-0"},
		})
	}
	for _, tc := range []struct {
		name      string
		consumers []int // Each runtime also requires build, observation and SBOM.
		edit      func(*catalog.Catalog, *authored.Definition)
		wantSizes []int
	}{
		{"platform fits exactly", []int{5, 5}, nil, []int{16}},
		{"two owners over limit", []int{5, 6}, nil, []int{8, 9}},
		{"single owner at limit", []int{13, 1}, nil, []int{16, 4}},
		{"indivisible overflow", []int{14}, nil, nil},
		{"oversized owner alongside another", []int{14, 1}, nil, nil},
		{"aggregate named internal fits", []int{1, 2}, aggregate, []int{9}},
		{"aggregate named internal", []int{1, 10}, aggregate, []int{4, 13}},
		{"oversized owner cycle", []int{5, 4}, func(cat *catalog.Catalog, d *authored.Definition) {
			// A -> B -> A forces both owners together. Six internal operations,
			// nine original consumers and two added builds now share one job.
			middle := cat.Components["component-1"]
			middle.Materials = map[string]string{"first": "component-0"}
			cat.Components["middle"] = middle
			last := cat.Components["component-0"]
			last.Materials = map[string]string{"middle": "middle"}
			cat.Components["last"] = last
			d.Outputs[0].Format = authored.OutputExecutable
			d.Outputs[0].Components = []string{"component-0", "last", "middle"}
		}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, env, stack := pinnedToolFactoryInputs(t, func(cat *catalog.Catalog, d *authored.Definition) {
				cat.Actions = base.Actions
				d.Outputs = nil
				for i, count := range tc.consumers {
					name := runtimeNames[i]
					producer := cat.Components["consumer"]
					producer.Materials = nil
					producer.OutputType, producer.ArtifactPath = "oci-image", "out/runtime.tar"
					cat.Components[name] = producer
					d.InternalTools = append(d.InternalTools, authored.InternalTool{
						Name: name, Platform: platform, Format: authored.OutputOCI, Components: []string{name}, Result: name,
					})
					consumer := cat.Components["consumer"]
					consumer.Materials, consumer.ToolchainImage, consumer.ToolchainTool = nil, "", name
					component := fmt.Sprintf("component-%d", i)
					cat.Components[component] = consumer
					for j := range count {
						d.Outputs = append(d.Outputs, authored.DefinitionOutput{
							Name: fmt.Sprintf("chart-%d-%02d", i, j), Platform: platform, Format: authored.OutputHelm, Components: []string{component},
						})
					}
				}
				if tc.edit != nil {
					tc.edit(cat, d)
				}
			})
			env.RunsOn = ""
			env.GitHubRunners = map[string]string{platform: "ubuntu-24.04"}
			plan, err := Compile(t.Context(), d, env, stack, "v0.0.0 (test)")
			if err != nil {
				t.Fatal(err)
			}
			plan.DefinitionPath, plan.EnvironmentPath = "examples/definition.yaml", "examples/environment.yaml"
			if tc.wantSizes == nil {
				bundle, err := RenderGitHub(t.Context(), plan)
				assertFactoryErrorCode(t, err, e.CodeEngineCapability)
				if bundle != nil || !strings.Contains(err.Error(), "nvkr-runtime-linux-amd64-part-1") ||
					!strings.Contains(err.Error(), "17 operations, exceeding the hosted operation limit 16") {
					t.Fatalf("expected refusal of an indivisible owner before emission: %v", err)
				}
				return
			}
			stages, jobs, err := githubStages(plan)
			if err != nil {
				t.Fatal(err)
			}
			for _, node := range plan.Graph.Nodes {
				for _, tool := range node.InternalTools {
					owner := jobs["internal/"+tool+"/build-"+tool]
					if owner == "" || jobs[node.ID] != owner {
						t.Fatalf("%s in %q lost runtime owner %q", node.ID, jobs[node.ID], owner)
					}
				}
			}
			runtimeJobs := map[string]githubStage{}
			for _, stage := range stages {
				if stage.RuntimeGroup != "" {
					runtimeJobs[stage.ID] = stage
				}
			}
			if slices.ContainsFunc(d.Outputs, func(output authored.DefinitionOutput) bool { return output.Name == "internal" }) {
				for _, id := range []string{"internal/linux/amd64/terminal-observe", "internal/linux/amd64/sbom"} {
					if job := jobs[id]; job == "" || runtimeJobs[job].RuntimeGroup != "" {
						t.Fatalf("aggregate evidence %q needs an ordinary job, got %q", id, job)
					}
				}
			}
			if len(runtimeJobs) != len(tc.wantSizes) {
				t.Fatalf("got %d runtime jobs, want %d", len(runtimeJobs), len(tc.wantSizes))
			}
			for i, size := range tc.wantSizes {
				name := runtimeNames[i]
				owner := jobs["internal/"+name+"/build-"+name]
				stage := runtimeJobs[owner]
				want := "nvkr-runtime-linux-amd64"
				label := "Build runtime and execute consumers on " + platform
				if len(tc.wantSizes) > 1 {
					want += fmt.Sprintf("-part-%d", i+1)
					label = fmt.Sprintf("Build %s and execute consumers on %s (part %d)", name, platform, i+1)
				}
				if stage.Name != label {
					t.Fatalf("job %q for %s: label %q, want %q", owner, name, stage.Name, label)
				}
				if len(stage.Nodes) != size || owner != want {
					t.Fatalf("%s: job %q with %d operations, want %q with %d", name, owner, len(stage.Nodes), want, size)
				}
			}
			bundle, err := RenderGitHub(t.Context(), plan)
			if err != nil {
				t.Fatal(err)
			}
			if err := ValidateGitHubBundle(t.Context(), plan, bundle); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestGitHubRuntimeOwnerCycles(t *testing.T) {
	const platform = "linux/arm64"
	// The artifact graph is acyclic. Co-locating a's first and last uses
	// forces b into the same process, including the intermediate package.
	// c is independent, despite sharing a consumer Build target with b.
	targets := map[string]string{
		"internal/a": platform, "internal/b": platform, "internal/c": platform, "shared": platform,
		"internal/other": "linux/amd64", "internal/linux/arm64": platform,
	}
	nodes := []Node{
		{ID: "a", BuildTarget: "internal/a"},
		{ID: "b", BuildTarget: "internal/b"},
		{ID: "c", BuildTarget: "internal/c"},
		{ID: "a1", BuildTarget: "shared", InternalTools: []string{"a"}, Outputs: []string{"chart"}},
		{ID: "package", Inputs: []string{"chart"}, Outputs: []string{"packaged"}},
		{ID: "b1", BuildTarget: "shared", InternalTools: []string{"b"}, Inputs: []string{"packaged"}},
		{ID: "b2", BuildTarget: "shared", InternalTools: []string{"b"}, Outputs: []string{"recipe"}},
		{ID: "a2", BuildTarget: "shared", InternalTools: []string{"a"}, Inputs: []string{"recipe"}},
	}
	for i := range 9 {
		nodes = append(nodes, Node{ID: fmt.Sprintf("c%d", i), BuildTarget: "shared", InternalTools: []string{"c"}})
	}
	for _, tc := range []struct {
		name  string
		tools []string
	}{
		{"ambiguous", []string{"a", "b"}},
		{"not a runtime", []string{"foreign"}},
		{"known runtime on another platform", []string{"other"}},
		{"aggregate target is not a tool", []string{"linux/arm64"}},
	} {
		for _, size := range []int{9, 17} {
			t.Run(fmt.Sprintf("%s/%d", tc.name, size), func(t *testing.T) {
				bad := slices.Clone(nodes[:size])
				bad[3].InternalTools = tc.tools
				_, err := githubRuntimeGroups(bad, targets)
				assertFactoryErrorCode(t, err, e.CodeEngineCapability)
			})
		}
	}
	groups, err := githubRuntimeGroups(nodes, targets)
	if err != nil {
		t.Fatal(err)
	}
	if groups["a"].platform != platform || groups["c"].platform != platform || groups["a"] == groups["c"] {
		t.Fatalf("independent runtime lost its shard: %v", groups)
	}
	members := map[githubRuntimeGroup][]Node{}
	for _, node := range nodes {
		want := groups["a"]
		if strings.HasPrefix(node.ID, "c") {
			want = groups["c"]
		}
		if groups[node.ID] != want {
			t.Fatalf("node %q: got %v, want %v", node.ID, groups[node.ID], want)
		}
		members[want] = append(members[want], node)
	}
	// Part 1 holds two producers, so part 2 holds the third tool, not the second.
	plan := &Plan{InternalTools: []InternalToolPlan{
		{Name: "a", BuildTarget: "internal/a"},
		{Name: "b", BuildTarget: "internal/b"},
		{Name: "c", BuildTarget: "internal/c"},
	}}
	for _, tc := range []struct{ owner, label string }{
		{"a", "Build a, b and execute consumers on linux/arm64 (part 1)"},
		{"c", "Build c and execute consumers on linux/arm64 (part 2)"},
	} {
		group := groups[tc.owner]
		if got := group.label(plan, members[group]); got != tc.label {
			t.Fatalf("runtime %s: label %q, want %q", tc.owner, got, tc.label)
		}
		slices.Reverse(members[group])
		if got := group.label(plan, members[group]); got != tc.label {
			t.Fatalf("runtime %s with reversed members: label %q, want %q", tc.owner, got, tc.label)
		}
	}
}
