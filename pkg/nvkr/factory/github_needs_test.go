// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	yamlv3 "go.yaml.in/yaml/v3"
	"sigs.k8s.io/yaml"
)

func TestGitHubNeedsRejectsNilPlan(t *testing.T) {
	_, err := githubNeedsForPlan(t.Context(), nil)
	assertFactoryErrorCode(t, err, e.CodeUsage)
}

func githubResultPartitionFixture(count int) map[string][]string {
	full := map[string][]string{}
	for index := range count {
		id := fmt.Sprintf("stage-%04d", index)
		full[id] = nil
		full[githubFinalizerJobID] = append(full[githubFinalizerJobID], id)
	}
	return full
}

func TestGitHubResultCollectorsHaveStableExactMembership(t *testing.T) {
	// Widths are pinned: 16 is the original layout, 1010 and 1982 are the last
	// fixtures that fit 16 and 32 buckets, and 1011 and 1983 the first that do
	// not. Adding one job to 1010 crosses to 32 buckets and reassigns members.
	for _, test := range []struct {
		count   int
		buckets uint64
		widens  bool
	}{{64, 0, false}, {65, 16, false}, {596, 16, false}, {1000, 16, false}, {1010, 16, true}, {1011, 32, false},
		{1982, 32, false}, {1983, 64, false}} {
		count := test.count
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			full := githubResultPartitionFixture(count)
			projection, err := projectGitHubNeeds(t.Context(), full, false)
			if err != nil {
				t.Fatal(err)
			}
			if count == 64 {
				if len(projection.Collectors) != 0 || !slices.Equal(projection.Reduced[githubFinalizerJobID], full[githubFinalizerJobID]) {
					t.Fatal("small finalizer changed its direct provider-result interface")
				}
				return
			}
			seen := map[string]bool{}
			for id, members := range projection.Collectors {
				if len(members) > 64 || len(members) == 0 || !slices.IsSorted(members) || !slices.Equal(projection.Reduced[id], members) {
					t.Fatalf("collector %s has an invalid bounded dependency set", id)
				}
				for _, member := range members {
					if seen[member] || githubResultCollectorID(member, test.buckets) != id {
						t.Fatalf("collector duplicates or reroutes %s", member)
					}
					seen[member] = true
				}
			}
			if len(seen) != count || !slices.Equal(projection.Reduced[githubFinalizerJobID], sortedKeys(projection.Collectors)) {
				t.Fatal("collectors do not cover the exact original finalizer set")
			}
			added := githubResultPartitionFixture(count)
			newID := "independent-new-output"
			added[newID] = nil
			added[githubFinalizerJobID] = append(added[githubFinalizerJobID], newID)
			after, err := projectGitHubNeeds(t.Context(), added, false)
			if err != nil {
				t.Fatal(err)
			}
			if test.widens {
				for id, members := range after.Collectors {
					for _, member := range members {
						if githubResultCollectorID(member, 2*test.buckets) != id {
							t.Fatalf("crossing to %d buckets left %s in %s", 2*test.buckets, member, id)
						}
					}
				}
				return
			}
			for id, members := range projection.Collectors {
				want := slices.Clone(members)
				if id == githubResultCollectorID(newID, test.buckets) {
					want = append(want, newID)
					slices.Sort(want)
				}
				if !slices.Equal(want, after.Collectors[id]) {
					t.Fatalf("independent output changed unrelated membership in %s", id)
				}
			}
			for id, needs := range projection.Reduced {
				if id != githubFinalizerJobID && projection.Collectors[id] == nil && !slices.Equal(needs, after.Reduced[id]) {
					t.Fatalf("independent output changed existing scheduling for %s", id)
				}
			}
		})
	}
}

