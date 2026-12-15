// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"cmp"
	"context"
	"slices"

	authored "github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/progress"
)

// LoadProgress reads and admits a packed or tree Plan before projecting it.
func LoadProgress(ctx context.Context, path string) (*progress.Monitor, error) {
	plan, _, digest, err := loadPlanDocumentIdentity(ctx, path, true)
	if err != nil {
		return nil, err
	}
	return progress.New(projectProgress(plan, "", digest)), nil
}

// CompileDocumentsProgress projects the compiler's completely admitted Plan.
func CompileDocumentsProgress(ctx context.Context, definitionPath string, definition authored.Definition, environmentPath string, environment authored.Environment, generatorVersion string) (*progress.Monitor, error) {
	root := "."
	plan, err := CompileDocuments(ctx, definitionPath, definition, environmentPath, environment, generatorVersion, CompileOptions{generatedExportRoot: &root})
	if err != nil {
		return nil, err
	}
	return progressFromCompiledPlan(plan)
}

// CaptureCompileFilesProgress admits and captures authored inputs before projection.
func CaptureCompileFilesProgress(ctx context.Context, root, definitionPath, environmentPath, generatorVersion string) (*progress.Monitor, error) {
	plan, _, err := CaptureCompileFiles(ctx, root, definitionPath, environmentPath, generatorVersion, CompileOptions{generatedExportRoot: &root})
	if err != nil {
		return nil, err
	}
	return progressFromCompiledPlan(plan)
}

func progressFromCompiledPlan(plan *Plan) (*progress.Monitor, error) {
	digest, err := plan.admittedDigest()
	if err != nil {
		return nil, err
	}
	return progress.New(projectProgress(plan, "", digest)), nil
}

// ProgressSource retains only detached descriptive inputs from an admitted Plan.
// Callers must not mutate the Plan during construction. It grants no execution authority.
type ProgressSource struct {
	plan   *Plan
	digest string
}

// NewProgressSource validates and captures the exact Plan identity and projection inputs.
func NewProgressSource(plan *Plan) (*ProgressSource, error) {
	if plan == nil {
		return nil, e.New(e.CodeUsage, "progress requires a plan")
	}
	digest, err := plan.Digest()
	if err != nil {
		return nil, err
	}
	return &ProgressSource{plan: detachProgressPlan(plan), digest: digest}, nil
}

// detachProgressPlan copies exactly the fields projectProgress reads.
func detachProgressPlan(plan *Plan) *Plan {
	copyPlan := &Plan{Qualification: plan.Qualification}
	for _, output := range plan.Definition.Outputs {
		copyPlan.Definition.Outputs = append(copyPlan.Definition.Outputs, authored.DefinitionOutput{Name: output.Name, Platform: output.Platform})
	}
	for _, output := range plan.LifecycleOutputs {
		row := LifecycleOutputPlan{Name: output.Name, Kind: output.Kind, ArtifactID: output.ArtifactID}
		if output.ExecutableIndex != nil {
			row.ExecutableIndex = &ExecutableIndexPlan{}
			for _, child := range output.ExecutableIndex.Children {
				row.ExecutableIndex.Children = append(row.ExecutableIndex.Children, ExecutableIndexChildPlan{BuildTarget: child.BuildTarget})
			}
		}
		if output.ImageIndex != nil {
			row.ImageIndex = &ImageIndexPlan{}
			for _, child := range output.ImageIndex.Children {
				row.ImageIndex.Children = append(row.ImageIndex.Children, ImageIndexChildPlan{BuildTarget: child.BuildTarget})
			}
		}
		copyPlan.LifecycleOutputs = append(copyPlan.LifecycleOutputs, row)
	}
	for _, node := range plan.Graph.Nodes {
		copyPlan.Graph.Nodes = append(copyPlan.Graph.Nodes, Node{ID: node.ID, Kind: node.Kind, BuildTarget: node.BuildTarget, Inputs: slices.Clone(node.Inputs), Outputs: slices.Clone(node.Outputs)})
	}
	for _, artifact := range plan.Graph.Artifacts {
		copyPlan.Graph.Artifacts = append(copyPlan.Graph.Artifacts, Artifact{ID: artifact.ID, Kind: artifact.Kind, Producer: artifact.Producer})
	}
	return copyPlan
}

// PlanDigest returns the typed identity captured by this descriptive source.
func (source *ProgressSource) PlanDigest() (string, error) {
	if source == nil || source.plan == nil || source.digest == "" {
		return "", e.New(e.CodeUsage, "progress requires an admitted source")
	}
	return source.digest, nil
}

// NewPreparedProgress opens an independent description of a prepared Run. The
// caller owns the lane because the Run, not the Plan, decides its observation lane.
func (source *ProgressSource) NewPreparedProgress(attempt, lane string) (*progress.Monitor, error) {
	digest, err := source.PlanDigest()
	if err != nil {
		return nil, err
	}
	snapshot := projectProgress(source.plan, attempt, digest)
	snapshot.Lane = lane
	return progress.New(snapshot), nil
}

