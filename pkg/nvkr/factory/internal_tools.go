// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"reflect"
	"runtime"
	"slices"

	authored "github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
)

// InternalToolPlan is a compiler-derived required use, never a delivery slot or
// execution capability. Consumer receipts authenticate the referenced results.
type InternalToolPlan struct {
	Name                  string `json:"name"`
	Platform              string `json:"platform"`
	Format                string `json:"format"`
	BuildTarget           string `json:"buildTarget"`
	BuildDigest           string `json:"buildDigest"`
	Component             string `json:"component"`
	ArtifactID            string `json:"artifactId"`
	ResultArtifactID      string `json:"resultArtifactId"`
	ObservationArtifactID string `json:"observationArtifactId"`
	SBOMArtifactID        string `json:"sbomArtifactId"`
}

func internalToolSelection(tool authored.InternalTool) authored.DefinitionOutput {
	// Authored names contain no slash. Aggregate delivery build names have the
	// distinct shape output/linux/arch, so neither can alias internal/name.
	return authored.DefinitionOutput{Name: "internal/" + tool.Name, Platform: tool.Platform,
		Catalog: tool.Catalog, Components: slices.Clone(tool.Components), Format: tool.Format}
}

// Evidence tools are Plan inputs, independent of the produced artifact's Build
// identity. Internal tools run on their native consumer host, which may differ
// from the Environment's ordinary utility platform.
func (plan Plan) sbomToolForBuild(target string) string {
	for _, tool := range plan.Definition.InternalTools {
		if internalToolSelection(tool).Name == target && tool.SBOMTool != "" {
			return tool.SBOMTool
		}
	}
	return plan.Definition.SBOMTool
}

func requiredInternalTools(definition authored.Definition, builds []BuildPlan) ([]InternalToolPlan, error) {
	var requirements []InternalToolPlan
	for _, tool := range definition.InternalTools {
		selection := internalToolSelection(tool)
		var selected *BuildPlan
		for i := range builds {
			if builds[i].Name == selection.Name {
				if selected != nil {
					return nil, e.New(e.CodePipelineDrift, "internal tool %q has repeated builds", tool.Name)
				}
				selected = &builds[i]
			}
		}
		if selected == nil || selected.Platform != tool.Platform || !slices.Equal(selected.Components, tool.Components) {
			return nil, e.New(e.CodePipelineDrift, "internal tool %q lacks its exact selected producer closure", tool.Name)
		}
		validate := pipeline.ValidateProducedExecutableProducer
		if tool.Format == authored.OutputOCI {
			validate = pipeline.ValidateProducedRuntimeProducer
		}
		if err := validate(selected.Graph, selected.BuildDigest, tool.Result); err != nil {
			return nil, err
		}
		requirements = append(requirements, InternalToolPlan{Name: tool.Name, Platform: tool.Platform, Format: tool.Format,
			BuildTarget: selection.Name, BuildDigest: selected.BuildDigest, Component: tool.Result,
			ArtifactID:            "artifact/" + selection.Name + "/" + tool.Result,
			ResultArtifactID:      "result/" + selection.Name + "/" + tool.Result,
			ObservationArtifactID: "observation/" + selection.Name, SBOMArtifactID: "sbom/" + selection.Name})
	}
	return requirements, nil
}

