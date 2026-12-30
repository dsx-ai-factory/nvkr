// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"context"
	"fmt"
	"hash/fnv"
	"regexp"
	"slices"
	"strings"

	"github.com/dsx-ai-factory/nvkr/internal/prealloc"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/runir"
	yamlv3 "go.yaml.in/yaml/v3"
)

const (
	githubFinalizerJobID      = "nvkr-lifecycle-run"
	githubMaximumResultInputs = 64
)

// Ordered result-collector widths. The first width is the original fixed
// layout, so finalizers that fit it keep their exact membership and IDs.
var githubResultBucketCounts = []uint64{16, 32, 64}

// Full describes the original provider dependencies. Reduced describes every
// emitted job, including result collectors. Collectors partition the original
// finalizer dependencies; they never replace a producer's result or execution.
type githubNeedsProjection struct {
	Full       map[string][]string
	Reduced    map[string][]string
	Collectors map[string][]string
}

var githubNeedsWord = regexp.MustCompile(`(?i)\bneeds\b`)

// ARC and hosted consumers of the same native binary share its hosted build.
// The helper does not depend on the consumer's placement or KVM capability.
func githubBootstrapID(runner string) string {
	return "build-runner-" + shortStableName(githubBootstrapRunner(runner))
}

func githubRunnerArtifact(runner string) string {
	return "nvkr-exec-" + shortStableName(githubBootstrapRunner(runner))
}

func githubBootstrapJobs(plan *Plan) (map[string]string, error) {
	jobs := map[string]string{}
	for _, node := range plan.Graph.Nodes {
		execution, err := plan.GitHubExecutionFor(node)
		if err != nil {
			return nil, err
		}
		jobs[githubBootstrapRunner(execution.RunsOn)] = githubBootstrapID(execution.RunsOn)
	}
	return jobs, nil
}

// The calling execution/generation boundary admits the complete Plan. This
// projection independently validates its provider DAG and performs no I/O.
func githubNeedsForPlan(ctx context.Context, plan *Plan) (*githubNeedsProjection, error) {
	if err := runir.CheckContext(ctx); err != nil {
		return nil, err
	}
	if plan == nil {
		return nil, e.New(e.CodeUsage, "GitHub dependency projection requires a Plan")
	}
	stages, nodeJobs, err := githubStages(plan)
	if err != nil {
		return nil, err
	}
	full := map[string][]string{}
	bootstrap, err := githubBootstrapJobs(plan)
	if err != nil {
		return nil, err
	}
	for _, id := range bootstrap {
		if err := runir.CheckContext(ctx); err != nil {
			return nil, err
		}
		full[id] = nil
	}
	if plan.Environment.GitHubRuntimePlan {
		first := bootstrap[sortedKeys(bootstrap)[0]]
		for _, id := range bootstrap {
			if id != first {
				full[id] = []string{first}
			}
		}
	}
	preflightJobs, err := githubImagePreflightJobs(plan)
	if err != nil {
		return nil, err
	}
	var preflightNeeds []string
	for _, id := range bootstrap {
		preflightNeeds = append(preflightNeeds, id)
	}
	for _, id := range preflightJobs {
		full[id] = uniqueSorted(preflightNeeds)
	}
	_, artifacts := planIndex(plan)
	for _, stage := range stages {
		if err := runir.CheckContext(ctx); err != nil {
			return nil, err
		}
		if _, exists := full[stage.ID]; exists {
			return nil, e.New(e.CodeEngineCapability, "GitHub stage %q collides with a bootstrap job", stage.ID)
		}
		full[stage.ID] = uniqueSorted(append(stage.needs(artifacts, nodeJobs, githubBootstrapID(stage.Nodes[0].RunsOn)), preflightJobs...))
	}
	if plan.DefinitionDigest != "" && plan.EnvironmentDigest != "" {
		full[githubFinalizerJobID], err = githubFinalizerJobs(plan, nodeJobs)
		if err != nil {
			return nil, err
		}
	}
	for _, export := range githubHostedReleaseExports(plan) {
		for _, id := range githubExportJobIDs(plan, export) {
			if _, exists := full[id]; exists {
				return nil, e.New(e.CodeEngineCapability, "export job collides with execution job %q", id)
			}
			parent := githubFinalizerJobID
			if id == githubExportPushJobID(export.Name) {
				parent = githubExportJobID(export.Name)
			}
			full[id] = []string{parent}
		}
	}
	// Authored setup, environment, and container values can observe the direct needs context.
	// Preserve all ordinary lists when any such value might use that context.
	retain := githubNeedsWord.MatchString(plan.Environment.Runtime.RuntimeImage)
	for _, value := range plan.Environment.Runtime.Setup {
		retain = retain || githubNeedsWord.MatchString(value)
	}
	for _, value := range plan.Environment.Runtime.Variables {
		retain = retain || githubNeedsWord.MatchString(value)
	}
	for _, value := range plan.Environment.Runtime.Services {
		retain = retain || githubNeedsWord.MatchString(value)
	}
	projection, err := projectGitHubNeeds(ctx, full, retain)
	if err != nil {
		return nil, err
	}
	// The runner pin is a job output: transitive dependencies cannot read it.
	for _, id := range preflightJobs {
		projection.Reduced[id] = slices.Clone(projection.Full[id])
	}
	// Completion-scheduled verification must still observe each live reader
	// result directly. Reachability alone does not preserve that success gate.
	for _, stage := range stages {
		projection.Reduced[stage.ID] = uniqueSorted(append(projection.Reduced[stage.ID], githubBootstrapID(stage.Nodes[0].RunsOn)))
		if stage.executionCondition() == runir.AfterCompletion {
			projection.Reduced[stage.ID] = uniqueSorted(append(projection.Reduced[stage.ID], preflightJobs...))
		}
	}
	return projection, nil
}

