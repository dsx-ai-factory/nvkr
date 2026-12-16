// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/target"
)

// executePackage admits every declared input before dispatching format-specific I/O.
func executePackage(ctx context.Context, plan *Plan, node Node, artifacts map[string]Artifact, stdout io.Writer) error {
	output, err := signNodeOutput(node, artifacts, node.PackageKind)
	if err != nil {
		return err
	}
	inputs, err := packageInputs(plan, node, artifacts)
	if err != nil {
		return err
	}
	switch node.PackageKind {
	case PackageDebian:
		return executeDebianPackage(ctx, plan, node, output, inputs, artifacts)
	case PackageImage:
		if node.ImageIndex != nil {
			return executeImageIndexPackage(ctx, plan, node, output, artifacts, stdout)
		}
		return executeImagePackage(ctx, plan, node, output, inputs, artifacts, stdout)
	case PackageBinaryBundle:
		if node.ExecutableIndex != nil {
			return executeExecutableIndexPackage(ctx, plan, node, output, artifacts)
		}
		return executeBinaryPackage(ctx, plan, output, inputs)
	case PackageAPT:
		return executeAPTPackage(ctx, plan, node, output, inputs)
	case PackageHelm:
		return executeHelmPackage(ctx, plan, node, output, inputs, artifacts, stdout)
	case PackageBundle:
		return executeBundlePackage(ctx, plan, node, output, inputs, artifacts)
	case PackageOCI:
		return executePublicationPackage(ctx, plan, node, output, inputs, artifacts)
	default:
		return e.New(e.CodeEngineCapability, "factory package kind %q has no adapter", node.PackageKind)
	}
}

// binaryBundleMemberMode is the file mode a binary bundle gives a member of
// the planned artifact kind. The compiled producer type owns applicability;
// filesystem mode and filename suffixes must not promote runtime assets,
// release companions or a pinned-tool file result to executable tools.
func binaryBundleMemberMode(kind string) uint32 {
	if kind == "tarball" || kind == ArtifactReleaseCompanion || kind == ir.OutputFile {
		return 0o644
	}
	return 0o755
}

func packageInputs(plan *Plan, node Node, artifacts map[string]Artifact) ([]Artifact, error) {
	var inputs []Artifact
	for _, id := range node.Inputs {
		if containsString(node.InventoryInputs, id) {
			continue
		}
		planned := Artifact{}
		for _, candidate := range plan.Graph.Artifacts {
			if candidate.ID == id {
				planned = candidate
				break
			}
		}
		if planned.ID == "" {
			return nil, e.New(e.CodePipelineDrift, "package node %q has unknown input %q", node.ID, id)
		}
		if planned.Kind == string(TierTerminalObservation) || planned.Kind == "producer-result" {
			continue
		}
		artifact, ok := artifacts[id]
		if !ok || artifact.ID != planned.ID || artifact.Kind != planned.Kind || artifact.Name != planned.Name ||
			artifact.BuildTarget != planned.BuildTarget || artifact.Component != planned.Component {
			return nil, e.New(e.CodeReleaseIncomplete, "package node %q has no exact declared input %q", node.ID, id)
		}
		inputs = append(inputs, artifact)
	}
	return inputs, nil
}

func executeBinaryPackage(ctx context.Context, plan *Plan, output Artifact, inputs []Artifact) error {
	platform, err := binaryPackagePlatform(plan, inputs)
	if err != nil {
		return err
	}
	osName, arch, _ := strings.Cut(platform, "/")
	for _, declared := range plan.Definition.Outputs {
		if declared.Name != output.Name || declared.Imager == nil {
			continue
		}
		if declared.Format != definition.OutputExecutable || declared.Platform != platform || len(declared.Components) != 1 ||
			len(inputs) != 1 || inputs[0].Kind != "host-package" || inputs[0].BuildTarget != declared.Name || inputs[0].Component != declared.Components[0] {
			return e.New(e.CodePipelineDrift, "imager package %q differs from its one declared executable producer", output.Name)
		}
		_, err := delivery.BuildImagerBundle(ctx, output.Path, delivery.BinaryBundleRequest{
			OCIRepresentation: publicationOCIRepresentation(plan), OS: osName, Arch: arch, Purpose: output.Name,
			Boot: &delivery.BinaryBootBinding{Member: declared.Imager.Member, Profile: declared.Imager.Profile},
			Files: []delivery.BinaryFileInput{{Name: declared.Imager.Member, Path: inputs[0].Path,
				InstallPath: "/efi/" + declared.Imager.Member, Mode: 0o644}},
		})
		return err
	}
	files := make([]delivery.BinaryFileInput, 0, len(inputs))
	for _, input := range inputs {
		files = append(files, delivery.BinaryFileInput{Name: input.Name, Path: input.Path,
			InstallPath: "/usr/local/bin/" + input.Name, Mode: binaryBundleMemberMode(input.Kind)})
	}
	_, err = delivery.BuildBinaryBundle(ctx, output.Path, delivery.BinaryBundleRequest{
		OCIRepresentation: publicationOCIRepresentation(plan),
		OS:                osName, Arch: arch, Purpose: output.Name, Files: files,
		Boot: localBootMockBinding(plan, output.Name),
	})
	return err
}

func publicationOCIRepresentation(plan *Plan) delivery.OCIRepresentation {
	if plan == nil || plan.Environment.Publication == nil {
		return ""
	}
	return plan.Environment.Publication.OCIRepresentation
}

func binaryPackagePlatform(plan *Plan, inputs []Artifact) (string, error) {
	platform := ""
	for _, input := range inputs {
		selected := ""
		for _, build := range plan.Builds {
			if build.Name == input.BuildTarget {
				if selected != "" {
					return "", e.New(e.CodePipelineDrift, "binary input %q has ambiguous build targets", input.ID)
				}
				selected = build.Platform
			}
		}
		if err := target.ValidateExecutablePlatform(selected); err != nil {
			return "", err
		}
		if platform != "" && selected != platform {
			return "", e.New(e.CodePipelineDrift, "binary bundle inputs have different target platforms")
		}
		platform = selected
	}
	if platform == "" {
		return "", e.New(e.CodeReleaseIncomplete, "binary bundle has no target-bound inputs")
	}
	return platform, nil
}

func packageArch(plan *Plan, inputs []Artifact) string {
	for _, input := range inputs {
		for _, buildPlan := range plan.Builds {
			if buildPlan.Name == input.BuildTarget {
				return strings.TrimPrefix(buildPlan.Platform, "linux/")
			}
		}
	}
	return "amd64"
}

func removeFactoryCarrier(path string) error {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return e.Wrap(e.CodeImmutableViolation, err, "checking stale factory carrier %s", path)
	}
	if !info.Mode().IsRegular() {
		return e.New(e.CodeImmutableViolation,
			"stale factory carrier %s is not a regular file", path)
	}
	if err := os.Remove(path); err != nil {
		return e.Wrap(e.CodeImmutableViolation, err, "removing stale factory carrier %s", path)
	}
	return nil
}
