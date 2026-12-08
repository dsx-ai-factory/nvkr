// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"context"
	"errors"
	"slices"
	"strings"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

const gitlabFinalizerJob = "nvkr:finalize"

// gitlabOperation is a provider projection, never an independently authored
// operation. Transfer membership remains complete even when scheduling reduces
// a transitively redundant prerequisite. Needs carries the shared execution
// graph's dependency result and Condition the typed scheduling condition that
// the renderer projects; neither is rederived from provider YAML.
type gitlabOperation struct {
	Nodes       []Node
	DiskOutput  string
	RequiresKVM bool
	Platform    string
	Node        Node
	Job         string
	Needs       []string
	Condition   executionCondition
	Inputs      []Artifact
	Outputs     []Artifact
}

type gitlabGraph struct {
	DiskPlatforms []string
	Operations    []gitlabOperation
	Jobs          map[string]string
	Outputs       map[string][]string
}

func gitlabDiskJob(output string) string { return "nvkr:disk:" + shortStableName(output) }

func gitlabNodeJob(id string) string { return "nvkr:op:" + shortStableName(id) }
func gitlabBootstrapJob(platform string) string {
	return "nvkr:bootstrap:" + strings.ReplaceAll(platform, "/", "-")
}

func gitlabDiskBootstrapJob(platform string) string {
	return "nvkr:bootstrap-disk:" + strings.ReplaceAll(platform, "/", "-")
}
func gitlabBootstrapDirectory(platform string) string {
	return ".nvkr/gitlab/bootstrap/" + strings.ReplaceAll(platform, "/", "-")
}
func gitlabDiskBootstrapDirectory(platform string) string {
	return ".nvkr/gitlab/bootstrap-disk/" + strings.ReplaceAll(platform, "/", "-")
}

func projectGitLabGraph(ctx context.Context, plan *Plan) (*gitlabGraph, error) {
	if err := executionContext(ctx); err != nil {
		return nil, err
	}
	if plan == nil {
		return nil, e.New(e.CodeUsage, "GitLab projection requires a complete Plan")
	}
	if err := plan.Validate(); err != nil {
		return nil, err
	}
	seeds, err := gitlabSourceSeeds(plan)
	if err != nil {
		return nil, err
	}
	nodes, artifacts := planIndex(plan)
	jobs := make(map[string]string, len(nodes))
	seen := map[string]string{gitlabFinalizerJob: "finalizer"}
	if plan.Environment.GitLab != nil {
		for platform := range plan.Environment.GitLab.Runners {
			seen[gitlabBootstrapJob(platform)] = "bootstrap/" + platform
			seen[gitlabDiskBootstrapJob(platform)] = "bootstrap-disk/" + platform
		}
	}
	for id, node := range nodes {
		job := gitlabNodeJob(id)
		output := gitlabDiskOutput(plan, node)
		if output != "" {
			job = gitlabDiskJob(output)
		}
		owner := "node/" + id
		if output != "" {
			owner = "disk/" + output
		}
		if previous, exists := seen[job]; exists && previous != owner {
			return nil, e.New(e.CodeEngineCapability, "GitLab operation job collision")
		}
		seen[job] = owner
		jobs[id] = job
	}
	full := make(map[string][]string, len(nodes))
	for id, node := range nodes {
		node.Inputs = gitlabEffectiveInputs(node, seeds)
		nodes[id] = node
		for _, input := range node.Inputs {
			artifact, ok := artifacts[input]
			if !ok || jobs[artifact.Producer] == "" {
				return nil, e.New(e.CodeInvalidCatalog, "GitLab input %q has no exact producer", input)
			}
			if jobs[id] == jobs[artifact.Producer] {
				continue
			}
			full[jobs[id]] = append(full[jobs[id]], jobs[artifact.Producer])
		}
		full[jobs[id]] = uniqueSorted(full[jobs[id]])
	}
	operations, err := gitlabExecutionOperations(ctx, nodes, jobs, full)
	if err != nil {
		// The Plan and exact producers were checked above, so any invalid
		// graph here is a cycle introduced by the additional seed edges.
		var coded *e.Error
		if len(seeds) != 0 && errors.As(err, &coded) && coded.Code == e.CodeInvalidCatalog {
			return nil, e.New(e.CodeEngineCapability, "shared source transport introduces a dependency cycle")
		}
		return nil, err
	}
	projection := &gitlabGraph{Jobs: jobs, Operations: operations, Outputs: make(map[string][]string, len(nodes))}
	ordered := topologicalFactoryNodes(plan.Graph)
	for i := range projection.Operations {
		op := &projection.Operations[i]
		for _, node := range ordered {
			if jobs[node.ID] == op.Job {
				op.Nodes = append(op.Nodes, nodes[node.ID])
			}
		}
		op.Node = op.Nodes[0]
		op.DiskOutput = gitlabDiskOutput(plan, op.Node)
		if op.DiskOutput != "" {
			root, instruction, err := gitlabDiskRoot(plan, op.DiskOutput)
			if err != nil {
				return nil, err
			}
			op.RequiresKVM = instructionRequiresKVM(instruction)
			op.Platform, err = gitlabNodePlatform(plan, root)
			if err != nil {
				return nil, err
			}
		} else {
			op.Platform, err = gitlabNodePlatform(plan, op.Node)
			if err != nil {
				return nil, err
			}
		}
		if op.DiskOutput != "" {
			projection.DiskPlatforms = append(projection.DiskPlatforms, op.Platform)
		}
		inputs := map[string]Artifact{}
		for _, node := range op.Nodes {
			for _, id := range node.Inputs {
				if jobs[artifacts[id].Producer] != op.Job {
					inputs[id] = artifacts[id]
				}
			}
			projection.Outputs[node.ID] = gitlabTransportedNodeOutputs(plan, node, artifacts)
			for _, id := range projection.Outputs[node.ID] {
				op.Outputs = append(op.Outputs, artifacts[id])
			}
		}
		for _, id := range sortedKeys(inputs) {
			op.Inputs = append(op.Inputs, inputs[id])
		}
	}
	projection.DiskPlatforms = uniqueSorted(projection.DiskPlatforms)
	return projection, nil
}