func projectGitHubNeeds(ctx context.Context, full map[string][]string, retainOrdinary bool) (*githubNeedsProjection, error) {
	reduced, err := runir.ReduceDependencies(ctx, full)
	if err != nil {
		return nil, err
	}
	projection := &githubNeedsProjection{Full: map[string][]string{}, Reduced: reduced, Collectors: map[string][]string{}}
	for _, id := range sortedKeys(full) {
		projection.Full[id] = uniqueSorted(full[id])
		if retainOrdinary || id == githubFinalizerJobID {
			projection.Reduced[id] = slices.Clone(projection.Full[id])
		}
	}
	leaves := projection.Full[githubFinalizerJobID]
	if len(leaves) <= githubMaximumResultInputs {
		return projection, runir.CheckContext(ctx)
	}
	collectors, err := githubResultCollectors(ctx, full, leaves)
	if err != nil {
		return nil, err
	}
	projection.Collectors = collectors
	for _, id := range sortedKeys(projection.Collectors) {
		projection.Reduced[id] = slices.Clone(projection.Collectors[id])
	}
	projection.Reduced[githubFinalizerJobID] = sortedKeys(projection.Collectors)
	return projection, runir.CheckContext(ctx)
}

// githubResultCollectors uses the narrowest width whose fullest bucket fits
// the result-input limit. A wider layout is chosen only when every narrower
// one overflows, so it never changes a finalizer that fits a narrower width.
func githubResultCollectors(ctx context.Context, full map[string][]string, leaves []string) (map[string][]string, error) {
	var overflow string
	for _, buckets := range githubResultBucketCounts {
		collectors := map[string][]string{}
		overflow = ""
		for _, leaf := range leaves {
			if err := runir.CheckContext(ctx); err != nil {
				return nil, err
			}
			id := githubResultCollectorID(leaf, buckets)
			collectors[id] = append(collectors[id], leaf)
			if len(collectors[id]) > githubMaximumResultInputs {
				overflow = id
				break
			}
		}
		if overflow != "" {
			continue
		}
		for id := range collectors {
			if _, exists := full[id]; exists {
				return nil, e.New(e.CodeEngineCapability, "GitHub result collector %q collides with an original job", id)
			}
		}
		// The finalizer parses all collected results under one token budget: two
		// outer delimiters, twelve per collector report plus its decoded object's
		// two, and eight per leaf plus the runner-pin key and value on bootstraps.
		// Only the widest layouts can reach it; refuse them before any job runs.
		tokens := 2 + 14*len(collectors) + 8*len(leaves)
		for _, leaf := range leaves {
			if strings.HasPrefix(leaf, "build-runner-") {
				tokens += 2
			}
		}
		if tokens > maxGitHubProviderTokens {
			return nil, e.New(e.CodeEngineCapability, "GitHub result collectors for %d jobs need %d finalizer parser tokens, over the %d limit",
				len(leaves), tokens, maxGitHubProviderTokens)
		}
		return collectors, nil
	}
	return nil, e.New(e.CodeEngineCapability, "GitHub result collector %q exceeds %d dependencies at the widest %d-bucket layout",
		overflow, githubMaximumResultInputs, githubResultBucketCounts[len(githubResultBucketCounts)-1])
}

// FNV is a fixed routing function, not an artifact or authority digest. At a
// given width, membership is unchanged when independent outputs are added.
func githubResultCollectorID(job string, buckets uint64) string {
	hash := fnv.New64a()
	_, _ = hash.Write([]byte(job))
	return fmt.Sprintf("nvkr-results-%02x", hash.Sum64()%buckets)
}

func githubResultCollector(plan *Plan, id string, members []string) githubJob {
	return githubJob{
		Name: "Collect provider results: " + id, RunsOn: "ubuntu-24.04", TimeoutMinutes: 5,
		Needs: slices.Clone(members), If: "${{ always() && " + githubDispatchCondition(plan) + " }}",
		Permissions: map[string]string{},
		Outputs:     map[string]string{"results": "${{ toJSON(needs) }}", "statuses": "${{ join(needs.*.result, ' ') }}"},
		Steps:       []githubStep{{Name: "Forward provider results", Run: ":"}},
	}
}

