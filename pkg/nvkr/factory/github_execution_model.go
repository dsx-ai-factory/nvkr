// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"context"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/runir"
)

// Split locally when adjacent bounded finish times differ by at least 30 minutes.
const githubExecutionPartitionGapMinutes = 30

// githubExecutionModel binds scheduling to typed stages before YAML rendering.
// Provider support operations share accounting but do not become build nodes.
// Each operation's declared job timeout bounds its partition placement.
func githubExecutionModel(ctx context.Context, plan *Plan, projection *githubNeedsProjection) (*runir.DAG, runir.Partitioning, error) {
	layout := runir.Partitioning{Bounds: map[string]int{}, Pinned: map[string]bool{},
		MaxJobs: githubMaximumResultInputs, Gap: githubExecutionPartitionGapMinutes}
	stages, _, err := githubStages(plan)
	if err != nil {
		return nil, layout, err
	}
	operations := map[string]runir.Job{}
	for id, parents := range projection.Reduced {
		if id == githubFinalizerJobID || projection.Collectors[id] != nil || isGitHubExportJob(plan, id) {
			continue
		}
		// Non-stage operations are the bounded runner bootstrap jobs.
		operations[id] = runir.Job{Needs: parents, Condition: runir.AfterSuccess}
		layout.Bounds[id] = githubSupportJobTimeoutMinutes
	}
	for _, stage := range stages {
		operation := operations[stage.ID]
		operation.Condition = stage.executionCondition()
		operations[stage.ID] = operation
		if layout.Bounds[stage.ID], err = githubStageTimeoutMinutes(stage); err != nil {
			return nil, layout, err
		}
		permissions, err := githubStagePermissions(plan, stage)
		if err != nil {
			return nil, layout, err
		}
		if permissions["id-token"] == "write" {
			layout.Pinned[stage.ID] = true
		}
	}
	graph, err := runir.NewDAG(ctx, operations)
	return graph, layout, err
}

// A job that starts with its own source or producer runs after success. A
// terminal observation that is not in its producer's job stays unconditional.
func (stage githubStage) executionCondition() runir.Condition {
	if stage.DiskOutput != "" || githubProducerStage(stage) || stage.Nodes[0].Kind == NodeFetch {
		return runir.AfterSuccess
	}
	for _, node := range stage.Nodes {
		if node.Kind == NodeVerify {
			return runir.AfterCompletion
		}
	}
	return runir.AfterSuccess
}
