// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"context"
	"maps"
	"slices"
	"strings"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
)

func (owner *LocalRunResult) retainInternalRuntime(ctx context.Context, plan *Plan, selected InternalToolPlan, produced *pipeline.ProducedRuntime) error {
	if err := owner.admitInternalExecutable(ctx, plan, selected); err != nil {
		return err
	}
	binding, err := produced.BindingContext(ctx)
	if err != nil {
		return err
	}
	if selected.Format != "oci" || plan.usesProducedImage(selected.Name) || binding.BuildDigest != selected.BuildDigest || binding.Component != selected.Component || binding.Platform != selected.Platform {
		return e.New(e.CodeVerifyFailed, "runtime differs from its selected producer")
	}
	owner.diskMu.Lock()
	defer owner.diskMu.Unlock()
	if owner.diskClosed || owner.diskClosing || owner.internalRuntimes[selected.Name] != nil || owner.internalImages[selected.Name] != nil || owner.internalExecutables[selected.Name] != nil {
		return e.New(e.CodeGateUnmet, "runtime production owner is closed or already populated")
	}
	if owner.internalRuntimes == nil {
		owner.internalRuntimes = map[string]*pipeline.ProducedRuntime{}
	}
	owner.internalRuntimes[selected.Name] = produced
	return nil
}

func (owner *LocalRunResult) borrowInternalRuntime(ctx context.Context, plan *Plan, consumer Node, selected *ir.RuntimeProducer) (*pipeline.ProducedRuntime, error) {
	if owner == nil || plan == nil || selected == nil {
		return nil, e.New(e.CodeGateUnmet, "runtime consumption requires its original Run")
	}
	identity, err := plan.IdentityDigest()
	if err != nil {
		return nil, err
	}
	if identity != owner.PlanDigest || len(consumer.InternalTools) != 1 || consumer.InternalTools[0] != selected.Name {
		return nil, e.New(e.CodeVerifyFailed, "runtime consumer differs from its Plan")
	}
	var tool InternalToolPlan
	for _, candidate := range plan.InternalTools {
		if candidate.Name == selected.Name {
			tool = candidate
		}
	}
	if tool.Name == "" || tool.Format != "oci" || tool.BuildDigest != selected.BuildDigest || tool.Platform != selected.Platform || tool.Component != selected.Component {
		return nil, e.New(e.CodeVerifyFailed, "runtime consumer changes its internal producer")
	}
	owner.diskMu.Lock()
	closed := owner.diskClosed || owner.diskClosing
	produced := owner.internalRuntimes[tool.Name]
	evidence := maps.Clone(owner.internalToolEvidence[tool.Name])
	owner.diskMu.Unlock()
	if closed || produced == nil {
		return nil, e.New(e.CodeGateUnmet, "runtime consumer has no original production")
	}
	binding, err := produced.BindingContext(ctx)
	if err != nil {
		return nil, err
	}
	if binding.BuildDigest != tool.BuildDigest || binding.Component != tool.Component || binding.Platform != tool.Platform {
		return nil, e.New(e.CodeVerifyFailed, "runtime receipt belongs to another producer")
	}
	nodes, artifacts := planIndex(plan)
	recorded, err := readProducerResult(ctx, artifacts[tool.ResultArtifactID].Path)
	if err != nil {
		return nil, err
	}
	if err := produced.AuthenticateResultContext(ctx, recorded); err != nil {
		return nil, err
	}
	for _, id := range []string{tool.ObservationArtifactID, tool.SBOMArtifactID} {
		artifact := artifacts[id]
		node := nodes[artifact.Producer]
		if evidence[node.Kind] == "" {
			return nil, e.New(e.CodeProvenanceMissing, "runtime evidence has not completed")
		}
		if err := validateInternalToolEvidence(ctx, plan, tool, node, artifacts); err != nil {
			return nil, err
		}
		digest, err := digestFactoryPath(ctx, artifact.Path)
		if err != nil {
			return nil, err
		}
		if digest != evidence[node.Kind] {
			return nil, e.New(e.CodeVerifyFailed, "runtime evidence changed after completion")
		}
	}
	return produced, nil
}

