// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"context"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
)

// Local and hosted execution use this same operation. The Plan selects the exact
// instruction, workspace and result slot; pipeline owns launching and collecting it.
func executeProducer(ctx context.Context, plan *Plan, node Node, runtime string, jobs int, stdout, stderr io.Writer,
	run func(ir.Node, pipeline.RunOptions) (*pipeline.ArtifactResult, error), owner *LocalRunResult) error {
	return executeProducerWithRuntime(ctx, plan, node, runtime, jobs, stdout, stderr, run, owner, producerRuntimeAccess{
		loadImage: owner.loadProducerImage, holdWorkspace: pipeline.HoldSourceWorkspace,
		admitNested: admitProducerNestedBuild, produceImage: (pipeline.Local{}).ExecuteProducedImage,
		produceRuntime:    (pipeline.Local{}).ExecuteProducedRuntime,
		produceExecutable: (pipeline.Local{}).ExecuteProducedExecutable,
	})
}

// Private dependencies let deadline tests reach source and tool admission without
// fabricating a ProducedImage or requiring a native BuildKit daemon.
type producerRuntimeAccess struct {
	loadImage         func(context.Context, *Plan, string, string) (*pipeline.ProducedImage, error)
	holdWorkspace     func(context.Context) (*pipeline.SourceWorkspace, error)
	admitNested       func(context.Context, *Plan, BuildPlan, ir.Node, string, pipeline.ImageAccess) (*pipeline.NestedBuildAdmission, error)
	produceImage      func(*ir.Graph, string, string, pipeline.RunOptions) (*pipeline.ArtifactResult, *pipeline.ProducedImage, error)
	produceRuntime    func(*ir.Graph, string, string, pipeline.RunOptions) (*pipeline.ArtifactResult, *pipeline.ProducedRuntime, error)
	produceExecutable func(*ir.Graph, string, string, pipeline.RunOptions) (*pipeline.ArtifactResult, *pipeline.ProducedExecutable, error)
}

// All internal launchers receive the same execution view. The original Plan
// graph is not available here to accidentally restore consumed requirements.
func (access producerRuntimeAccess) launchTool(tool InternalToolPlan, imageUse bool, graph *ir.Graph, opts pipeline.RunOptions) (
	result *pipeline.ArtifactResult, image *pipeline.ProducedImage, runtime *pipeline.ProducedRuntime, executable *pipeline.ProducedExecutable, err error,
) {
	switch tool.Format {
	case definition.OutputExecutable:
		result, executable, err = access.produceExecutable(graph, tool.BuildDigest, tool.Component, opts)
	case definition.OutputOCI:
		if imageUse {
			result, image, err = access.produceImage(graph, tool.BuildDigest, tool.Component, opts)
		} else {
			result, runtime, err = access.produceRuntime(graph, tool.BuildDigest, tool.Component, opts)
		}
	default:
		err = e.New(e.CodeEngineCapability, "unsupported internal tool format %q", tool.Format)
	}
	return result, image, runtime, executable, err
}

func (owner *LocalRunResult) loadProducerImage(ctx context.Context, plan *Plan, name, runtime string) (*pipeline.ProducedImage, error) {
	image, err := owner.borrowInternalImage(ctx, plan, name)
	if err != nil {
		return nil, err
	}
	if _, err := image.Load(ctx, runtime); err != nil {
		return nil, err
	}
	return image, nil
}

