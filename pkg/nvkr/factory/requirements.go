// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/execution"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
)

const maxProducerTimeoutSeconds = 3600

func producerTimeoutOnly(r *execution.Requirements) bool {
	return r != nil && r.Resources == nil && r.AllowedHostPlatforms == nil && r.Capabilities == nil &&
		r.TimeoutSeconds > 0 && r.TimeoutSeconds <= maxProducerTimeoutSeconds
}

func timedBuild(instruction ir.Node) bool {
	return instruction.Kind == ir.KindBuild && instruction.BuilderType != ir.BuilderVMImage &&
		producerTimeoutOnly(instruction.Requirements) && instruction.ExecutionBinding != nil &&
		instruction.Requirements.TimeoutSeconds <= instruction.ExecutionBinding.Class.MaxTimeoutSeconds
}

// Local container builds can run under a different host architecture (e.g.
// Darwin). A wall-clock limit alone imposes no additional host constraint.
// Environment shape does not identify the route. Hosted admission rejects
// these builds independently, even without an explicit runner selection.
func localTimedBuild(plan *Plan, instruction ir.Node) bool {
	return allowsLocalBuildTimeout(plan) && timedBuild(instruction)
}

func allowsLocalBuildTimeout(plan *Plan) bool {
	env := &plan.Environment
	return env.GitLab == nil && env.Tekton == nil && env.GitHubARC == "" && len(env.GitHubRunners) == 0
}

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
func admitExecuteNodeRequirements(plan *Plan, nodeID string, local bool) error {
	const adapter = "factory execute-node"
	unpublished := plan.Qualification == TierStaticUnqualified && plan.Environment.Publication == nil && plan.Environment.Signing == nil
	mixed := hasLocalVMBuild(plan)
	if plan.Environment.GitHubARC != "" || !mixed || !unpublished && !localBootMock(plan) {
		if plan.Environment.GitHubARC != "" || len(plan.Environment.GitHubRunners) > 0 {
			return admitGitHubRequirements(plan, adapter)
		}
		// A local utility may see the owner's timed builds, but cannot
		// dispatch one. Mixed VM plans keep the narrower checks below.
		if local && !mixed && planNode(plan, nodeID).IRNode == "" {
			if err := admitSharedExecutionPolicy(plan, adapter); err != nil {
				return err
			}
			if err := rejectUnsupportedLocalPlanRequirements(plan, adapter); err != nil {
				return err
			}
		} else if err := admitSharedExecutionRequirements(plan, adapter); err != nil {
			return err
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

// rejectUnsupportedLocalPlanRequirements admits only executor-owned deadlines
// on ordinary builds. VM requirements still have to reach the dedicated
// single-use host-admission boundary. It grants no execution authority: the
// local VM dispatcher must still consume AdmitLocalVMBuild before resolving a
// driver or touching its toolchain.
func rejectUnsupportedLocalPlanRequirements(plan *Plan, adapter string) error {
	refuse := func(kind, name string) error {
		if !allowsLocalBuildTimeout(plan) {
			return e.New(e.CodeEngineCapability, "%s cannot enforce execution requirements for %s %q", adapter, kind, name)
		}
		return e.New(e.CodeEngineCapability,
			"%s cannot enforce execution requirements for %s %q; ordinary builds support only buildRequirements.timeoutSeconds from 1 to %d seconds within the bound class limit",
			adapter, kind, name, maxProducerTimeoutSeconds)
	}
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
			return refuse("node", node.ID)
		}
	}
	for _, build := range plan.Builds {
		selectedNodes := selected[build.Name]
		admitted := make(map[string]struct{})
		if build.Graph != nil {
			for _, node := range build.Graph.Nodes {
				if node.Kind != ir.KindBuild {
					continue
				}
				if _, ok := selectedNodes[node.ID]; !ok {
					continue
				}
				if node.BuilderType == ir.BuilderVMImage || localTimedBuild(plan, node) {
					admitted[node.Component] = struct{}{}
					continue
				}
				if node.Requirements != nil {
					return refuse("node", node.ID)
				}
			}
		}
		for _, component := range build.ResolvedComponents {
			if component.BuildRequirements == nil {
				continue
			}
			if _, ok := admitted[component.Name]; !ok {
				return refuse("component", component.Name)
			}
		}
	}
	return nil
}
