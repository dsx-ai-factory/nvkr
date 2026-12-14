// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"fmt"
	"runtime"
	"sort"

	authored "github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
)

// NativeOperationClass describes why an operation would run or be skipped.
type NativeOperationClass string

const (
	OperationNative      NativeOperationClass = "native"
	OperationForeign     NativeOperationClass = "foreign"
	OperationBlocked     NativeOperationClass = "blocked"
	OperationPublication NativeOperationClass = "publication"
)

// NativeOperation describes selection only; it grants no execution authority.
type NativeOperation struct {
	ID       string               `json:"id"`
	Kind     string               `json:"kind"`
	Class    NativeOperationClass `json:"class"`
	Platform string               `json:"platform,omitempty"`
	Reason   string               `json:"reason"`
}

// ClassifyNativeOperations validates the full Plan and describes every operation
// for a Linux host. It performs no I/O, changes no Plan bytes or identities, and
// returns descriptions sorted by operation ID. ExecutionFor alone owns platform
// projection, including producers that cross-compile for another target OS.
// VM builds and disk outputs are not supported by native-only selection.
func ClassifyNativeOperations(plan *Plan, hostPlatform string) ([]NativeOperation, error) {
	if err := validateNativeHost(hostPlatform); err != nil {
		return nil, err
	}
	if plan == nil {
		return nil, e.New(e.CodeUsage, "native selection requires a Plan")
	}
	if err := plan.Validate(); err != nil {
		return nil, err
	}
	if err := admitNativePlanKinds(plan); err != nil {
		return nil, err
	}
	producers := artifactProducers(plan.Graph.Artifacts)
	selected := make(map[string]NativeOperation, len(plan.Graph.Nodes))
	result := make([]NativeOperation, 0, len(plan.Graph.Nodes))
	for _, node := range topologicalFactoryNodes(plan.Graph) {
		execution, err := plan.ExecutionFor(node)
		if err != nil {
			return nil, err
		}
		operation := NativeOperation{ID: node.ID, Kind: node.Kind, Platform: execution.Platform,
			Class: OperationNative, Reason: "no execution platform required"}
		switch {
		case requiresPublication(node.Kind):
			operation.Class, operation.Reason = OperationPublication, "publication is disabled for native-only selection"
		case execution.Platform != "" && execution.Platform != hostPlatform:
			operation.Class = OperationForeign
			operation.Reason = fmt.Sprintf("requires %s; host is %s", execution.Platform, hostPlatform)
		default:
			if execution.Platform != "" {
				operation.Reason = "execution platform matches host " + hostPlatform
			}
			// Choose the lexically first blocking operation, independently of
			// artifact names or the order in which dependencies were visited.
			blocking := ""
			for _, input := range node.Inputs {
				parent := producers[input]
				if selected[parent].Class != OperationNative && (blocking == "" || parent < blocking) {
					blocking = parent
				}
			}
			if blocking != "" {
				operation.Class, operation.Reason = OperationBlocked, "requires skipped operation "+blocking
			}
		}
		selected[node.ID] = operation
		result = append(result, operation)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].ID < result[j].ID })
	return result, nil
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

// AdmitLocalSelection checks selection options before inputs or resources are
// opened. Plan-dependent selection admission follows full Plan validation.
func AdmitLocalSelection(options LocalRunOptions) error {
	return admitLocalSelection(options, runtime.GOOS+"/"+runtime.GOARCH)
}

func admitLocalSelection(options LocalRunOptions, hostPlatform string) error {
	if !options.NativeOnly {
		return nil
	}
	if options.Publish {
		return e.New(e.CodeEngineCapability, "--native-only cannot be combined with --publish")
	}
	return validateNativeHost(hostPlatform)
}

func validateNativeHost(hostPlatform string) error {
	if hostPlatform != "linux/amd64" && hostPlatform != "linux/arm64" {
		return e.New(e.CodeEngineCapability, "native-only selection requires a Linux host (linux/amd64 or linux/arm64); got %q", hostPlatform)
	}
	return nil
}

func nativeSelectionHintFor(plan *Plan, hostPlatform string) string {
	if _, err := selectLocalNative(plan, hostPlatform); err != nil {
		return ""
	}
	return nativeSelectionHint(hostPlatform)
}

func nativeSelectionHint(hostPlatform string) string {
	if validateNativeHost(hostPlatform) != nil {
		return ""
	}
	return "; use --native-only to select this Linux host's operations"
}
