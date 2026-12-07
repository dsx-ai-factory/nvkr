// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"fmt"
	"slices"
	"strings"
	"time"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/execution"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
)

func instructionRequiresKVM(instruction ir.Node) bool {
	return execution.RequiresKVM(instruction.Requirements)
}

func gitlabHasDiskOutputs(plan *Plan) bool {
	for _, output := range plan.LifecycleOutputs {
		if output.Kind == PackageDiskImage {
			return true
		}
	}
	return false
}

// Resolve the exact named root before grouping or rendering any output.
func gitlabDiskRoot(plan *Plan, output string) (Node, ir.Node, error) {
	var root Node
	var instruction ir.Node
	count := 0
	for _, node := range plan.Graph.Nodes {
		if node.BuildTarget != output || node.Kind != NodeBuild || node.IRNode == "" {
			continue
		}
		_, candidate, err := plan.producerInstruction(node)
		if err != nil {
			return root, instruction, err
		}
		if candidate.BuilderType == ir.BuilderVMImage {
			root, instruction = node, candidate
			count++
		}
	}
	_, artifacts := planIndex(plan)
	bound := false
	for _, binding := range plan.LifecycleOutputs {
		if binding.Name == output && binding.Kind == PackageDiskImage && artifacts[binding.ArtifactID].Producer == root.ID {
			bound = true
		}
	}
	if count != 1 || !bound {
		return Node{}, ir.Node{}, e.New(e.CodeEngineCapability, "GitLab disk %q requires exactly one direct-Packer VM root", output)
	}
	return root, instruction, nil
}

func admitGitLabDiskRequirements(plan *Plan) error {
	deny := func() error {
		return e.New(e.CodeEngineCapability, "GitLab disks require protected direct-Packer native QCOW2 build and observation")
	}
	if plan.Environment.RuntimeBinary() != "docker" {
		return e.New(e.CodeEngineCapability, "GitLab disks require the Docker runtime")
	}
	if len(plan.InternalTools) != 0 || plan.Environment.Publication != nil || slices.Contains(plan.Environment.GitLab.AdmittedPipelineSources(), "merge_request_event") {
		return deny()
	}
	if err := rejectUnsupportedLocalPlanRequirements(plan, "GitLab disks"); err != nil {
		return err
	}
	for _, output := range plan.LifecycleOutputs {
		if output.Kind != PackageDiskImage {
			continue
		}
		root, instruction, err := gitlabDiskRoot(plan, output.Name)
		if err != nil {
			return err
		}
		if instruction.Kind != ir.KindBuild || instruction.Packer == nil || len(instruction.Command) != 0 || instruction.Disk == nil || instruction.Disk.Format != "qcow2" || instruction.Packer.AcquisitionArchive == "" || !strings.Contains(instruction.Toolchain, "@sha256:") {
			return deny()
		}
		if err := pipeline.ValidateVMImagePackerDiskExecution(instruction); err != nil {
			return e.Wrap(e.CodeEngineCapability, err, "unsupported GitLab disk producer")
		}
		build, _, err := plan.producerInstruction(root)
		if err != nil {
			return err
		}
		platform := build.Platform
		if instruction.ExecutionBinding != nil {
			platform = string(instruction.ExecutionBinding.Class.HostPlatform)
			if instruction.ExecutionBinding.Class.RunsOn != "" {
				return deny()
			}
		}
		if platform != build.Platform || platform != instruction.ToolchainPlatform || platform != "linux/amd64" && platform != "linux/arm64" {
			return deny()
		}
		route, ok := plan.Environment.GitLab.Runners[platform]
		if !ok || route.Disk == nil || instructionRequiresKVM(instruction) && instruction.ExecutionBinding == nil {
			return deny()
		}
		if instruction.Requirements != nil {
			for _, capability := range instruction.Requirements.Capabilities {
				if capability.Policy == execution.CapabilityRequired && capability.Name != execution.CapabilityKVM {
					return deny()
				}
			}
		}
	}
	// A VM producer outside a selected disk output cannot acquire this admission.
	for _, build := range plan.Builds {
		for _, instruction := range build.Graph.Nodes {
			if instruction.BuilderType != ir.BuilderVMImage {
				continue
			}
			found := false
			for _, output := range plan.LifecycleOutputs {
				if output.Kind == PackageDiskImage && output.Name == build.Name {
					found = true
				}
			}
			if !found {
				return deny()
			}
		}
	}
	return nil
}

func gitlabDiskExecutionBudget(plan *Plan, op gitlabOperation) (time.Duration, error) {
	total := time.Duration(0)
	for _, node := range op.Nodes {
		budget, err := gitlabOperationBudget(plan, node)
		if err != nil {
			return 0, err
		}
		total += budget
	}
	// The emitted native timeout includes preparation and completion allowance.
	if total <= 0 || total+15*time.Minute > 24*time.Hour {
		return 0, e.New(e.CodeEngineCapability, "GitLab disk job exceeds its one-day timeout including allowance")
	}
	return total, nil
}

func gitlabKVMAccessCheck() string {
	return fmt.Sprintf(`if [ -L /dev/kvm ] || [ ! -c /dev/kvm ]; then
  printf 'NVKR-E-ENGINE-CAPABILITY: missing non-symlink KVM character device\n' >&2
  exit %[1]d
fi
if ! (exec 3<>/dev/kvm) 2>/dev/null; then
  printf 'NVKR-E-ENGINE-CAPABILITY: KVM read/write access unavailable\n' >&2
  exit %[1]d
fi`, e.ExitCode(e.New(e.CodeEngineCapability, "KVM access unavailable")))
}
