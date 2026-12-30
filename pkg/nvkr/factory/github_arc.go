// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"fmt"
	"strings"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/development"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
)

// Prepare the operator-trusted ARC device before downloading disk-stage inputs.
// This fixed bootstrap grants no execution authority: the helper still admits
// native capacity and holds an API-validated KVM descriptor before work.
// Only disk producers need it; a build-only finalizer on ARC does not use KVM.
func githubKVMAccessCheck() githubStep {
	return githubStep{
		Name:           "Check runner KVM access before transfer",
		TimeoutMinutes: 1,
		Run: fmt.Sprintf(`set -eu
runner_fault() {
  printf 'NVKR-E-ENGINE-CAPABILITY: runner-capability fault on ARC pod %%s: %%s\n' "${RUNNER_NAME:-unknown}" "$1" >&2
  exit %[1]d
}
kvm_access() {
  /usr/bin/timeout --kill-after=5s 5s /bin/sh -c 'exec 3<>/dev/kvm && exec 3>&-'
}
if [ -L /dev/kvm ] || [ ! -c /dev/kvm ]; then
  runner_fault 'missing non-symlink /dev/kvm character device'
fi
if ! kvm_access 2>/dev/null; then
  printf 'Preparing /dev/kvm access on the operator-trusted ARC runner\n'
  if ! /usr/bin/timeout --kill-after=5s 15s /usr/bin/sudo -n -- /usr/bin/chmod 0666 /dev/kvm; then
    runner_fault 'unable to prepare /dev/kvm access'
  fi
fi
if ! kvm_access; then
  id >&2 || true
  stat -c 'uid=%%u gid=%%g mode=%%a' /dev/kvm >&2 || true
  runner_fault 'cannot open /dev/kvm read/write or access check timed out'
fi
printf 'KVM access ready on ARC pod %%s: %%s\n' "${RUNNER_NAME:-unknown}" "$(stat -c 'uid=%%u gid=%%g mode=%%a' /dev/kvm)"`, e.ExitCode(e.New(e.CodeEngineCapability, "KVM access unavailable"))),
	}
}

// The explicit policy trusts these operator-managed, single-job ARC pools.
// Runtime admission still measures native capacity and holds KVM; a label alone
// never substitutes for that admission or for qualified provider evidence.
func githubARCRunner(platform string) string {
	switch platform {
	case "linux/amd64":
		return "arc-amd64-kvm"
	case "linux/arm64":
		return "arc-arm64-kvm"
	default:
		return ""
	}
}

func githubBootstrapRunner(runner string) string {
	switch runner {
	case "arc-amd64-kvm":
		return "ubuntu-24.04"
	case "arc-arm64-kvm":
		return "ubuntu-24.04-arm"
	default:
		return runner
	}
}

func admitGitHubRequirements(plan *Plan, adapter string) error {
	if err := admitBootPublicationRoute(plan); err != nil {
		return err
	}
	if err := admitInternalToolExecution(plan); err != nil {
		return err
	}
	if err := admitSharedExecutionRequirements(plan, adapter); err != nil {
		return err
	}
	return admitGitHubToolchainAccess(plan)
}

// Capability checks are shared with in-process helpers. Image routes are
// admitted separately so a local image ID never becomes a hosted pull target.
func admitSharedExecutionPolicy(plan *Plan, adapter string) error {
	if err := admitRuntimeImageRuntime(plan); err != nil {
		return err
	}
	if PerOutputPublication(plan) {
		for _, name := range sortedKeys(plan.Targets) {
			target := plan.Targets[name]
			if plan.Environment.GitHubDevelopment {
				if target.CredentialRef != development.WriteCredentialRef {
					return e.New(e.CodeEngineCapability, "%s development target %q requires its fixed scoped writer credential", adapter, name)
				}
			} else if target.CredentialRef != "" && target.CredentialRef != "github:GITHUB_TOKEN" && target.CredentialRef != ProductionRegistryWriteCredential {
				return e.New(e.CodeEngineCapability, "%s per-output target %q requires the job-scoped GITHUB_TOKEN or fixed production read/write credentials", adapter, name)
			}
		}
	}
	return nil
}

