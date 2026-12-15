// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/internal/transportarchive"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
)

func TestGitHubSourceSeedsRejectUnknownPlatforms(t *testing.T) {
	for _, platform := range []string{"", "darwin/arm64", "linux/unknown"} {
		t.Run(platform, func(t *testing.T) {
			node := ir.Node{ID: "fetch", Kind: ir.KindFetch, Repo: "https://example.invalid/source", Commit: strings.Repeat("a", 40), TreeHash: strings.Repeat("b", 40)}
			plan := &Plan{Builds: []BuildPlan{{Name: "a", Graph: &ir.Graph{Platform: platform, Nodes: []ir.Node{node}}}}}
			_, err := githubSourceSeeds(plan, []Node{{ID: "a/fetch", Kind: NodeFetch, BuildTarget: "a", IRNode: "fetch"}})
			if factoryErrorCode(err) != e.CodeEngineCapability {
				t.Fatalf("platform %q: %v", platform, err)
			}
		})
	}
}

func TestGitHubSourceSeedsRequireExactPins(t *testing.T) {
	const repo = "https://github.com/example/source"
	fetch := ir.Node{ID: "fetch", Kind: ir.KindFetch, Repo: repo, Commit: strings.Repeat("a", 40), TreeHash: strings.Repeat("b", 40)}
	otherVendor, otherRepo, otherCommit, otherTree, suffixed := fetch, fetch, fetch, fetch, fetch
	otherVendor.VendorCmd = []string{"different-vendor"}
	otherVendor.VendorImage = "registry.example/vendor@sha256:" + strings.Repeat("c", 64)
	otherRepo.Repo = "https://github.com/example/other"
	otherCommit.Commit = strings.Repeat("c", 40)
	otherTree.TreeHash = strings.Repeat("c", 40)
	suffixed.Repo += ".git"

	floating := definition.GitHubRuntimeSource{Repository: repo, Ref: "refs/heads/main"}
	unrelated := definition.GitHubRuntimeSource{Repository: otherRepo.Repo, Ref: "refs/heads/main"}
	for _, test := range []struct {
		name          string
		first, second ir.Node
		single        *definition.GitHubRuntimeSource
		sources       []definition.GitHubRuntimeSource
		want          bool
	}{
		{name: "same closure", first: fetch, second: fetch, want: true},
		{name: "different vendor", first: fetch, second: otherVendor, want: true},
		{name: "different repository", first: fetch, second: otherRepo},
		{name: "different commit", first: fetch, second: otherCommit},
		{name: "different tree", first: fetch, second: otherTree},
		{name: "same floating pin", first: fetch, second: fetch, sources: []definition.GitHubRuntimeSource{floating}},
		{name: "same floating pin with git suffix", first: suffixed, second: suffixed, sources: []definition.GitHubRuntimeSource{floating}},
		{name: "second frozen repository", first: fetch, second: fetch, sources: []definition.GitHubRuntimeSource{unrelated, floating}},
		{name: "single frozen repository", first: fetch, second: fetch, single: &floating},
		{name: "other frozen repository", first: fetch, second: fetch, sources: []definition.GitHubRuntimeSource{unrelated}, want: true},
		{name: "other single frozen repository", first: fetch, second: fetch, single: &unrelated, want: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			plan := &Plan{
				Environment: definition.Environment{GitHubRuntimeSource: test.single, GitHubRuntimeSources: test.sources},
				Builds: []BuildPlan{
					{Name: "a", Graph: &ir.Graph{Platform: "linux/amd64", Nodes: []ir.Node{test.first}}},
					{Name: "b", Graph: &ir.Graph{Platform: "linux/amd64", Nodes: []ir.Node{test.second}}},
				},
			}
			nodes := []Node{{ID: "a/fetch", Kind: NodeFetch, BuildTarget: "a", IRNode: "fetch"}, {ID: "b/fetch", Kind: NodeFetch, BuildTarget: "b", IRNode: "fetch"}}
			seeds, err := githubSourceSeeds(plan, nodes)
			if err != nil {
				t.Fatal(err)
			}
			seed, shared := seeds["b/fetch"]
			if shared != test.want || shared && seed.ID != "a/fetch" {
				t.Fatalf("seed = %+v, shared = %t, want %t", seed, shared, test.want)
			}
		})
	}
}