func executeProducerWithRuntime(ctx context.Context, plan *Plan, node Node, runtime string, jobs int, stdout, stderr io.Writer,
	run func(ir.Node, pipeline.RunOptions) (*pipeline.ArtifactResult, error), owner *LocalRunResult, runtimeAccess producerRuntimeAccess) (returnErr error) {
	build, instruction, err := plan.producerInstruction(node)
	if err != nil {
		return err
	}
	if instruction.Kind == ir.KindFetch {
		// Local Runs need the same complete fetch/vendoring budget as hosted
		// operations, including admission before Git's per-attempt timeout.
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(githubNodeTimeoutMinutes(node))*time.Minute)
		defer cancel()
	}
	launch, launchGraph, err := producerLaunch(ctx, plan, node, build.Graph, instruction)
	if err != nil {
		return err
	}
	if instruction.BuilderType == ir.BuilderReleaseInventory {
		return executeInventoryProducer(ctx, plan, node, instruction)
	}
	tool, internal := plan.internalToolForTarget(node.BuildTarget)
	selectedTool := internal && instruction.Kind != ir.KindFetch && instruction.Component == tool.Component
	if selectedTool && (owner == nil || tool.Format != definition.OutputExecutable && tool.Format != definition.OutputOCI) {
		return e.New(e.CodeEngineCapability, "internal executable production requires its original Run owner")
	}
	if selectedTool {
		if err := owner.admitInternalExecutable(ctx, plan, tool); err != nil {
			return err
		}
	}
	access, err := plan.runtimeImageAccess(node, plan.operationImageEngine())
	if err != nil {
		return err
	}
	nested, err := runtimeAccess.admitNested(ctx, plan, build, launch, runtime, access)
	if err != nil {
		return err
	}
	_, artifacts := planIndex(plan)
	var sourceRoot string
	if instruction.Kind == ir.KindFetch {
		source := artifacts["source/"+node.BuildTarget+"/"+node.IRNode]
		suffix := "/" + instruction.Dest
		if !strings.HasSuffix(source.Path, suffix) {
			return e.New(e.CodePipelineDrift, "source output for %q does not bind its destination", node.ID)
		}
		sourceRoot = strings.TrimSuffix(source.Path, suffix)
	} else {
		result := artifacts["result/"+node.BuildTarget+"/"+instruction.Component]
		if result.Path == "" {
			return e.New(e.CodePipelineDrift, "producer %q has no result slot", node.ID)
		}
		sourceRoot = filepath.Join(filepath.Dir(filepath.Dir(result.Path)), "src")
	}
	var buildMaterials *pipeline.BuildMaterials
	var observedMaterials *observedProducerMaterials
	pinnedTool := instruction.Kind == ir.KindBuild && instruction.BuilderType == ir.BuilderPinnedTool
	var toolExecutable string
	if pinnedTool {
		tool := artifacts["tool/"+instruction.Tool]
		if !containsString(node.Inputs, tool.ID) || tool.Kind != "pipeline-tool" || tool.Path == "" {
			return e.New(e.CodeProvenanceMissing, "pinned-tool producer %q omits its tool/%s input", node.ID, instruction.Tool)
		}
		toolExecutable = tool.Path
	}
	if instruction.Kind == ir.KindBuild && (instruction.BuilderType == ir.BuilderOCIHermetic || pinnedTool) && len(instruction.Materials) != 0 {
		observedMaterials, err = observeBuildMaterials(ctx, plan, node)
		if err != nil {
			return err
		}
		defer func() {
			returnErr = joinFactoryCleanupError(returnErr, observedMaterials.Close(), "closing producer material capabilities")
		}()
		buildMaterials, err = pipeline.NewBuildMaterials(observedMaterials.manifest, observedMaterials.inputs)
		if err != nil {
			return err
		}
	}
	opts := pipeline.RunOptions{
		Ctx: ctx, SourceRoot: sourceRoot, Runtime: runtime, Jobs: jobs, Launch: true, ImageAccess: access,
		BuildMaterials: buildMaterials, ToolExecutable: toolExecutable, Stdout: stdout, Stderr: stderr,
		NestedBuild:            nested,
		CollectImagerInventory: nested != nil && plan.sbomToolForBuild(node.BuildTarget) != "",
	}
	if opts.CollectImagerInventory && plan.runOwner == nil {
		// Admit before launch: only the open local Run can hold the report.
		return e.New(e.CodeEngineCapability, "nested imager producer %q requires its original local Run owner", node.ID)
	}
	if instruction.ProducedToolchain != nil {
		selected, ok := plan.runtimeToolForNode(node)
		if !ok {
			return e.New(e.CodePipelineDrift, "producer omits its runtime tool selection")
		}
		opts.RuntimeImage, err = runtimeAccess.loadImage(ctx, plan, selected.Name, runtime)
		if err != nil {
			return err
		}
		if instruction.Kind == ir.KindFetch {
			opts.SourceWorkspace, err = runtimeAccess.holdWorkspace(ctx)
			if err != nil {
				return err
			}
			defer func() {
				returnErr = joinFactoryCleanupError(returnErr, opts.SourceWorkspace.Close(), "closing producer source workspace")
			}()
		}
	}
	var result *pipeline.ArtifactResult
	var produced *pipeline.ProducedExecutable
	var image *pipeline.ProducedImage
	var producedRuntime *pipeline.ProducedRuntime
	if instruction.ToolchainProducer != nil {
		opts.RuntimeTool, err = owner.borrowInternalRuntime(ctx, plan, node, instruction.ToolchainProducer)
		if err != nil {
			return err
		}
	}
	if selectedTool {
		result, image, producedRuntime, produced, err = runtimeAccess.launchTool(tool, plan.usesProducedImage(tool.Name), launchGraph, opts)
	} else {
		result, err = run(launch, opts)
	}
	defer func() {
		if image != nil {
			returnErr = joinFactoryCleanupError(returnErr, image.Close(), "closing unowned internal image")
		}
		if producedRuntime != nil {
			returnErr = joinFactoryCleanupError(returnErr, producedRuntime.Close(), "closing unowned internal runtime")
		}
		if produced != nil {
			returnErr = joinFactoryCleanupError(returnErr, produced.Close(), "closing unowned internal executable")
		}
	}()
	if err != nil {
		return err
	}
	if instruction.Kind == ir.KindFetch {
		if result != nil {
			return e.New(e.CodeVerifyFailed, "fetch %q returned an artifact result", node.ID)
		}
		return nil
	}
	if result == nil || result.Component != instruction.Component || result.OutputType != instruction.OutputType {
		return e.New(e.CodeVerifyFailed, "producer %q returned a missing or misbound result", node.ID)
	}
	expected := artifacts["artifact/"+node.BuildTarget+"/"+instruction.Component]
	actual := result.AbsPath
	if result.TransportPath != "" {
		actual = result.TransportPath
	}
	actualAbs, err := filepath.Abs(actual)
	if err != nil {
		return e.Wrap(e.CodePipelineDrift, err, "resolving result path")
	}
	expectedAbs, err := filepath.Abs(expected.Path)
	if err != nil {
		return e.Wrap(e.CodePipelineDrift, err, "resolving planned artifact path")
	}
	if actual == "" || actualAbs != expectedAbs {
		return e.New(e.CodePipelineDrift, "producer %q materialized outside its planned output", node.ID)
	}
	if pinnedTool && instruction.OutputType == ir.OutputOCILayout {
		if err := validateAICRProducer(ctx, instruction, result, toolExecutable, runtime, access, stdout, stderr, opts.RuntimeTool); err != nil {
			return err
		}
	}
	if opts.CollectImagerInventory {
		if err := plan.runOwner.retainImagerReport(ctx, plan, node.ID, result); err != nil {
			return err
		}
	} else if result.ImagerInventory != "" {
		return e.New(e.CodeVerifyFailed, "producer %q returned an undeclared package report", node.ID)
	}
	raw, err := canonical.Marshal(result)
	if err != nil {
		return err
	}
	if err := writeFactoryFile(ctx, artifacts["result/"+node.BuildTarget+"/"+instruction.Component].Path, raw, 0o644); err != nil {
		return err
	}
	if owner != nil {
		if err := owner.recordProducerConsumption(ctx, plan, node, instruction, result, observedMaterials); err != nil {
			return err
		}
	}
	if produced != nil {
		if err := owner.retainInternalExecutable(ctx, plan, tool, produced); err != nil {
			return err
		}
		produced = nil // The Run now owns revocation and cleanup.
	}
	if image != nil {
		if err := owner.retainInternalImage(ctx, plan, tool, image); err != nil {
			return err
		}
		image = nil
	}
	if producedRuntime != nil {
		if err := owner.retainInternalRuntime(ctx, plan, tool, producedRuntime); err != nil {
			return err
		}
		producedRuntime = nil
	}
	return nil
}