// gitlabExecutionOperations binds the complete raw projection to the shared
// execution graph owner. Each operation keeps its transitively reduced direct
// prerequisites and its node condition: ordinary operations schedule after
// success and verification operations after completion. The graph's
// dependencies result is what the renderer emits, so an ordinary descendant of
// a completion-scheduled verification node retains its original producers'
// success requirements instead of inheriting only the verification completion.
func gitlabExecutionOperations(ctx context.Context, nodes map[string]Node, jobs map[string]string, full map[string][]string) ([]gitlabOperation, error) {
	if err := executionContext(ctx); err != nil {
		return nil, err
	}
	reduced, err := reduceExecutionDependencies(ctx, full)
	if err != nil {
		return nil, err
	}
	operations := make(map[string]executionOperation, len(nodes))
	for _, id := range sortedKeys(nodes) {
		condition := executionAfterSuccess
		if nodes[id].Kind == NodeVerify && !strings.HasPrefix(jobs[id], "nvkr:disk:") {
			condition = executionAfterCompletion
		}
		operations[jobs[id]] = executionOperation{Needs: slices.Clone(reduced[jobs[id]]), Condition: condition}
	}
	graph, err := newExecutionGraph(ctx, operations)
	if err != nil {
		return nil, err
	}
	dependencies, err := graph.dependencies(ctx)
	if err != nil {
		return nil, err
	}
	projected := make([]gitlabOperation, 0, len(nodes))
	seen := map[string]bool{}
	for _, id := range sortedKeys(nodes) {
		if seen[jobs[id]] {
			continue
		}
		seen[jobs[id]] = true
		projected = append(projected, gitlabOperation{
			Node:      nodes[id],
			Job:       jobs[id],
			Needs:     slices.Clone(dependencies[jobs[id]]),
			Condition: operations[jobs[id]].Condition,
		})
	}
	return projected, nil
}

// GitLabJobNames is the complete reserved provider-name inventory. It describes
// expected membership; only the provider owner authenticates actual current jobs.
func GitLabJobNames(ctx context.Context, plan *Plan) ([]string, error) {
	projection, err := projectGitLabGraph(ctx, plan)
	if err != nil {
		return nil, err
	}
	names := []string{gitlabFinalizerJob}
	for _, platform := range projection.DiskPlatforms {
		names = append(names, gitlabDiskBootstrapJob(platform))
	}
	for _, operation := range projection.Operations {
		names = append(names, operation.Job)
	}
	if plan.Environment.GitLab != nil {
		platforms, err := gitlabUsedPlatforms(plan)
		if err != nil {
			return nil, err
		}
		for _, platform := range platforms {
			names = append(names, gitlabBootstrapJob(platform))
		}
	}
	return uniqueSorted(names), nil
}

// GitLabOperationInputs describes each operation's exact transport inputs,
// including same-Run source seeds. It grants no artifact or producer authority.
func GitLabOperationInputs(ctx context.Context, plan *Plan) (map[string][]string, error) {
	projection, err := projectGitLabGraph(ctx, plan)
	if err != nil {
		return nil, err
	}
	inputs := make(map[string][]string, len(projection.Operations))
	for _, operation := range projection.Operations {
		for _, node := range operation.Nodes {
			inputs[node.ID] = slices.Clone(node.Inputs)
		}
	}
	return inputs, nil
}

func gitlabDiskOutput(plan *Plan, node Node) string {
	for _, output := range plan.LifecycleOutputs {
		if output.Kind != PackageDiskImage || node.BuildTarget != output.Name && node.ID != "package/"+output.Name {
			continue
		}
		if node.IRNode != "" && (node.Kind == NodeBuild || node.Kind == NodeAcquire) || node.Kind == NodeVerify || node.Kind == NodeSBOM || node.Kind == NodePackage {
			return output.Name
		}
	}
	return ""
}

// A grouped disk job exports only its exact payload and producer record. Other
// nodes retain ordinary carrier membership; group-internal products stay local.
func gitlabTransportedNodeOutputs(plan *Plan, node Node, artifacts map[string]Artifact) []string {
	output := gitlabDiskOutput(plan, node)
	if output == "" {
		return slices.Clone(node.Outputs)
	}
	for _, expected := range plan.LifecycleOutputs {
		if expected.Name != output {
			continue
		}
		payload := artifacts[expected.ArtifactID]
		recordID := diskPublicationProducerResultID(expected, payload)
		var ids []string
		for _, id := range node.Outputs {
			if id == payload.ID || id == recordID {
				ids = append(ids, id)
			}
		}
		return ids
	}
	return nil
}