func (plan Plan) validateInternalToolPlans() error {
	expected, err := requiredInternalTools(plan.Definition, plan.Builds)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(plan.InternalTools, expected) {
		return e.New(e.CodePipelineDrift, "internal tool requirements differ from their exact Definition producer uses")
	}
	for _, tool := range expected {
		if !plan.usesProducedImage(tool.Name) {
			continue
		}
		for _, build := range plan.Builds {
			if build.Name == tool.BuildTarget {
				if err := pipeline.ValidateProducedImageProducer(build.Graph, build.BuildDigest, tool.Component); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func (tool InternalToolPlan) inputs() []string {
	return []string{tool.ArtifactID, tool.ResultArtifactID, tool.ObservationArtifactID, tool.SBOMArtifactID}
}

// internalToolInput separates a declared tool dependency from the consumer's
// own SBOM subjects. Foreign build results are not implicitly tool inputs.
func (plan *Plan) internalToolInput(node Node, artifact Artifact) bool {
	if artifact.BuildTarget == node.BuildTarget || !slices.Contains(node.Inputs, artifact.ID) {
		return false
	}
	for _, tool := range plan.InternalTools {
		if slices.Contains(node.InternalTools, tool.Name) && artifact.BuildTarget == tool.BuildTarget && slices.Contains(tool.inputs(), artifact.ID) {
			return true
		}
	}
	return false
}

func bindInternalToolUses(plan Plan, nodes map[string]Node, artifacts map[string]Artifact) error {
	used := map[string]bool{}
	tools := map[string]InternalToolPlan{}
	for _, tool := range plan.InternalTools {
		tools[tool.Name] = tool
	}
	for _, id := range sortedKeys(nodes) {
		node := nodes[id]
		if node.Kind == NodeBuild && node.IRNode != "" {
			_, instruction, err := plan.producerInstruction(node)
			if err != nil {
				return err
			}
			if runtime := instruction.ToolchainProducer; runtime != nil {
				tool, ok := tools[runtime.Name]
				if !ok || tool.Format != authored.OutputOCI || tool.Platform != instruction.Platform || tool.BuildDigest != runtime.BuildDigest || tool.Component != runtime.Component {
					return e.New(e.CodeEngineCapability, "producer %q lacks its exact native runtime", id)
				}
				for _, input := range tool.inputs() {
					if _, ok := artifacts[input]; !ok {
						return e.New(e.CodePipelineDrift, "runtime input %q is absent", input)
					}
				}
				node.Inputs = uniqueSorted(append(node.Inputs, tool.inputs()...))
				node.InternalTools = []string{tool.Name}
				nodes[id] = node
				used[tool.Name] = true
			}
		}
		if tool, ok := plan.runtimeToolForNode(node); ok {
			for _, input := range tool.inputs() {
				if _, exists := artifacts[input]; !exists {
					return e.New(e.CodePipelineDrift, "runtime tool %q lacks producer evidence input %q", tool.Name, input)
				}
			}
			node.Inputs = uniqueSorted(append(node.Inputs, tool.inputs()...))
			node.InternalTools = []string{tool.Name}
			nodes[id] = node
			used[tool.Name] = true
			continue
		}

	}
	for _, tool := range plan.InternalTools {
		if !used[tool.Name] {
			return e.New(e.CodeInvalidCatalog, "internal tool %q has no selected consumer", tool.Name)
		}
	}
	return nil
}

// Current execution support keeps production, evidence and inspection in one
// native hosted owner. Other consumers and cross-job capability restoration
// remain closed; ordinary fetch and scanner acquisition may precede that group.
func admitInternalToolExecution(plan *Plan) error {
	return admitInternalToolOperations(plan, internalToolDiskOutput)
}

// A local Run is itself the one original owner of its in-Run tools; its whole
// Plan passed admitLocalInternalTools. Its operations therefore bind each tool
// to its exact consumers without requiring a hosted grouped executor.
func admitLocalInternalToolExecution(plan *Plan) error {
	return admitInternalToolOperations(plan, internalToolOutput)
}

func admitInternalToolOperations(plan *Plan, output func(*Plan, InternalToolPlan) (string, error)) error {
	if _, err := runtimeGroupTargets(plan); err != nil {
		return err
	}
	for _, tool := range plan.InternalTools {
		if !plan.usesProducedImage(tool.Name) {
			continue
		}
		_, err := output(plan, tool)
		if err != nil {
			return err
		}
		if tool.Format == authored.OutputOCI {
			continue // Group admission above binds every native runtime consumer.
		}
		return e.New(e.CodeEngineCapability, "internal tool execution requires an in-Run OCI runtime")

	}
	return nil
}

// Local runtime production uses the same original owner as hosted groups and
// requires the native Linux host. Darwin diagnostics replace these selections
// through the explicit local toolchain preparation before execution.
func admitLocalInternalTools(plan *Plan) error {
	return admitLocalInternalToolsFor(plan, nil)
}

func admitLocalInternalToolsFor(plan *Plan, selection *localNativeSelection) error {
	if err := admitLocalInternalToolCapabilities(plan, selection); err != nil {
		return err
	}
	producers := artifactProducers(plan.Graph.Artifacts)
	for _, tool := range plan.InternalTools {
		if !selection.includes(producers[tool.ArtifactID]) {
			continue
		}
		if runtime.GOOS != "linux" || tool.Platform != "linux/"+runtime.GOARCH {
			return e.New(e.CodeEngineCapability, "runtime producer %q requires native host %s%s", tool.Name, tool.Platform, nativeSelectionHintFor(plan, runtime.GOOS+"/"+runtime.GOARCH))
		}
	}
	return nil
}

// Static capability admission is shared by whole-Plan preparation and selected
// execution. It reads declared requirements without probing the invoking host.
func admitLocalInternalToolCapabilities(plan *Plan, selection *localNativeSelection) error {
	if err := admitRuntimeImageRuntimeFor(plan, selection); err != nil {
		return err
	}
	producers := artifactProducers(plan.Graph.Artifacts)
	for _, tool := range plan.InternalTools {
		if !selection.includes(producers[tool.ArtifactID]) {
			continue
		}
		if tool.Format != authored.OutputOCI {
			return e.New(e.CodeEngineCapability, "local in-Run runtimes require native Linux OCI production")
		}
		if !plan.usesProducedImage(tool.Name) {
			continue
		}
		if _, err := internalToolOutput(plan, tool); err != nil {
			return err
		}
	}
	return nil
}