// The generic launcher rejects execution requirements. Consume only the
// deadline already enforced around this entire operation, and
// only on a copy. A missing or more permissive context cannot launch work.
func producerLaunch(ctx context.Context, plan *Plan, node Node, graph *ir.Graph, instruction ir.Node) (ir.Node, *ir.Graph, error) {
	if instruction.Requirements == nil {
		return instruction, graph, nil
	}
	if !localTimedBuild(plan, instruction) {
		if err := admitGitHubDiskTimedBuild(plan, node, instruction); err != nil {
			return ir.Node{}, nil, err
		}
	}
	deadline, bounded := ctx.Deadline()
	if !bounded || time.Until(deadline) > time.Duration(instruction.Requirements.TimeoutSeconds)*time.Second {
		return ir.Node{}, nil, e.New(e.CodeEngineCapability, "producer %q lacks an enforced local or native disk deadline", node.ID)
	}
	instruction.Requirements, instruction.ExecutionBinding = nil, nil
	// In-Run tool launchers select the instruction from the graph. Give
	// them the same launch view without changing the Plan or evidence.
	if tool, internal := plan.internalToolForTarget(node.BuildTarget); internal && instruction.Component == tool.Component {
		projected := *graph
		projected.Nodes = slices.Clone(graph.Nodes)
		for i := range projected.Nodes {
			if projected.Nodes[i].ID == instruction.ID {
				projected.Nodes[i] = instruction
				return instruction, &projected, nil
			}
		}
		return ir.Node{}, nil, e.New(e.CodePipelineDrift, "tool producer %q is absent from its graph", node.ID)
	}
	return instruction, graph, nil
}