// NewProgress projects the exact validated graph into descriptive monitor rows.
// It performs no execution or I/O and admits no capabilities. Its immutable row
// count follows the admitted graph, never a UI page or activity-ring limit.
func NewProgress(plan *Plan, attempt string) (*progress.Monitor, error) {
	if plan == nil {
		return nil, e.New(e.CodeUsage, "progress requires a plan")
	}
	digest, err := plan.Digest()
	if err != nil {
		return nil, err
	}
	return progress.New(projectProgress(plan, attempt, digest)), nil
}

func projectProgress(plan *Plan, attempt, digest string) progress.Snapshot {
	snapshot := progress.Snapshot{Attempt: attempt, PlanDigest: digest, Mode: "inspection", Phase: "plan",
		Lane: plan.Qualification.String(), Status: "pending"}
	nodes, artifacts := planIndex(plan)
	platforms := make(map[string]string, len(plan.Definition.Outputs))
	for _, output := range plan.Definition.Outputs {
		platforms[output.Name] = output.Platform
	}
	// Native targets are exact compiler-owned references, including index children.
	targetOutput := make(map[string]string)
	for _, output := range plan.LifecycleOutputs {
		if output.ExecutableIndex != nil {
			for _, child := range output.ExecutableIndex.Children {
				targetOutput[child.BuildTarget] = output.Name
			}
		} else if output.ImageIndex == nil {
			targetOutput[output.Name] = output.Name
		} else {
			for _, child := range output.ImageIndex.Children {
				targetOutput[child.BuildTarget] = output.Name
			}
		}
	}
	membership := make(map[string]map[string]bool, len(nodes))
	parents := make(map[string][]string, len(nodes))
	nativeRoots := make(map[string][]string, len(plan.LifecycleOutputs))
	for _, node := range plan.Graph.Nodes {
		if name := targetOutput[node.BuildTarget]; name != "" {
			nativeRoots[name] = append(nativeRoots[name], node.ID)
		}
		for _, input := range node.Inputs {
			parents[node.ID] = append(parents[node.ID], artifacts[input].Producer)
		}
		parents[node.ID] = uniqueSorted(parents[node.ID])
		membership[node.ID] = make(map[string]bool)
	}
	outputIndices := make(map[string]int, len(plan.LifecycleOutputs))
	for _, output := range plan.LifecycleOutputs {
		row := progress.Output{Name: output.Name, Kind: output.Kind, State: "required"}
		if output.ImageIndex != nil || output.ExecutableIndex != nil {
			row.Platform = "aggregate"
		} else {
			row.Platform = platforms[output.Name]
		}
		// Include every selected native operation and the exact final payload owner;
		// follow typed artifact edges to retain transitive/shared prerequisites.
		var pending []string
		if artifact, ok := artifacts[output.ArtifactID]; ok {
			pending = append(pending, artifact.Producer)
		}
		pending = append(pending, nativeRoots[output.Name]...)
		for len(pending) > 0 {
			id := pending[len(pending)-1]
			pending = pending[:len(pending)-1]
			if membership[id][output.Name] {
				continue
			}
			membership[id][output.Name] = true
			pending = append(pending, parents[id]...)
			if other := targetOutput[nodes[id].BuildTarget]; other != "" && other != output.Name {
				row.Dependencies = append(row.Dependencies, other)
			}
		}
		row.Dependencies = uniqueSorted(row.Dependencies)
		outputIndices[output.Name] = len(snapshot.Outputs)
		snapshot.Outputs = append(snapshot.Outputs, row)
	}
	// Downstream publication/finalization nodes inherit exact input membership.
	// Do not propagate their union backwards across independent sibling outputs.
	for _, node := range topologicalFactoryNodes(plan.Graph) {
		if len(membership[node.ID]) != 0 {
			continue
		}
		for _, parent := range parents[node.ID] {
			toolOnly := len(nodes[parent].Outputs) != 0
			for _, output := range nodes[parent].Outputs {
				if artifacts[output].Kind != "pipeline-tool" {
					toolOnly = false
					break
				}
			}
			if toolOnly {
				continue
			}
			for name := range membership[parent] {
				membership[node.ID][name] = true
			}
		}
	}
	for _, node := range plan.Graph.Nodes {
		row := progress.Operation{ID: node.ID, Kind: node.Kind, State: "queued", Dependencies: slices.Clone(parents[node.ID])}
		row.Outputs = sortedKeys(membership[node.ID])
		snapshot.Operations = append(snapshot.Operations, row)
	}
	slices.SortFunc(snapshot.Operations, func(a, b progress.Operation) int {
		return cmp.Compare(a.ID, b.ID)
	})
	for _, operation := range snapshot.Operations {
		for _, name := range operation.Outputs {
			index := outputIndices[name]
			snapshot.Outputs[index].Operations = append(snapshot.Outputs[index].Operations, operation.ID)
		}
	}
	return snapshot
}