// Lower only an exact original job/dependency set. Retain aliases and comments:
// resolving the shared step anchors here would undo the earlier body compaction.
func lowerGitHubNeeds(ctx context.Context, plan *Plan, raw []byte) ([]byte, error) {
	projection, err := githubNeedsForPlan(ctx, plan)
	if err != nil {
		return nil, err
	}
	var document yamlv3.Node
	if err := yamlv3.Unmarshal(raw, &document); err != nil || len(document.Content) != 1 {
		return nil, e.New(e.CodePipelineDrift, "GitHub dependency lowering requires one valid workflow")
	}
	jobs := githubYAMLField(document.Content[0], "jobs")
	if !githubYAMLOnlyFields(jobs, sortedKeys(projection.Full)...) || githubYAMLLength(jobs) != 2*len(projection.Full) {
		return nil, e.New(e.CodePipelineDrift, "GitHub dependency lowering requires the exact original jobs")
	}
	for index := 0; index < len(jobs.Content); index += 2 {
		id, job := jobs.Content[index].Value, jobs.Content[index+1]
		if err := runir.CheckContext(ctx); err != nil {
			return nil, err
		}
		if job.Kind != yamlv3.MappingNode {
			return nil, e.New(e.CodePipelineDrift, "GitHub job %q requires an original job mapping", id)
		}
		original, err := githubNeedsValues(githubYAMLField(job, "needs"))
		if err != nil || !slices.Equal(uniqueSorted(original), projection.Full[id]) {
			return nil, e.New(e.CodePipelineDrift, "GitHub job %q changes its original dependencies", id)
		}
		if len(projection.Reduced[id]) != 0 {
			githubYAMLSet(job, "needs", githubNeedsSequence(projection.Reduced[id]))
		}
	}
	if len(projection.Collectors) != 0 {
		collectors := len(projection.Collectors)
		content := make([]*yamlv3.Node, 0, prealloc.Hint(len(jobs.Content), collectors, collectors))
		for index := 0; index < len(jobs.Content); index += 2 {
			if jobs.Content[index].Value == githubFinalizerJobID {
				for _, id := range sortedKeys(projection.Collectors) {
					content = append(content, githubYAMLString(id), githubResultCollectorYAML(plan, id, projection.Collectors[id]))
				}
			}
			content = append(content, jobs.Content[index], jobs.Content[index+1])
		}
		jobs.Content = content
	}
	if err := runir.CheckContext(ctx); err != nil {
		return nil, err
	}
	return encodeGitHubYAML(&document)
}

func githubNeedsValues(node *yamlv3.Node) ([]string, error) {
	if node == nil {
		return nil, nil
	}
	if node.Kind != yamlv3.SequenceNode {
		return nil, e.New(e.CodePipelineDrift, "GitHub dependencies require an exact sequence")
	}
	values := make([]string, 0, len(node.Content))
	seen := map[string]bool{}
	for _, value := range node.Content {
		if value.Kind != yamlv3.ScalarNode || value.Tag != "!!str" || value.Value == "" || seen[value.Value] {
			return nil, e.New(e.CodePipelineDrift, "GitHub dependencies contain an invalid or duplicate job")
		}
		seen[value.Value] = true
		values = append(values, value.Value)
	}
	return values, nil
}

func githubNeedsSequence(values []string) *yamlv3.Node {
	sequence := &yamlv3.Node{Kind: yamlv3.SequenceNode, Tag: "!!seq", Style: yamlv3.FlowStyle}
	for _, value := range values {
		sequence.Content = append(sequence.Content, githubYAMLString(value))
	}
	return sequence
}

func githubResultCollectorYAML(plan *Plan, id string, members []string) *yamlv3.Node {
	job := githubResultCollector(plan, id, members)
	return githubYAMLMap("name", githubYAMLString(job.Name), "runs-on", githubYAMLString(job.RunsOn),
		"timeout-minutes", &yamlv3.Node{Kind: yamlv3.ScalarNode, Tag: "!!int", Value: "5"},
		"needs", githubNeedsSequence(job.Needs), "if", githubYAMLString(job.If), "permissions", githubYAMLMap(),
		"outputs", githubYAMLMap("results", githubYAMLString(job.Outputs["results"]), "statuses", githubYAMLString(job.Outputs["statuses"])),
		"steps", &yamlv3.Node{Kind: yamlv3.SequenceNode, Tag: "!!seq", Content: []*yamlv3.Node{
			githubYAMLMap("name", githubYAMLString(job.Steps[0].Name), "run", githubYAMLString(job.Steps[0].Run)),
		}})
}