// Probe all nested producers in this native build before any of its source
// fetches. Probe again for the exact build instruction rather than persisting a
// host capability as a boolean in the Plan or a source receipt.
func admitProducerNestedBuild(ctx context.Context, plan *Plan, build BuildPlan, instruction ir.Node,
	runtime string, access pipeline.ImageAccess) (*pipeline.NestedBuildAdmission, error) {
	if instruction.BuildKitProfile != "" {
		return pipeline.AdmitNestedBuild(ctx, instruction, runtime, plan.Environment.Runtime.BuildKitProfiles, access)
	}
	if instruction.Kind != ir.KindFetch {
		return nil, nil
	}
	for _, producer := range build.Graph.Nodes {
		if producer.BuildKitProfile == "" {
			continue
		}
		var consumer *Node
		for i := range plan.Graph.Nodes {
			candidate := &plan.Graph.Nodes[i]
			if candidate.BuildTarget == build.Name && candidate.IRNode == producer.ID {
				consumer = candidate
				break
			}
		}
		if consumer == nil {
			return nil, e.New(e.CodePipelineDrift, "nested producer is absent from the operation graph")
		}
		producerAccess, err := plan.runtimeImageAccess(*consumer, plan.operationImageEngine())
		if err != nil {
			return nil, err
		}
		if _, err := pipeline.AdmitNestedBuild(ctx, producer, runtime, plan.Environment.Runtime.BuildKitProfiles, producerAccess); err != nil {
			return nil, err
		}
	}
	return nil, nil
}