// Fill every widest-layout bucket to at most 63 jobs, so the job and runner
// counts alone decide whether the finalizer token budget admits the layout.
func githubUniformResultFixture(count, runners int) map[string][]string {
	full := map[string][]string{}
	filled := map[string]int{}
	for index := 0; len(full[githubFinalizerJobID]) < count; index++ {
		id := fmt.Sprintf("uniform-%05d", index)
		if index < runners {
			id = "build-runner-" + id
		}
		if bucket := githubResultCollectorID(id, 64); filled[bucket] < 63 {
			filled[bucket]++
			full[id] = nil
			full[githubFinalizerJobID] = append(full[githubFinalizerJobID], id)
		}
	}
	return full
}

// The generation-time guard must admit exactly the layouts the finalizer parser
// accepts for GitHub-shaped all-success reports. With 64 collectors a layout
// costs 2 + 14*64 + 8*jobs + 2*runners tokens against the 32768 limit.
func TestGitHubResultCollectorTokenGuardMatchesFinalizerParser(t *testing.T) {
	for _, test := range []struct {
		name          string
		jobs, runners int
		admitted      bool
	}{
		// 32768 tokens exactly: the largest layout the parser accepts.
		{"at limit", 3983, 3, true},
		// One more runner pin adds only its two tokens, so the pin accounting alone refuses it.
		{"runner pins over limit", 3983, 4, false},
		{"jobs over limit", 3984, 0, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			projection, err := projectGitHubNeeds(t.Context(), githubUniformResultFixture(test.jobs, test.runners), false)
			if !test.admitted {
				assertFactoryErrorCode(t, err, e.CodeEngineCapability)
				if projection != nil {
					t.Fatal("over-budget collector set returned a partial projection")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(projection.Collectors) != 64 {
				t.Fatalf("fixture uses %d collectors, want the widest layout", len(projection.Collectors))
			}
			report := map[string]any{}
			for id, members := range projection.Collectors {
				needs := map[string]any{}
				statuses := make([]string, 0, len(members))
				for _, member := range members {
					outputs := map[string]string{}
					if strings.HasPrefix(member, "build-runner-") {
						outputs["runner-pin"] = strings.Repeat("a", 64) + ":" + strings.Repeat("b", 64)
					}
					needs[member] = map[string]any{"result": "success", "outputs": outputs}
					statuses = append(statuses, "success")
				}
				results, err := json.MarshalIndent(needs, "", "  ")
				if err != nil {
					t.Fatal(err)
				}
				report[id] = map[string]any{"result": "success", "outputs": map[string]string{
					"results": string(results), "statuses": strings.Join(statuses, " ")}}
			}
			raw, err := json.MarshalIndent(report, "", "  ")
			if err != nil {
				t.Fatal(err)
			}
			got, err := parseGitHubCollectedProviderResults(t.Context(), string(raw), projection.Full[githubFinalizerJobID], projection.Collectors)
			if err != nil || len(got) != test.jobs {
				t.Fatalf("finalizer rejected the largest admitted layout: %d results, %v", len(got), err)
			}
		})
	}
}

func TestGitHubResultCollectorCapacityAndCollisionFailClosed(t *testing.T) {
	for _, test := range []struct {
		name string
		full func() map[string][]string
	}{
		{name: "single bucket overflow at every width", full: func() map[string][]string {
			full := map[string][]string{}
			for index := 0; len(full[githubFinalizerJobID]) < 65; index++ {
				id := fmt.Sprintf("same-bucket-%d", index)
				if githubResultCollectorID(id, 64) == "nvkr-results-00" {
					full[id] = nil
					full[githubFinalizerJobID] = append(full[githubFinalizerJobID], id)
				}
			}
			return full
		}},
		{name: "widest layout overflow", full: func() map[string][]string { return githubResultPartitionFixture(3469) }},
		{name: "original job collision", full: func() map[string][]string {
			full := githubResultPartitionFixture(65)
			id := githubResultCollectorID(full[githubFinalizerJobID][0], 16)
			full[id] = nil
			full[githubFinalizerJobID] = append(full[githubFinalizerJobID], id)
			return full
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := projectGitHubNeeds(t.Context(), test.full(), false)
			assertFactoryErrorCode(t, err, e.CodeEngineCapability)
			if got != nil {
				t.Fatal("invalid collector set returned a partial projection")
			}
		})
	}
}

func TestGitHubNeedsRetainsAuthoredDependencyContext(t *testing.T) {
	plan := githubTestPlan(t)
	original, err := githubNeedsForPlan(t.Context(), plan)
	if err != nil {
		t.Fatal(err)
	}
	changed := false
	for id, needs := range original.Full {
		changed = changed || !slices.Equal(needs, original.Reduced[id])
	}
	if !changed {
		t.Fatal("fixture does not exercise redundant dependencies")
	}
	for _, test := range []struct {
		name     string
		edit     func(*Plan)
		wantCode e.Code
	}{
		{name: "whole context", edit: func(plan *Plan) { plan.Environment.Runtime.Setup = []string{"echo '${{ toJSON(needs) }}'"} }},
		{name: "bracket access", edit: func(plan *Plan) { plan.Environment.Runtime.Setup = []string{"echo '${{ needs[\"job\"].result }}'"} }},
		{name: "case insensitive", edit: func(plan *Plan) { plan.Environment.Runtime.Setup = []string{"echo '${{ NEEDS.job.result }}'"} }},
		{name: "environment context", edit: func(plan *Plan) {
			plan.Environment.Runtime.Variables = map[string]string{"RESULT": "${{ needs.job.result }}"}
		}},
		{name: "container context", wantCode: e.CodeUnpinnedInput, edit: func(plan *Plan) {
			plan.Environment.Runtime.RuntimeImage = "${{ needs.job.outputs.image }}@sha256:pin"
		}},
		{name: "service context", wantCode: e.CodeUnpinnedInput, edit: func(plan *Plan) {
			plan.Environment.Runtime.Services = []string{"${{ needs.job.outputs.image }}@sha256:pin"}
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			copy := *plan
			test.edit(&copy)
			projection, err := githubNeedsForPlan(t.Context(), &copy)
			if test.wantCode != "" {
				// Dynamic images cannot provide exact subjects for reader preflight.
				assertFactoryErrorCode(t, err, test.wantCode)
				if projection != nil {
					t.Fatal("unresolved execution image returned a partial projection")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			for id, needs := range projection.Full {
				if !slices.Equal(needs, projection.Reduced[id]) {
					t.Fatalf("authored needs context changed for %s", id)
				}
			}
		})
	}
}

func githubNeedsWorkflowFixture(t *testing.T, projection *githubNeedsProjection) []byte {
	t.Helper()
	jobs := githubYAMLMap()
	steps := &yamlv3.Node{Kind: yamlv3.SequenceNode, Tag: "!!seq", Anchor: "original-steps", Content: []*yamlv3.Node{
		githubYAMLMap("name", githubYAMLString("Keep original body"), "run", githubYAMLString(":")),
	}}
	for index, id := range sortedKeys(projection.Full) {
		jobSteps := steps
		if index != 0 {
			jobSteps = &yamlv3.Node{Kind: yamlv3.AliasNode, Value: "original-steps", Alias: steps}
		}
		job := githubYAMLMap("name", githubYAMLString(id), "if", githubYAMLString("${{ always() && false }}"), "steps", jobSteps)
		if len(projection.Full[id]) != 0 {
			githubYAMLSet(job, "needs", githubNeedsSequence(projection.Full[id]))
		}
		githubYAMLSet(jobs, id, job)
	}
	root := githubYAMLMap("name", githubYAMLString("Dependency fixture"), "jobs", jobs)
	root.HeadComment = "Keep generated header"
	return githubTestYAMLBytes(t, root)
}

func TestGitHubNeedsLoweringPreservesBodiesAliasesAndExactCollectors(t *testing.T) {
	plan, err := LoadPlanContext(t.Context(), "../../../.github/nvkr-run-nvke/plan.json")
	if err != nil {
		t.Fatal(err)
	}
	projection, err := githubNeedsForPlan(t.Context(), plan)
	if err != nil {
		t.Fatal(err)
	}
	if len(projection.Collectors) == 0 {
		t.Fatal("maintained fixture no longer exercises result collectors")
	}
	raw := githubNeedsWorkflowFixture(t, projection)
	lowered, err := lowerGitHubNeeds(t.Context(), plan, raw)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(lowered, []byte("# Keep generated header")) || bytes.Count(lowered, []byte("*original-steps")) != bytes.Count(raw, []byte("*original-steps")) {
		t.Fatal("dependency lowering changed comments or expanded original step aliases")
	}
	var original, document githubWorkflowDocument
	if err := yaml.UnmarshalStrict(raw, &original); err != nil {
		t.Fatal(err)
	}
	if err := yaml.UnmarshalStrict(lowered, &document); err != nil {
		t.Fatal(err)
	}
	if len(document.Jobs) != len(projection.Reduced) {
		t.Fatal("lowering emitted the wrong complete job set")
	}
	for id, before := range original.Jobs {
		after := document.Jobs[id]
		if !slices.Equal(after.Needs, projection.Reduced[id]) {
			t.Fatalf("job %s has incorrect reduced dependencies", id)
		}
		after.Needs = before.Needs
		if !reflect.DeepEqual(before, after) {
			t.Fatalf("lowering changed original execution or condition for %s", id)
		}
	}
	for id, members := range projection.Collectors {
		if !reflect.DeepEqual(document.Jobs[id], githubResultCollector(plan, id, members)) {
			t.Fatalf("collector %s differs from its closed provider-results interface", id)
		}
	}
	again, err := lowerGitHubNeeds(t.Context(), plan, raw)
	if err != nil || !bytes.Equal(lowered, again) {
		t.Fatalf("same-input dependency lowering changed bytes: %v", err)
	}
}

func TestGitHubNeedsLoweringRejectsChangedOriginalGraph(t *testing.T) {
	plan := githubTestPlan(t)
	projection, err := githubNeedsForPlan(t.Context(), plan)
	if err != nil {
		t.Fatal(err)
	}
	raw := githubNeedsWorkflowFixture(t, projection)
	var selected string
	for _, id := range sortedKeys(projection.Full) {
		if len(projection.Full[id]) > 0 {
			selected = id
			break
		}
	}
	for _, test := range []struct {
		name string
		edit func(*yamlv3.Node)
	}{
		{name: "missing job", edit: func(jobs *yamlv3.Node) { githubYAMLRemove(jobs, selected) }},
		{name: "additional job", edit: func(jobs *yamlv3.Node) { githubYAMLSet(jobs, "unplanned", githubYAMLMap()) }},
		{name: "removed dependency", edit: func(jobs *yamlv3.Node) { githubYAMLRemove(githubYAMLField(jobs, selected), "needs") }},
		{name: "unknown dependency", edit: func(jobs *yamlv3.Node) {
			githubYAMLSet(githubYAMLField(jobs, selected), "needs", githubNeedsSequence([]string{"unknown"}))
		}},
		{name: "duplicate dependency", edit: func(jobs *yamlv3.Node) {
			value := projection.Full[selected][0]
			githubYAMLSet(githubYAMLField(jobs, selected), "needs", githubNeedsSequence([]string{value, value}))
		}},
		{name: "invalid job", edit: func(jobs *yamlv3.Node) { githubYAMLSet(jobs, selected, githubYAMLString("invalid")) }},
	} {
		t.Run(test.name, func(t *testing.T) {
			var document yamlv3.Node
			if err := yamlv3.Unmarshal(raw, &document); err != nil {
				t.Fatal(err)
			}
			test.edit(githubYAMLField(document.Content[0], "jobs"))
			got, err := lowerGitHubNeeds(t.Context(), plan, githubTestYAMLBytes(t, &document))
			assertFactoryErrorCode(t, err, e.CodePipelineDrift)
			if got != nil {
				t.Fatal("changed graph returned partial workflow bytes")
			}
		})
	}
}
