// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"slices"
	"sort"

	authored "github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
)

// NativeSelectionDescription is detached metadata, never execution authority.
type NativeSelectionDescription struct {
	Platform string            `json:"platform"`
	Native   int               `json:"native"`
	Skipped  []NativeOperation `json:"skipped"`
}

func (description *NativeSelectionDescription) Clone() *NativeSelectionDescription {
	if description == nil {
		return nil
	}
	clone := *description
	clone.Skipped = slices.Clone(description.Skipped)
	return &clone
}

// Validate checks descriptive vocabulary only. A persisted selection cannot
// resume execution or prove completion of an operation.
func (description *NativeSelectionDescription) Validate() error {
	if description == nil || (description.Platform != "linux/amd64" && description.Platform != "linux/arm64") || description.Native <= 0 {
		return e.New(e.CodeVerifyFailed, "native selection requires a Linux platform and native work")
	}
	previous := ""
	for _, operation := range description.Skipped {
		if !safeGraphID(operation.ID) || operation.ID <= previous || operation.Kind == "" || operation.Reason == "" {
			return e.New(e.CodeVerifyFailed, "skipped operations must be sorted, unique and complete")
		}
		switch operation.Class {
		case OperationForeign, OperationBlocked, OperationPublication:
		default:
			return e.New(e.CodeVerifyFailed, "skipped operation has unknown class %q", operation.Class)
		}
		previous = operation.ID
	}
	return nil
}

type localNativeSelection struct {
	digest      string
	description NativeSelectionDescription
	operations  map[string]NativeOperation
	ordered     []NativeOperation
}

func selectLocalNative(plan *Plan, platform string) (*localNativeSelection, error) {
	operations, err := ClassifyNativeOperations(plan, platform)
	if err != nil {
		return nil, err
	}
	if err := admitNativePlanKinds(plan); err != nil {
		return nil, err
	}
	digest, err := plan.Digest()
	if err != nil {
		return nil, err
	}
	selection := &localNativeSelection{digest: digest, ordered: operations, description: NativeSelectionDescription{Platform: platform, Skipped: []NativeOperation{}}, operations: map[string]NativeOperation{}}
	nodes, _ := planIndex(plan)
	hasProducer := false
	for _, operation := range operations {
		selection.operations[operation.ID] = operation
		if operation.Class == OperationNative {
			selection.description.Native++
			node := nodes[operation.ID]
			hasProducer = hasProducer || node.IRNode != "" && (node.Kind == NodeBuild || node.Kind == NodeAcquire)
		} else {
			selection.description.Skipped = append(selection.description.Skipped, operation)
		}
	}
	if !hasProducer {
		return nil, e.New(e.CodeEngineCapability, "--native-only has no native producer for %s; source fetches and tool downloads alone are not a Run", platform)
	}
	return selection, nil
}

func admitNativePlanKinds(plan *Plan) error {
	for _, output := range plan.LifecycleOutputs {
		if output.Kind == authored.OutputDiskImage {
			return e.New(e.CodeEngineCapability, "--native-only does not support disk outputs")
		}
	}
	for _, build := range plan.Builds {
		for _, instruction := range build.Graph.Nodes {
			if instruction.BuilderType == ir.BuilderVMImage {
				return e.New(e.CodeEngineCapability, "--native-only does not support VM builds")
			}
		}
	}
	return nil
}

func (selection *localNativeSelection) includes(id string) bool {
	return selection == nil || selection.operations[id].Class == OperationNative
}

func (selection *localNativeSelection) nodes(nodes []Node) []Node {
	if selection == nil {
		return nodes
	}
	var selected []Node
	for _, node := range nodes {
		if selection.includes(node.ID) {
			selected = append(selected, node)
		}
	}
	return selected
}

// NativeSelection returns a copy of the original selection, including for a
// dry-run. It does not establish that any selected operation executed.
func (result *LocalRunResult) NativeSelection() *NativeSelectionDescription {
	if result == nil || result.nativeSelection == nil {
		return nil
	}
	return result.nativeSelection.description.Clone()
}

// CompletedNativeOutputs requires the original successful execution owner and
// exact full Plan. Exported result fields and serialized records cannot mint it.
// Returned names select payload observation work, never release membership.
func (result *LocalRunResult) CompletedNativeOutputs(plan *Plan) ([]string, error) {
	if result == nil || result.nativeOwner != result || result.nativeSelection == nil || !result.nativeCompleted || plan == nil {
		return nil, e.New(e.CodeGateUnmet, "native output selection requires its completed local execution")
	}
	result.diskMu.Lock()
	closed := result.diskClosed || result.diskClosing
	result.diskMu.Unlock()
	if closed {
		return nil, e.New(e.CodeGateUnmet, "native execution owner is closed")
	}
	if err := plan.Validate(); err != nil {
		return nil, err
	}
	digest, err := plan.Digest()
	if err != nil {
		return nil, err
	}
	if digest != result.nativeSelection.digest {
		return nil, e.New(e.CodeVerifyFailed, "native output selection belongs to another Plan")
	}
	producers := artifactProducers(plan.Graph.Artifacts)
	var names []string
	for _, output := range plan.LifecycleOutputs {
		complete := result.nativeSelection.includes(producers[output.ArtifactID])
		// Raw Debian payloads point directly to their producer, so artifact
		// ancestry alone does not include terminal observation and composition.
		if output.Kind == authored.OutputDebianPackage {
			for _, node := range plan.Graph.Nodes {
				if node.BuildTarget == output.Name && (node.Kind == NodeVerify || node.Kind == NodeSBOM) || node.ID == "package/"+output.Name {
					complete = complete && result.nativeSelection.includes(node.ID)
				}
			}
		}
		if complete {
			names = append(names, output.Name)
		}
	}
	sort.Strings(names)
	return names, nil
}
