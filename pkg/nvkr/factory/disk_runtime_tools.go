// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"context"
	"maps"
	"slices"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
)

// Retain only bindings obtained from successful, original disk completions.
// The returned values describe the runtime; they cannot authorize another use.
func (owner *LocalRunResult) diskRuntimeObservations(ctx context.Context, plan *Plan) (map[string]pipeline.ProducedImageBinding, error) {
	if ctx == nil || plan == nil {
		return nil, e.New(e.CodeUsage, "disk runtime readback requires context and Plan")
	}
	var bindings map[string]pipeline.ProducedImageBinding
	for _, output := range plan.LifecycleOutputs {
		if output.Kind != definition.OutputDiskImage {
			continue
		}
		_, result, err := owner.inspectDiskLifecycleMetadata(ctx, plan, output)
		if err != nil {
			return nil, err
		}
		if result.RuntimeImage != nil {
			if bindings == nil {
				bindings = make(map[string]pipeline.ProducedImageBinding)
			}
			bindings[output.Name] = *result.RuntimeImage
		}
	}
	return bindings, nil
}

func admitRuntimeImageRuntime(plan *Plan) error {
	return admitRuntimeImageRuntimeFor(plan, nil)
}

func admitRuntimeImageRuntimeFor(plan *Plan, selection *localNativeSelection) error {
	producers := artifactProducers(plan.Graph.Artifacts)
	for _, tool := range plan.InternalTools {
		if !selection.includes(producers[tool.ArtifactID]) {
			continue
		}
		if tool.Format == definition.OutputOCI && plan.usesProducedImage(tool.Name) && plan.Environment.RuntimeBinary() != "docker" {
			return e.New(e.CodeEngineCapability, "in-Run runtime images require the job's Docker daemon")
		}
	}
	return nil
}

// Runtime tool selection is a Definition build input. Both compilation and
// restored-Plan validation derive it before hashing the logical consumer Build.
func outputRuntimeTools(output definition.DefinitionOutput, tools []InternalToolPlan) (map[string]ir.ProducedToolchain, error) {
	result := make(map[string]ir.ProducedToolchain)
	owners := make(map[ir.ProducedToolchain]string)
	for _, component := range slices.Sorted(maps.Keys(output.RuntimeTools)) {
		name := output.RuntimeTools[component]
		found := false
		for _, tool := range tools {
			if tool.Name != name {
				continue
			}
			if tool.Format != definition.OutputOCI || tool.Platform != output.Platform || output.Format != definition.OutputDiskImage {
				return nil, e.New(e.CodeEngineCapability, "runtime tool %q has no exact native OCI producer", name)
			}
			binding := ir.ProducedToolchain{BuildDigest: tool.BuildDigest, Component: tool.Component}
			// Fetch nodes sharing one logical vendor identity cannot select two
			// original production owners. Equal Build identities do not authorize
			// substituting a separately named runtime from this Run.
			if previous, ok := owners[binding]; ok && previous != name {
				return nil, e.New(e.CodeEngineCapability, "runtime tools %q and %q select the same logical producer for output %q; use one exact runtime name", previous, name, output.Name)
			}
			owners[binding] = name
			result[component] = binding
			found = true
		}
		if !found {
			return nil, e.New(e.CodeEngineCapability, "runtime tool %q lacks its producer", name)
		}
	}
	return result, nil
}

func (plan Plan) runtimeToolForNode(node Node) (InternalToolPlan, bool) {
	if node.Kind == NodeSBOM && plan.debianPublicationTarget(node.BuildTarget) && plan.Definition.SBOMTool != "" {
		profile := plan.Environment.PackageInspectionProfiles[node.Platform]
		for _, tool := range plan.InternalTools {
			if tool.Name == profile.RuntimeTool && tool.Format == definition.OutputOCI && tool.Platform == node.Platform {
				return tool, true
			}
		}
		return InternalToolPlan{}, false
	}
	if (node.Kind != NodeBuild && node.Kind != NodeFetch) || node.IRNode == "" {
		return InternalToolPlan{}, false
	}
	_, instruction, err := plan.producerInstruction(node)
	if err != nil || instruction.ProducedToolchain == nil {
		return InternalToolPlan{}, false
	}
	for _, output := range plan.Definition.Outputs {
		if output.Name != node.BuildTarget {
			continue
		}
		name := output.RuntimeTools[instruction.Component]
		if instruction.Kind == ir.KindFetch {
			name = ""
			for _, candidate := range output.RuntimeTools {
				for _, tool := range plan.InternalTools {
					if tool.Name == candidate && tool.BuildDigest == instruction.ProducedToolchain.BuildDigest && tool.Component == instruction.ProducedToolchain.Component {
						if name != "" && name != candidate {
							return InternalToolPlan{}, false
						}
						name = candidate
					}
				}
			}
		}
		for _, tool := range plan.InternalTools {
			if tool.Name == name && tool.Format == definition.OutputOCI && tool.BuildDigest == instruction.ProducedToolchain.BuildDigest && tool.Component == instruction.ProducedToolchain.Component && tool.Platform == instruction.ToolchainPlatform {
				return tool, true
			}
		}
	}
	return InternalToolPlan{}, false
}

// Disk and package-inspection runtimes retain their original Docker image owner.
// Management producers use the separate native runtime receipt contract.
func (plan Plan) usesProducedImage(name string) bool {
	for _, output := range plan.Definition.Outputs {
		for _, selected := range output.RuntimeTools {
			if selected == name {
				return true
			}
		}
	}
	for _, profile := range plan.Environment.PackageInspectionProfiles {
		if profile.RuntimeTool == name {
			return true
		}
	}
	return false
}