func admitSharedExecutionRequirements(plan *Plan, adapter string) error {
	if err := admitSharedExecutionPolicy(plan, adapter); err != nil {
		return err
	}
	if plan.Environment.GitHubARC == "" {
		if err := rejectUnsupportedPlanRequirements(plan, adapter); err != nil {
			return err
		}
		return nil
	}
	deny := func() error {
		return e.New(e.CodeEngineCapability, "%s requires the native-kvm-v1 ARC disk route", adapter)
	}
	if plan.Environment.GitHubARC != "native-kvm-v1" ||
		(plan.Qualification != TierPipelineAttested && !GitHubDiskBuildOnly(plan)) ||
		plan.Environment.RunsOn != "" ||
		plan.Environment.RuntimeBinary() != "docker" || plan.Environment.Runtime.RuntimeImage != "" ||
		len(plan.Environment.Runtime.Services) != 0 || len(plan.Environment.Runtime.Setup) != 0 ||
		len(plan.Environment.Runtime.Variables) != 0 {
		return deny()
	}
	runtimeTargets, err := runtimeGroupTargets(plan)
	if err != nil {
		return err
	}
	disks := 0
	for _, build := range plan.Builds {
		for _, component := range build.ResolvedComponents {
			if component.BuildRequirements != nil && component.BuilderType != ir.BuilderVMImage && !producerTimeoutOnly(component.BuildRequirements) {
				return e.New(e.CodeEngineCapability, "%s non-VM component %q permits only buildRequirements.timeoutSeconds from 1 to %d on a native ARC disk", adapter, component.Name, maxProducerTimeoutSeconds)
			}
		}
		for _, instruction := range build.Graph.Nodes {
			// Pinned tools are admitted only in their separately validated native runtime group.
			if instruction.BuilderType == ir.BuilderPinnedTool && (instruction.ToolchainProducer == nil || runtimeTargets[build.Name] != build.Platform) {
				return e.New(e.CodeEngineCapability, "%s native ARC disk route does not admit pinned-tool producer %q", adapter, instruction.Component)
			}
			if instruction.BuilderType != ir.BuilderVMImage {
				if instruction.Requirements != nil {
					node := planNode(plan, build.Name+"/"+instruction.ID)
					if runtimeTargets[build.Name] != "" {
						return e.New(e.CodeEngineCapability, "%s runtime group cannot enforce a disk timeout for %q", adapter, node.ID)
					}
					if err := admitGitHubDiskTimedBuild(plan, node, instruction); err != nil {
						return err
					}
				}
				continue
			}
			if instruction.Kind != ir.KindBuild ||
				instruction.Packer == nil || len(instruction.Command) != 0 || instruction.Disk == nil ||
				instruction.Disk.Format != "qcow2" ||
				instruction.Packer.AcquisitionArchive == "" || instruction.Requirements == nil || instruction.ExecutionBinding == nil {
				return deny()
			}
			if err := pipeline.ValidateVMImagePackerDiskExecution(instruction); err != nil {
				return err
			}
			if !GitHubDiskBuildOnly(plan) {
				if err := admitDiskPublicationEncryption(plan, build.Name, instruction); err != nil {
					return err
				}
			}
			binding := instruction.ExecutionBinding
			platform := string(binding.Class.HostPlatform)
			if platform != build.Platform || platform != instruction.ToolchainPlatform ||
				binding.Class.RunsOn != githubARCRunner(platform) || githubARCRunner(platform) == "" ||
				len(instruction.Requirements.Capabilities) != 1 ||
				!instructionRequiresKVM(instruction) {
				return deny()
			}
			// Production inputs use transportable immutable OCI references, never
			// an inherited local image-store ID.
			if instruction.ProducedToolchain == nil && !strings.Contains(instruction.Toolchain, "@sha256:") {
				return e.New(e.CodeUnpinnedInput, "ARC disk toolchain requires a published native OCI digest")
			}
			disks++
		}
	}
	if disks == 0 {
		return deny()
	}
	for _, node := range plan.Graph.Nodes {
		if node.Requirements != nil {
			return deny()
		}
	}
	return nil
}

// A package scan also uses the disk scheduler, but does not run the native
// disk executor. Only the latter enforces a deadline around each launch.
func admitGitHubDiskTimedBuild(plan *Plan, node Node, instruction ir.Node) error {
	if plan.Environment.GitHubARC != "native-kvm-v1" || node.Kind != NodeBuild || !timedBuild(instruction) {
		return e.New(e.CodeEngineCapability, "producer %q requires a timeout-only native ARC build within its bound class limit", node.ID)
	}
	class := instruction.ExecutionBinding.Class
	output := githubDiskOutput(plan, node)
	for _, disk := range plan.Definition.Outputs {
		if disk.Name != output {
			continue
		}
		if disk.Format != PackageDiskImage {
			return e.New(e.CodeEngineCapability, "output %q (%s) cannot enforce a disk timeout for %q", output, disk.Format, node.ID)
		}
		runner := githubARCRunner(disk.Platform)
		if disk.Platform != instruction.Platform || string(class.HostPlatform) != disk.Platform ||
			class.RunsOn != runner || runner == "" {
			return e.New(e.CodeEngineCapability, "timed producer %q (%s) selected class %q (%s, %s); disk %q requires %s on %s",
				node.ID, instruction.Platform, class.Name, class.HostPlatform, class.RunsOn, output, disk.Platform, runner)
		}
		return nil
	}
	return e.New(e.CodeEngineCapability, "timed producer %q has no native ARC disk job", node.ID)
}

