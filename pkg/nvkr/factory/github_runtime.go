// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"context"
	"os"
	"runtime"
	"time"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
)

// RunGitHubRuntime owns production, evidence and consumption in one native
// process. Downloaded result descriptions cannot restore runtime authority.
func RunGitHubRuntime(ctx context.Context, plan *Plan, stageID string, options GitHubStepOptions) (returnErr error) {
	if err := admitGitHubPlan(ctx, plan); err != nil {
		return err
	}
	for _, key := range []string{sourceTokenEnv, githubImageToken, "NVKR_CREDENTIAL", "ACTIONS_ID_TOKEN_REQUEST_TOKEN"} {
		if os.Getenv(key) != "" {
			return e.New(e.CodeEngineCapability, "runtime execution contains an unrelated credential")
		}
	}
	stages, _, err := githubStages(plan)
	if err != nil {
		return err
	}
	var stage githubStage
	for _, candidate := range stages {
		if candidate.ID == stageID && candidate.RuntimeGroup != "" {
			stage = candidate
		}
	}
	if stage.RuntimeGroup == "" || runtime.GOOS != "linux" || stage.RuntimeGroup != "linux/"+runtime.GOARCH {
		return e.New(e.CodeEngineCapability, "runtime execution requires its selected native Linux stage")
	}
	minutes, err := githubStageTimeoutMinutes(stage)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(minutes)*time.Minute)
	defer cancel()
	session, err := pipeline.NewNodeSession(ctx)
	if err != nil {
		return err
	}
	defer session.Close()
	digest, err := plan.IdentityDigest()
	if err != nil {
		return err
	}
	owner := &LocalRunResult{SchemaVersion: LocalRunSchemaVersion, Qualification: TierLocalExecution, PlanDigest: digest, Workspace: ".nvkr/factory"}
	defer func() {
		returnErr = joinFactoryCleanupError(returnErr, owner.Close(), "close runtime production owner")
	}()
	operations := newOperationSession(plan, operationPlacement{
		runtime: plan.Environment.RuntimeBinary(), jobs: 1, producer: session.ExecNode, owner: owner,
		launch: func(ctx context.Context, node Node) error { return launchGitHubUtility(ctx, plan, node, options) },
	}, options.Stdout, options.Stderr)
	for _, node := range stage.Nodes {
		nodeCtx, stop := context.WithTimeout(ctx, time.Duration(githubNodeTimeoutMinutes(node))*time.Minute)
		err := githubProgress(nodeCtx, options, githubNodeLabel(plan, node), githubNodeDetails(plan, node), func(_ *githubStepProgress) error {
			if _, internal := plan.internalToolForTarget(node.BuildTarget); !internal && node.IRNode == "" && node.Kind == NodeSBOM {
				return launchGitHubUtility(nodeCtx, plan, node, options)
			}
			return operations.dispatch(nodeCtx, plan, node)
		})
		stop()
		if err != nil {
			return err
		}
		owner.Nodes = append(owner.Nodes, LocalNodeResult{ID: node.ID, Kind: node.Kind, Status: "ok"})
	}
	return nil
}