// Runtime producers have no runtime-producer dependencies. This narrow admission
// keeps construction inputs pinned and rejects recursive bootstrap requirements.
func runtimeProducerSelections(definition definition.Definition, builds []BuildPlan) (map[string]ir.RuntimeProducer, error) {
	result := map[string]ir.RuntimeProducer{}
	for _, tool := range definition.InternalTools {
		if tool.Format != "oci" {
			continue
		}
		var selected *BuildPlan
		for i := range builds {
			if builds[i].Name == internalToolSelection(tool).Name {
				if selected != nil {
					return nil, e.New(e.CodePipelineDrift, "ambiguous internal runtime build")
				}
				selected = &builds[i]
			}
		}
		if selected == nil || selected.Platform != tool.Platform {
			return nil, e.New(e.CodeEngineCapability, "internal runtime %q lacks its native build", tool.Name)
		}
		if err := pipeline.ValidateProducedRuntimeProducer(selected.Graph, selected.BuildDigest, tool.Result); err != nil {
			return nil, err
		}
		for _, node := range selected.Graph.Nodes {
			if node.ToolchainProducer != nil || node.ProducedToolchain != nil {
				return nil, e.New(e.CodeEngineCapability, "runtime construction cannot consume another Run-built runtime")
			}
		}
		result[tool.Name] = ir.RuntimeProducer{Name: tool.Name, BuildDigest: selected.BuildDigest, Component: tool.Result, Platform: tool.Platform}
	}
	return result, nil
}

// Each runtime stays on one native host with all its consumers. Fetch and
// tool acquisition remain independent inputs; no receipt crosses a job.
func runtimeGroupTargets(plan *Plan) (map[string]string, error) {
	targets := map[string]string{}
	for _, tool := range plan.InternalTools {
		if tool.Format != "oci" || plan.usesProducedImage(tool.Name) {
			continue
		}
		if plan.Environment.Tekton != nil {
			return nil, e.New(e.CodeEngineCapability, "Run-built runtimes require local or generic native GitHub execution")
		}
		targets[tool.BuildTarget] = tool.Platform
		used := false
		for _, node := range plan.Graph.Nodes {
			if !slices.Contains(node.InternalTools, tool.Name) {
				continue
			}
			_, producer, err := plan.producerInstruction(node)
			if err != nil {
				return nil, err
			}
			if node.Kind != NodeBuild || producer.Platform != tool.Platform || (producer.BuilderType != ir.BuilderPinnedTool && producer.BuilderType != ir.BuilderOCIHermetic) || producer.ToolchainProducer == nil || producer.ToolchainProducer.Name != tool.Name {
				return nil, e.New(e.CodeEngineCapability, "runtime requires an exact native consumer")
			}
			targets[node.BuildTarget] = tool.Platform
			used = true
		}
		if !used {
			return nil, e.New(e.CodeEngineCapability, "runtime has no admitted consumer")
		}
	}
	return targets, nil
}

// Runtime consumers select their exact producer by name. Only internal/name
// denotes a tool producer; internal/linux/arch is an aggregate output child.
func runtimeOwnerName(node Node, targets map[string]string) (string, error) {
	platform := targets[node.BuildTarget]
	if node.Kind == NodeFetch || platform == "" {
		return "", nil
	}
	if len(node.InternalTools) != 0 {
		name := node.InternalTools[0]
		if len(node.InternalTools) != 1 || name == "" || strings.Contains(name, "/") || targets["internal/"+name] != platform {
			return "", e.New(e.CodeEngineCapability, "runtime consumer %q requires one exact native owner", node.ID)
		}
		return name, nil
	}
	if name, internal := strings.CutPrefix(node.BuildTarget, "internal/"); internal && !strings.Contains(name, "/") {
		return name, nil
	}
	return "", nil
}

// The platform closure includes intervening operations so no dependency
// leaves and reenters a job. Keep the exact owner of each receipt-bound
// operation separately in case the platform needs more than one job.
func runtimeGroupClosure(ordered []Node, targets map[string]string) (map[string]string, map[string]string, error) {
	groups, platforms, producers := map[string]string{}, map[string]bool{}, map[string]string{}
	owners := map[string]string{}
	for _, node := range ordered {
		owner, err := runtimeOwnerName(node, targets)
		if err != nil {
			return nil, nil, err
		}
		if owner != "" {
			owners[node.ID] = owner
			group := targets[node.BuildTarget]
			groups[node.ID], platforms[group] = group, true
		}
		for _, output := range node.Outputs {
			producers[output] = node.ID
		}
	}
	for _, platform := range sortedKeys(platforms) {
		after, before := map[string]bool{}, map[string]bool{}
		for _, node := range ordered {
			after[node.ID] = groups[node.ID] == platform
			for _, input := range node.Inputs {
				after[node.ID] = after[node.ID] || after[producers[input]]
			}
		}
		for i := len(ordered) - 1; i >= 0; i-- {
			node := ordered[i]
			before[node.ID] = before[node.ID] || groups[node.ID] == platform
			if before[node.ID] {
				for _, input := range node.Inputs {
					before[producers[input]] = true
				}
			}
		}
		for _, node := range ordered {
			if !before[node.ID] || !after[node.ID] {
				continue
			}
			if previous := groups[node.ID]; previous != "" && previous != platform {
				return nil, nil, e.New(e.CodeEngineCapability, "runtime groups require incompatible native owners")
			}
			groups[node.ID] = platform
		}
	}
	return groups, owners, nil
}