func TestGitHubSourceSeedsSelectNativePreparedOwner(t *testing.T) {
	for _, platforms := range [][]string{{"linux/amd64", "linux/arm64", "linux/arm64"}, {"linux/arm64", "linux/amd64", "linux/amd64"}} {
		t.Run(platforms[0], func(t *testing.T) {
			instruction := ir.Node{ID: "fetch", Kind: ir.KindFetch, Repo: "https://example.invalid/source",
				Commit: strings.Repeat("a", 40), TreeHash: strings.Repeat("b", 40),
				VendorCmd: []string{"vendor"}, VendorImage: "registry.example/vendor@sha256:" + strings.Repeat("c", 64)}
			plan := &Plan{}
			var nodes []Node
			for i, name := range []string{"a", "b", "c"} {
				plan.Builds = append(plan.Builds, BuildPlan{Name: name, Graph: &ir.Graph{Platform: platforms[i], Nodes: []ir.Node{instruction}}})
				nodes = append(nodes, Node{ID: name + "/fetch", Kind: NodeFetch, BuildTarget: name, IRNode: "fetch"})
			}
			seeds, err := githubSourceSeeds(plan, nodes)
			if err != nil {
				t.Fatal(err)
			}
			if len(seeds) != 2 || seeds["b/fetch"].ID != "a/fetch" || seeds["c/fetch"].ID != "b/fetch" {
				t.Fatalf("native prepared owner selection = %+v", seeds)
			}
		})
	}
}

