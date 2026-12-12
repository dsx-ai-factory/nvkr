// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"context"
	"runtime"

	authored "github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
)

// CheckNodePlatform is a standalone diagnostic facade that revalidates the Plan
// and selected operation and checks its native helper, daemon and pinned container.
// Generated CI uses executeGitHubNode, which calls checkNodeContainerPlatform on
// the host before launching a utility container without daemon access. These are
// point-in-time capability checks, not qualified runtime receipts or substitutes
// for ExecuteNode validation.
func CheckNodePlatform(ctx context.Context, plan *Plan, nodeID string) error {
	return checkNodePlatform(ctx, plan, nodeID, runtime.GOOS+"/"+runtime.GOARCH, pipeline.CheckContainerPlatform)
}

type containerPlatformCheck func(context.Context, string, string, string, ...pipeline.ImageAccess) error

func checkNodePlatform(ctx context.Context, plan *Plan, nodeID, observed string, check containerPlatformCheck) error {
	node, err := admitExecutionNode(ctx, plan, nodeID)
	if err != nil {
		return err
	}
	if len(plan.Environment.GitHubRunners) == 0 {
		return e.New(e.CodeEngineCapability, "node platform admission requires explicit native GitHub routes")
	}
	if err := admitGitHubNodePlatform(plan, node, observed); err != nil {
		return err
	}
	return checkNodeContainerPlatform(ctx, plan, node, check)
}

func checkNodeContainerPlatform(ctx context.Context, plan *Plan, node Node, check containerPlatformCheck) error {
	execution, err := plan.GitHubExecutionFor(node)
	if err != nil {
		return err
	}
	if execution.Container == "" {
		return nil
	}
	access, err := plan.runtimeImageAccess(node, "github")
	if err != nil {
		return err
	}
	return check(ctx, plan.Environment.RuntimeBinary(), execution.Container, execution.Platform, access)
}

func admitExecutionNode(ctx context.Context, plan *Plan, nodeID string) (Node, error) {
	if ctx == nil {
		return Node{}, e.New(e.CodeUsage, "factory node execution requires a context")
	}
	if err := ctx.Err(); err != nil {
		return Node{}, e.Wrap(e.CodeTimeout, err, "factory node execution canceled")
	}
	if plan == nil {
		return Node{}, e.New(e.CodeUsage, "factory node execution requires a plan")
	}
	if err := plan.Validate(); err != nil {
		return Node{}, err
	}
	if err := admitBootPublicationRoute(plan); err != nil {
		return Node{}, err
	}
	if IsBootPublicationNode(plan, nodeID) {
		return Node{}, e.New(e.CodeEngineCapability, "selective boot phase %q runs only through its lifecycle publisher", nodeID)
	}
	admitTools := admitInternalToolExecution
	if hasLocalVMBuild(plan) && plan.Qualification == TierStaticUnqualified &&
		plan.Environment.Publication == nil && plan.Environment.Signing == nil &&
		plan.Environment.GitHubARC == "" && len(plan.Environment.GitHubRunners) == 0 && plan.Environment.Tekton == nil {
		// Only descriptions cross into the offline utility child. The existing
		// mixed-Plan gate below excludes producers, disks and execution bindings;
		// evidence completion still requires the original local Run owner.
		admitTools = func(plan *Plan) error { return admitInternalToolGroups(plan, internalToolOutput) }
	}
	if err := admitTools(plan); err != nil {
		return Node{}, err
	}
	if err := admitRuntimeSourcesExecution(plan); err != nil {
		return Node{}, err
	}
	if err := admitDevelopmentHostedContext(plan); err != nil {
		return Node{}, err
	}
	if err := rejectUnsupportedRuntimeStorage(plan, "factory execute-node"); err != nil {
		return Node{}, err
	}
	if err := admitExecuteNodeRequirements(plan, nodeID); err != nil {
		return Node{}, err
	}
	for _, node := range plan.Graph.Nodes {
		if node.ID == nodeID {
			for _, output := range plan.Definition.Outputs {
				if output.Name == node.BuildTarget && output.Format == authored.OutputDebianPackage && !plan.debianPublicationTarget(output.Name) {
					return Node{}, e.New(e.CodeEngineCapability, "raw Debian output operations require local lifecycle execution")
				}
			}
			return node, nil
		}
	}
	return Node{}, e.New(e.CodeInvalidCatalog, "factory plan has no node %q", nodeID)
}
