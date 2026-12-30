// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"context"
	"io"
	"runtime"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
)

// ComputeInternalToolSBOM computes descriptions in the selected offline utility
// container. It cannot restore production, retain completion, or consume a tool.
// The original grouped Run admits the launch and records validated completion
// only after this child returns successfully. local is set when that Run is a
// local Run.
func ComputeInternalToolSBOM(ctx context.Context, plan *Plan, nodeID string, local bool, stdout io.Writer) error {
	node, err := admitExecutionNode(ctx, plan, nodeID, local)
	if err != nil {
		return err
	}
	if err := validateInternalToolSBOMNode(plan, node); err != nil {
		return err
	}
	if err := admitInternalToolSBOMPlatform(node, runtime.GOOS+"/"+runtime.GOARCH); err != nil {
		return err
	}
	_, artifacts := planIndex(plan)
	return executeSBOM(ctx, plan, node, artifacts, stdout)
}

// The owning Run admits its transport. This offline child checks the utility's
// exact native platform, independent of any hosted runner labels in the Plan.
func admitInternalToolSBOMPlatform(node Node, observed string) error {
	if (node.Platform != "linux/amd64" && node.Platform != "linux/arm64") || observed != node.Platform {
		return e.New(e.CodeEngineCapability, "internal tool SBOM %q requires native helper platform %s; observed %s", node.ID, node.Platform, observed)
	}
	return nil
}

func validateInternalToolSBOMNode(plan *Plan, node Node) error {
	tool, internal := plan.internalToolForTarget(node.BuildTarget)
	if !internal || node.Kind != NodeSBOM || node.IRNode != "" || node.ExecutionBinding != nil ||
		node.Container == "" || node.Network != ir.NetworkNone || len(node.Outputs) != 1 || node.Outputs[0] != tool.SBOMArtifactID {
		return e.New(e.CodeEngineCapability, "internal tool SBOM requires its exact selected offline utility")
	}
	return nil
}