func TestGitHubSharedSourcesKeepConsumerAdmission(t *testing.T) {
	plan, err := LoadPlanContext(t.Context(), "../../../.github/nvkr-dev/plan.json")
	if err != nil {
		t.Fatal(err)
	}
	before, err := canonical.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	ordered, _, err := sourceSchedulingProjection(plan)
	if err != nil {
		t.Fatal(err)
	}
	seeds, err := githubSourceSeeds(plan, ordered)
	if err != nil {
		t.Fatal(err)
	}
	stages, jobs, err := githubStages(plan)
	if err != nil {
		t.Fatal(err)
	}
	placed := map[string]Node{}
	for _, stage := range stages {
		for _, node := range stage.Nodes {
			placed[node.ID] = node
		}
	}
	_, artifacts := planIndex(plan)
	seedOwners := map[string]bool{}
	for consumer, seed := range seeds {
		if jobs[consumer] != jobs[seed.ID] {
			seedOwners[seed.ID] = true
		}
	}
	carriers := 0
	for _, artifact := range artifacts {
		if artifact.Kind != "source-closure" {
			continue
		}
		wantCarrier := seedOwners[artifact.Producer]
		for _, consumer := range plan.Graph.Nodes {
			wantCarrier = wantCarrier || slices.Contains(consumer.Inputs, artifact.ID) && jobs[consumer.ID] != jobs[artifact.Producer]
		}
		got := githubArtifactNeedsCarrier(plan, artifact, jobs)
		if got != wantCarrier {
			t.Fatalf("source %s carrier=%t, want %t", artifact.ID, got, wantCarrier)
		}
		if got {
			carriers++
		}
	}
	type pin struct{ repo, commit, tree string }
	networkOwners := map[pin]int{}
	closureOwners := map[struct {
		pin
		vendor   string
		platform string
	}]int{}
	fetches, preparedFetches := 0, 0
	fetchJobs := map[string]bool{}
	for _, node := range ordered {
		if node.Kind != NodeFetch || !irProjectedNode(node) {
			continue
		}
		fetches++
		fetchJobs[jobs[node.ID]] = true
		_, instruction, err := plan.producerInstruction(node)
		if err != nil {
			t.Fatal(err)
		}
		if instruction.SourcePreparation != nil {
			preparedFetches++
			if _, shared := seeds[node.ID]; shared {
				t.Fatalf("prepared source %s must acquire independently", node.ID)
			}
			continue
		}
		key := pin{instruction.Repo, instruction.Commit, instruction.TreeHash}
		if instruction.ProducedToolchain != nil {
			if _, shared := seeds[node.ID]; shared {
				t.Fatal("in-Run runtime source escaped its original job owner")
			}
			continue
		}
		vendor, err := ir.VendorSpecIdentity(instruction.VendorCmd, instruction.VendorImage)
		if err != nil {
			t.Fatal(err)
		}
		execution, err := plan.GitHubExecutionFor(node)
		if err != nil {
			t.Fatal(err)
		}
		seed, shared := seeds[node.ID]
		if !shared {
			networkOwners[key]++
		} else {
			_, source, err := plan.producerInstruction(seed)
			if err != nil {
				t.Fatal(err)
			}
			if source.Repo != instruction.Repo || source.Commit != instruction.Commit || source.TreeHash != instruction.TreeHash {
				t.Fatal("source pin crossed a sharing boundary")
			}
			for _, output := range seed.Outputs {
				if !slices.Contains(placed[node.ID].Inputs, output) || jobs[node.ID] != jobs[seed.ID] && !githubArtifactNeedsCarrier(plan, artifacts[output], jobs) {
					t.Fatalf("consumer %s lost source seed carrier %s", node.ID, output)
				}
			}
			seedVendor, err := ir.VendorSpecIdentity(source.VendorCmd, source.VendorImage)
			if err != nil {
				t.Fatal(err)
			}
			seedExecution, err := plan.GitHubExecutionFor(seed)
			if err != nil {
				t.Fatal(err)
			}
			if seedVendor == vendor && seedExecution.Platform == execution.Platform {
				continue
			}
		}
		closureOwners[struct {
			pin
			vendor   string
			platform string
		}{key, vendor, execution.Platform}]++
	}
	for key, count := range networkOwners {
		if count != 1 {
			t.Fatalf("%+v has %d network owners", key, count)
		}
	}
	for key, count := range closureOwners {
		if count != 1 {
			t.Fatalf("%+v has %d vendor owners", key, count)
		}
	}
	if preparedFetches != 7 {
		t.Fatalf("maintained NICo selection has %d prepared fetches, want 7", preparedFetches)
	}
	if len(networkOwners) >= fetches-preparedFetches || len(closureOwners) >= fetches-preparedFetches {
		t.Fatal("fixture does not share source and vendor work")
	}
	// Require fewer than half as many fetch jobs as logical fetches, including
	// independently acquired prepared sources and vendors retained in their
	// original disk runtime jobs, without coupling to unrelated operation jobs.
	if 2*len(fetchJobs) >= fetches || carriers >= fetches {
		t.Fatalf("sharing regressed maintained scheduling: %d fetch jobs, %d source carriers for %d fetches", len(fetchJobs), carriers, fetches)
	}
	after, err := canonical.Marshal(plan)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("shared source projection changed Plan bytes: %v", err)
	}
	t.Logf("%d logical fetches, %d fetch jobs, %d network owners, %d vendor closure owners", fetches, len(fetchJobs), len(networkOwners), len(closureOwners))
	t.Logf("%d operation jobs, %d source-closure carriers", len(stages), carriers)
}

