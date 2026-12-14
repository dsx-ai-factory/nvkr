// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"context"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
)

// Package evidence retains runtime production and its consumer in one native
// job. The original image capability never crosses the artifact transport.
func runGitHubPackageScan(ctx context.Context, plan *Plan, stage githubStage, options GitHubStepOptions) (returnErr error) {
	if _, err := debianPublicationInspectionProfile(plan); err != nil {
		return err
	}
	identity, err := plan.IdentityDigest()
	if err != nil {
		return err
	}
	owner := &LocalRunResult{SchemaVersion: LocalRunSchemaVersion, Qualification: TierLocalExecution, PlanDigest: identity, Workspace: ".nvkr/factory"}
	defer func() { returnErr = joinFactoryCleanupError(returnErr, owner.Close(), "close package runtime owner") }()
	session, err := pipeline.NewNodeSession(ctx)
	if err != nil {
		return err
	}
	defer session.Close()
	operations := newOperationSession(plan, operationPlacement{runtime: plan.Environment.RuntimeBinary(), jobs: 1,
		producer: session.ExecNode, owner: owner,
		launch: func(ctx context.Context, node Node) error {
			return launchGitHubUtilityOwned(ctx, plan, node, options, owner)
		},
	}, options.Stdout, options.Stderr)
	for _, node := range stage.Nodes {
		if node.Platform != stage.Nodes[0].Platform {
			return e.New(e.CodeEngineCapability, "package runtime group changes native platform")
		}
		err := githubProgress(ctx, options, githubNodeLabel(plan, node), githubNodeDetails(plan, node), func(_ *githubStepProgress) error {
			if _, internal := plan.internalToolForTarget(node.BuildTarget); !internal && node.Kind == NodeSBOM {
				if err := launchGitHubUtilityOwned(ctx, plan, node, options, owner); err != nil {
					return err
				}
				return owner.recordPackageRuntimeUse(ctx, plan, node)
			}
			return operations.dispatch(ctx, plan, node)
		})
		if err != nil {
			return err
		}
		owner.Nodes = append(owner.Nodes, LocalNodeResult{ID: node.ID, Kind: node.Kind, Status: "ok"})
	}
	return nil
}
