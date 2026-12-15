// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/execution"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
)

func rejectUnsupportedNodeRequirements(node Node, adapter string) error {
	if node.Requirements == nil {
		return nil
	}
	return e.New(e.CodeEngineCapability,
		"%s cannot enforce execution requirements for node %q", adapter, node.ID)
}

// Offline non-disk utilities need no VM capability. A local mixed Plan retains
// its VM request, but only the original Run owner may consume its admission and
// held disk. Admit the complete local description without granting that child
// helper a producer, disk observation, publication or signing route.
func admitExecuteNodeRequirements(plan *Plan, nodeID string) error {
	const adapter = "factory execute-node"
	unpublished := plan.Qualification == TierStaticUnqualified && plan.Environment.Publication == nil && plan.Environment.Signing == nil
	if plan.Environment.GitHubARC != "" || !hasLocalVMBuild(plan) || !unpublished && !localBootMock(plan) {
		if plan.Environment.GitHubARC != "" || len(plan.Environment.GitHubRunners) > 0 {
			return admitGitHubRequirements(plan, adapter)
		}
		if hasLocalVMBuild(plan) {
			if err := admitSharedExecutionRequirements(plan, adapter); err != nil {
				return err
			}
		} else {
			if err := admitSharedRuntimeRequirements(plan, adapter); err != nil {
				return err
			}
			if err := rejectUnsupportedLocalPlanRequirements(plan, adapter); err != nil {
				return err
			}
		}
		_, err := plan.imageUses("local")
		return err
	}
	nodes, artifacts := planIndex(plan)
	node, ok := nodes[nodeID]
	if !ok {
		return e.New(e.CodeInvalidCatalog, "factory plan has no node %q", nodeID)
	}
	// A mock-disk Run also admits its networked publication operations; producers
	// and disk operations stay with the Run owner.
	mock := localBootMock(plan)
	if node.IRNode != "" || node.Network != ir.NetworkNone && !mock || node.Requirements != nil ||
		node.ExecutionBinding != nil || plan.hasCompiledDiskTarget(node.BuildTarget, artifacts) {
		return e.New(e.CodeEngineCapability, "%s mixed local utility admission excludes producers, disks, network utility nodes and execution-bound nodes: %q", adapter, nodeID)
	}
	switch node.Kind {
	case NodeVerify, NodeSBOM:
	case NodePackage:
		// A mock-disk Run also packages its non-disk output-local publications here.
		publication := localBootMock(plan) && node.PackageKind == PackageOCI
		if node.PackageKind != PackageBinaryBundle && node.PackageKind != PackageImage && !publication &&
			node.PackageKind != PackageHelm && node.PackageKind != PackageBundle && node.PackageKind != PackageAPT {
			return e.New(e.CodeEngineCapability, "%s cannot package disk or release output %q", adapter, nodeID)
		}
	default:
		if !mock {
			return e.New(e.CodeEngineCapability, "%s cannot execute mixed-Plan operation %q", adapter, nodeID)
		}
	}
	if plan.Environment.GitHubDevelopment || len(plan.Environment.SourceAccess) != 0 || len(plan.Environment.GitHubDispatchBranches) != 0 {
		return e.New(e.CodeEngineCapability, "%s local utilities cannot admit hosted credentials or dispatch policy", adapter)
	}
	if err := rejectUnsupportedLocalPlanRequirements(plan, adapter); err != nil {
		return err
	}
	if err := validateVMDriverPlan(plan); err != nil {
		return err
	}
	_, err := plan.imageUses("local")
	return err
}

func rejectUnsupportedPlanRequirements(plan *Plan, adapter string) error {
	selected := make(map[string]map[string]struct{})
	for _, node := range plan.Graph.Nodes {
		if err := rejectUnsupportedNodeRequirements(node, adapter); err != nil {
			return err
		}
		if node.Kind == NodeBuild {
			if selected[node.BuildTarget] == nil {
				selected[node.BuildTarget] = make(map[string]struct{})
			}
			selected[node.BuildTarget][node.IRNode] = struct{}{}
		}
	}
	for _, build := range plan.Builds {
		for _, component := range build.ResolvedComponents {
			if component.BuildRequirements != nil {
				return e.New(e.CodeEngineCapability,
					"%s cannot enforce execution requirements for component %q", adapter, component.Name)
			}
		}
		selectedNodes := selected[build.Name]
		if len(selectedNodes) == 0 || build.Graph == nil {
			continue
		}
		for _, node := range build.Graph.Nodes {
			if node.Kind != ir.KindBuild {
				continue
			}
			if _, ok := selectedNodes[node.ID]; !ok {
				continue
			}
			if node.Requirements != nil {
				return e.New(e.CodeEngineCapability,
					"%s cannot enforce execution requirements for node %q", adapter, node.ID)
			}
		}
	}
	return nil
}

// rejectUnsupportedLocalPlanRequirements keeps ordinary requirement-bearing
// nodes closed except unbound timeout-only producers (enforced by pipeline.ExecNode),
// while allowing vm-image requirements to reach the dedicated
// single-use host-admission boundary. It grants no execution authority: the
// local VM dispatcher must still consume AdmitLocalVMBuild before resolving a
// driver or touching its toolchain.
func rejectUnsupportedLocalPlanRequirements(plan *Plan, adapter string) error {
	selected := make(map[string]map[string]struct{})
	for _, node := range plan.Graph.Nodes {
		if node.Kind == NodeBuild {
			if selected[node.BuildTarget] == nil {
				selected[node.BuildTarget] = make(map[string]struct{})
			}
			selected[node.BuildTarget][node.IRNode] = struct{}{}
		}
		if node.Requirements == nil {
			continue
		}
		_, instruction, err := plan.producerInstruction(node)
		if err != nil || instruction.BuilderType != ir.BuilderVMImage {
			return e.New(e.CodeEngineCapability,
				"%s cannot enforce execution requirements for node %q", adapter, node.ID)
		}
	}
	for _, build := range plan.Builds {
		requests := make(map[string]*execution.Requirements, len(build.ResolvedComponents))
		for _, component := range build.ResolvedComponents {
			requests[component.Name] = component.BuildRequirements
		}
		selectedNodes := selected[build.Name]
		vmComponents := make(map[string]struct{})
		if build.Graph != nil {
			for _, node := range build.Graph.Nodes {
				if node.Kind != ir.KindBuild {
					continue
				}
				if _, ok := selectedNodes[node.ID]; !ok {
					continue
				}
				if node.BuilderType == ir.BuilderVMImage {
					vmComponents[node.Component] = struct{}{}
					continue
				}
				if (node.Requirements != nil || node.ExecutionBinding != nil) &&
					!(producerTimeoutOnly(node.Requirements) && node.ExecutionBinding == nil &&
						execution.Equal(node.Requirements, requests[node.Component])) {
					return e.New(e.CodeEngineCapability,
						"%s cannot enforce execution requirements for node %q", adapter, node.ID)
				}
			}
		}
		for _, component := range build.ResolvedComponents {
			if component.BuildRequirements == nil || producerTimeoutOnly(component.BuildRequirements) {
				continue
			}
			if _, ok := vmComponents[component.Name]; !ok {
				return e.New(e.CodeEngineCapability,
					"%s cannot enforce execution requirements for component %q", adapter, component.Name)
			}
		}
	}
	return nil
}