func TestGitHubSharedSourceOwnerCarrierPreservesGitObjects(t *testing.T) {
	plan, err := LoadPlanContext(t.Context(), "../../../.github/nvkr-run-nvke/plan.json")
	if err != nil {
		t.Fatal(err)
	}
	ordered, _, err := sourceSchedulingProjection(plan)
	if err != nil {
		t.Fatal(err)
	}
	seeds, err := githubSourceSeeds(plan, ordered)
	if err != nil {
		t.Fatal(err)
	}
	var owner Node
	for _, node := range ordered {
		if seed, ok := seeds[node.ID]; ok {
			owner = seed
			break
		}
	}
	if owner.ID == "" {
		t.Fatal("fixture requires a shared source owner")
	}
	_, artifacts := planIndex(plan)
	t.Chdir(t.TempDir())
	var source Artifact
	for _, id := range owner.Outputs {
		artifact := artifacts[id]
		if err := os.MkdirAll(filepath.Dir(artifact.Path), 0700); err != nil {
			t.Fatal(err)
		}
		if artifact.Kind == "source-closure" {
			source = artifact
			if err := os.MkdirAll(filepath.Join(source.Path, ".git/objects"), 0700); err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{"input", ".git/objects/fixture", ".git/config"} {
				if err := os.WriteFile(filepath.Join(source.Path, name), []byte(name), 0600); err != nil {
					t.Fatal(err)
				}
			}
		} else if err := os.WriteFile(artifact.Path, []byte("fixture receipt"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if source.ID == "" {
		t.Fatal("owner has no source closure")
	}
	if err := PackGitHubOutputs(t.Context(), plan, owner.ID, GitHubStepOptions{}); err != nil {
		t.Fatal(err)
	}
	destination := t.TempDir()
	if err := transportarchive.Unpack(t.Context(), carrierPath(source.ID), destination, []string{source.Path}); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(destination, source.Path, ".git/objects/fixture"))
	if err != nil || string(got) != ".git/objects/fixture" {
		t.Fatalf("source owner lost Git objects in transport: %q, %v", got, err)
	}
	if _, err := os.Lstat(filepath.Join(destination, source.Path, ".git/config")); !os.IsNotExist(err) {
		t.Fatalf("source owner transported Git config: %v", err)
	}
}

func TestGitHubSeededFetchesShareSourceStage(t *testing.T) {
	for _, scenario := range []string{"seeded joins root", "root joins seeded", "cycle", "different target", "different runner", "owner cannot join producer", "producer cannot join owner"} {
		t.Run(scenario, func(t *testing.T) {
			first := Node{ID: "a/fetch-one", Kind: NodeFetch, BuildTarget: "a", RunsOn: "ubuntu-latest"}
			next := Node{ID: "a/fetch-two", Kind: NodeFetch, BuildTarget: "a", RunsOn: "ubuntu-latest", Inputs: []string{"shared"}}
			grouping := authorityStages{plan: &Plan{}, artifacts: map[string]Artifact{"shared": {Producer: "seed"}}, needs: map[int]map[int]bool{}, sourceSeedOwners: map[string]bool{}}
			owners := map[string]int{"seed": 1}
			want := true
			switch scenario {
			case "root joins seeded":
				first.Inputs, next.Inputs = next.Inputs, nil
				grouping.needs[0] = map[int]bool{1: true}
			case "cycle":
				grouping.needs[1], want = map[int]bool{0: true}, false
			case "different target":
				next.BuildTarget, want = "b", false
			case "different runner":
				next.RunsOn, want = "ubuntu-24.04-arm", false
			case "producer cannot join owner":
				next.Kind, want = NodeBuild, false
				grouping.sourceSeedOwners[first.ID] = true
			case "owner cannot join producer":
				first.Kind, want = NodeAcquire, false
				grouping.sourceSeedOwners[next.ID] = true
			}
			_, got := grouping.joinSourceFetches(next, []githubStage{{Nodes: []Node{first}}}, owners)
			if got != want {
				t.Fatalf("joined=%t, want %t", got, want)
			}
			if (scenario == "owner cannot join producer" || scenario == "producer cannot join owner") && grouping.admits(githubStage{Nodes: []Node{first}}, next) {
				t.Fatal("source owner joined non-source work")
			}
		})
	}
}