func githubDiskOutput(plan *Plan, node Node) string {
	if plan.Environment.GitHubARC != "native-kvm-v1" && len(plan.Environment.PackageInspectionProfiles) == 0 {
		return ""
	}
	if tool, internal := plan.internalToolForTarget(node.BuildTarget); internal && node.Kind != NodeFetch {
		if node.IRNode != "" || node.Kind == NodeVerify || node.Kind == NodeSBOM {
			output, _ := internalToolDiskOutput(plan, tool)
			return output
		}
	}
	for _, output := range plan.LifecycleOutputs {
		if output.Kind == PackageDebian && plan.Definition.SBOMTool != "" && len(plan.Environment.PackageInspectionProfiles) != 0 &&
			output.Name == node.BuildTarget && (node.IRNode != "" && node.Kind != NodeFetch || node.Kind == NodeVerify || node.Kind == NodeSBOM) {
			return output.Name
		}
		if output.Kind == PackageDiskImage && PerOutputPublication(plan) &&
			node.ID == "package/"+outputPublicationPackage(output.Name) &&
			node.Kind == NodePackage && node.PackageKind == PackageOCI && node.Network == ir.NetworkNone {
			return output.Name
		}
		if (output.Name != node.BuildTarget && node.ID != "package/"+output.Name) || output.Kind != PackageDiskImage {
			continue
		}
		_, runtimeVendor := plan.runtimeToolForNode(node)
		if node.IRNode != "" && (node.Kind != NodeFetch || runtimeVendor) || node.Kind == NodeVerify || node.Kind == NodeSBOM || node.Kind == NodePackage {
			return output.Name
		}
	}
	return ""
}

// Original executable capabilities cannot cross jobs as result descriptions.
// Until use-instance scheduling exists, a hosted tool must have one native disk
// consumer; sharing it across independent groups fails admission explicitly.
func internalToolDiskOutput(plan *Plan, tool InternalToolPlan) (string, error) {
	if plan.Environment.GitHubARC != "native-kvm-v1" && len(plan.Environment.PackageInspectionProfiles) == 0 {
		return "", e.New(e.CodeEngineCapability, "internal tools require an original native grouped executor")
	}
	return internalToolOutput(plan, tool)
}

func internalToolOutput(plan *Plan, tool InternalToolPlan) (string, error) {
	selected := ""
	uses := 0
	for _, node := range plan.Graph.Nodes {
		if !containsString(node.InternalTools, tool.Name) {
			continue
		}
		uses++
		matched := false
		if tool.Format == "oci" {
			selectedTool, ok := plan.runtimeToolForNode(node)
			if !ok || selectedTool != tool {
				return "", e.New(e.CodeEngineCapability, "runtime image has an unsupported consumer")
			}
		} else if node.Kind != NodeSBOM || node.Platform != tool.Platform {
			return "", e.New(e.CodeEngineCapability, "internal tool has an unsupported hosted consumer")
		}
		for _, output := range plan.LifecycleOutputs {
			if output.Name == node.BuildTarget && (output.Kind == PackageDiskImage || output.Kind == PackageDebian) {
				matched = true
				if selected != "" && selected != output.Name {
					return "", e.New(e.CodeEngineCapability, "internal tool cannot cross independent output jobs")
				}
				selected = output.Name
			}
		}
		if !matched {
			return "", e.New(e.CodeEngineCapability, "internal tool consumer has no declared output")
		}
	}
	if uses == 0 || (tool.Format != "oci" && uses != 1) || selected == "" {
		return "", e.New(e.CodeEngineCapability, "internal tool %q requires one native disk consumer per hosted execution", tool.Name)
	}
	return selected, nil
}

func projectARCNode(plan *Plan, node Node) Node {
	// Source vendoring runs native tools, but its credentials must remain on
	// generic hosted runners outside the ARC disk group.
	if plan.Environment.GitHubARC == "native-kvm-v1" && node.Kind == NodeFetch {
		if runner := githubARCRunner(node.Platform); runner != "" {
			node.RunsOn = githubBootstrapRunner(runner)
		}
	}
	output := githubDiskOutput(plan, node)
	if output != "" {
		_, artifacts := planIndex(plan)
		var transported []string
		for _, id := range node.Outputs {
			if _, raw := diskPublicationRequirement(plan, artifacts[id]); !raw {
				transported = append(transported, id)
			}
		}
		node.Outputs = transported
	}
	if output == "" {
		return node
	}
	for _, build := range plan.Builds {
		if build.Name != output {
			continue
		}
		for _, root := range build.Graph.Nodes {
			if root.BuilderType == ir.BuilderVMImage && root.ExecutionBinding != nil {
				node.RunsOn = root.ExecutionBinding.Class.RunsOn
				node.Platform = string(root.ExecutionBinding.Class.HostPlatform)
				return node
			}
		}
	}
	return node
}
