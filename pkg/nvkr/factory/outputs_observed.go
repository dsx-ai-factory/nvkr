// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"context"
	"io"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"sort"

	"github.com/dsx-ai-factory/nvkr/internal/prealloc"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
)

// LifecyclePayloadObservation is an independently reopened and reproduced
// lifecycle package. It is descriptive only; callers still bind it to a Run
// or signed publication through the owning lifecycle module.
type LifecyclePayloadObservation struct {
	ExecutableIndex *delivery.ExecutableIndexBinding
	ImageIndex      *delivery.ImageIndexBinding
	Digest          string
	SemanticDigest  string
	Components      []string
	// Binary bundle subjects come from the same checked producer results
	// as the observation, never a second read of the workspace.
	BuildSubjects []delivery.BuildSubject
}

// ObserveWorkspaceLifecyclePayload observes an ordinary package in a local or
// restored workspace. Factory relocates its validated Plan as well as the
// image descriptions, preserving the original compiled identity. Other formats
// retain their existing descriptive-path support. This grants no
// disk, execution, publication or qualification authority.
func ObserveWorkspaceLifecyclePayload(ctx context.Context, plan *Plan, expected LifecycleOutputPlan, workspace string, artifacts map[string]Artifact) (LifecyclePayloadObservation, error) {
	if ctx == nil || plan == nil || workspace == "" {
		return LifecyclePayloadObservation{}, e.New(e.CodeUsage, "workspace observation requires a context, Plan and workspace")
	}
	if err := ctx.Err(); err != nil {
		return LifecyclePayloadObservation{}, e.Wrap(e.CodeTimeout, err, "workspace observation canceled")
	}
	if err := plan.Validate(); err != nil {
		return LifecyclePayloadObservation{}, err
	}
	if lifecyclePackageKind(expected.Kind) != PackageImage && expected.ExecutableIndex == nil {
		return ObserveLifecyclePayload(ctx, plan, expected, artifacts)
	}
	relocated, err := relocateFactoryPlan(plan, workspace)
	if err != nil {
		return LifecyclePayloadObservation{}, err
	}
	return ObserveLifecyclePayload(ctx, relocated, expected, artifacts)
}

// observeProducerPayload owns the same-output join. Pipeline owns decoding the
// selected record and rechecking bytes against the exact producer instruction.
func producerInstructionFor(plan *Plan, input Artifact) (ir.Node, error) {
	var instruction ir.Node
	producers := 0
	for _, build := range plan.Builds {
		if build.Name != input.BuildTarget || build.Graph == nil {
			continue
		}
		for _, node := range build.Graph.Nodes {
			if node.Component == input.Component && (node.Kind == ir.KindBuild || node.Kind == ir.KindPull) {
				instruction = node
				producers++
			}
		}
	}
	if producers != 1 || instruction.OutputType != input.Kind {
		return ir.Node{}, e.New(e.CodeVerifyFailed, "output %q has no unique declared producer for %q", input.BuildTarget, input.Component)
	}
	return instruction, nil
}

// observeReleaseCompanions authenticates each pinned companion of input's
// release executable and returns its digest by delivered name.
func observeReleaseCompanions(ctx context.Context, plan *Plan, input Artifact, artifacts map[string]Artifact) (map[string]string, error) {
	instruction, err := producerInstructionFor(plan, input)
	if err != nil || instruction.ExecutableArchive == nil {
		return nil, err
	}
	digests := make(map[string]string, len(instruction.ExecutableArchive.Companions))
	for _, companion := range instruction.ExecutableArchive.Companions {
		name := path.Base(companion.Member)
		artifact, ok := artifacts[releaseCompanionID(input.BuildTarget, input.Component, name)]
		if !ok || artifact.Kind != ArtifactReleaseCompanion || artifact.Producer != input.Producer {
			return nil, e.New(e.CodeReleaseIncomplete, "output %q omits pinned companion %q of %q", input.BuildTarget, name, input.Component)
		}
		digest, err := digestFactoryPath(ctx, artifact.Path)
		if err != nil {
			return nil, classifyContext(ctx, e.Wrap(e.CodeVerifyFailed, err, "observing companion %s", artifact.ID))
		}
		if digest != companion.Digest {
			return nil, e.New(e.CodeVerifyFailed, "companion %q of %q differs from its archive member pin", name, input.Component)
		}
		digests[name] = digest
	}
	return digests, nil
}

func observeProducerPayload(ctx context.Context, plan *Plan, input Artifact, artifacts map[string]Artifact) (pipeline.ArtifactResult, error) {
	instruction, err := producerInstructionFor(plan, input)
	if err != nil {
		return pipeline.ArtifactResult{}, err
	}
	var record Artifact
	matches := 0
	for _, candidate := range artifacts {
		if candidate.Kind == "producer-result" && candidate.BuildTarget == input.BuildTarget && candidate.Component == input.Component {
			if candidate.Producer != input.Producer {
				return pipeline.ArtifactResult{}, e.New(e.CodeVerifyFailed, "output %q component %q has a foreign result producer", input.BuildTarget, input.Component)
			}
			record = candidate
			matches++
		}
	}
	if matches != 1 {
		return pipeline.ArtifactResult{}, e.New(e.CodeReleaseIncomplete, "output %q component %q has no unique producer result", input.BuildTarget, input.Component)
	}
	result, err := pipeline.ObserveResult(ctx, instruction, input.Path, record.Path)
	if err != nil {
		return pipeline.ArtifactResult{}, err
	}
	if instruction.BuilderType == ir.BuilderReleaseInventory {
		if err := observeInventoryProducer(ctx, plan, instruction, result, artifacts); err != nil {
			return pipeline.ArtifactResult{}, err
		}
	}
	if instruction.BuilderType == ir.BuilderPinnedTool && instruction.OutputType == ir.OutputOCILayout {
		if err := observeAICRValidation(ctx, instruction, input.Path, result); err != nil {
			return pipeline.ArtifactResult{}, err
		}
	}
	return result, nil
}

// ObserveLifecyclePayload verifies one compiled lifecycle output against its
// exact package inputs and producer results. Artifact paths must name the bytes
// in the execution workspace being observed.
func ObserveLifecyclePayload(ctx context.Context, plan *Plan, expected LifecycleOutputPlan, artifacts map[string]Artifact) (LifecyclePayloadObservation, error) {
	artifact, ok := artifacts[expected.ArtifactID]
	if !ok || artifact.Kind != lifecyclePackageKind(expected.Kind) {
		return LifecyclePayloadObservation{}, e.New(e.CodeReleaseIncomplete, "lifecycle output %q has no typed payload", expected.Name)
	}
	node := planNode(plan, artifact.Producer)
	if node.ID == "" {
		return LifecyclePayloadObservation{}, e.New(e.CodeReleaseIncomplete, "lifecycle output %q has no package producer", expected.Name)
	}
	if expected.Derived != nil {
		return observeDerivedInventory(ctx, plan, expected, artifact, artifacts)
	}
	if expected.ExecutableIndex != nil {
		return observeExecutableIndex(ctx, plan, expected, artifact, artifacts)
	}
	if expected.ImageIndex != nil {
		if artifact.Kind != PackageImage {
			return LifecyclePayloadObservation{}, e.New(e.CodeVerifyFailed, "image index on non-image output")
		}
		return observeImageIndex(ctx, plan, expected, artifact, artifacts)
	}
	if expected.Kind == PackageDebian {
		matched := false
		for _, candidate := range plan.LifecycleOutputs {
			matched = matched || reflect.DeepEqual(candidate, expected)
		}
		if !matched {
			return LifecyclePayloadObservation{}, e.New(e.CodeVerifyFailed, "Debian observation changes exact lifecycle requirements")
		}
		if len(expected.Components) != 1 || artifact.Component != expected.Components[0] || artifact.Kind != "host-package" {
			return LifecyclePayloadObservation{}, e.New(e.CodeVerifyFailed, "Debian output changes original named producer")
		}
		instruction, err := producerInstructionFor(plan, artifact)
		if err != nil {
			return LifecyclePayloadObservation{}, err
		}
		if instruction.Kind != ir.KindBuild || instruction.Component != expected.Components[0] || instruction.OutputType != "host-package" {
			return LifecyclePayloadObservation{}, e.New(e.CodeVerifyFailed, "Debian output has no original source producer")
		}
		resultArtifact, ok := artifacts["result/"+expected.Name+"/"+artifact.Component]
		if !ok || resultArtifact.Kind != "producer-result" || resultArtifact.Producer != artifact.Producer || resultArtifact.Component != artifact.Component || resultArtifact.BuildTarget != expected.Name {
			return LifecyclePayloadObservation{}, e.New(e.CodeReleaseIncomplete, "Debian output omits its exact producer record")
		}
		info, err := os.Lstat(artifact.Path)
		if err != nil {
			return LifecyclePayloadObservation{}, e.Wrap(e.CodeVerifyFailed, err, "opening original Debian producer")
		}
		if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > pipeline.MaxBuildMaterialBytes {
			return LifecyclePayloadObservation{}, e.New(e.CodeEngineCapability, "Debian producer is not one bounded original regular file")
		}
		result, err := pipeline.AuthenticateResultForConsumption(ctx, instruction, artifact.Path, resultArtifact.Path)
		if err != nil {
			return LifecyclePayloadObservation{}, err
		}
		if result.Size <= 0 || result.Size > pipeline.MaxBuildMaterialBytes {
			return LifecyclePayloadObservation{}, e.New(e.CodeEngineCapability, "Debian producer exceeds regular-file admission")
		}
		return LifecyclePayloadObservation{Digest: result.SHA256, SemanticDigest: result.SHA256, Components: append([]string(nil), expected.Components...)}, nil
	}
	if node.ImageIndex != nil || node.ExecutableIndex != nil {
		return LifecyclePayloadObservation{}, e.New(e.CodeVerifyFailed, "native output cannot omit image index requirements")
	}
	components := append([]string(nil), expected.Components...)
	buildName := ""
	buildPlatform := ""
	for _, build := range plan.Builds {
		if build.Name == expected.Name && build.BuildDigest == expected.BuildDigest {
			if buildName != "" {
				return LifecyclePayloadObservation{}, e.New(e.CodeVerifyFailed, "lifecycle output %q has an ambiguous build identity", expected.Name)
			}
			buildName = build.Name
			buildPlatform = build.Platform
		}
	}
	if buildName == "" {
		return LifecyclePayloadObservation{}, e.New(e.CodeReleaseIncomplete, "lifecycle output %q has no exact build", expected.Name)
	}
	checkedResults := make(map[string]pipeline.ArtifactResult, len(expected.Components))
	companions := map[string]string{}
	verifyRawResults := func() error {
		seen := map[string]bool{}
		for _, inputID := range node.Inputs {
			if containsString(node.InventoryInputs, inputID) {
				continue
			}
			input := artifacts[inputID]
			if input.BuildTarget == "" || input.Component == "" || input.Kind == "producer-result" || input.Kind == ArtifactReleaseCompanion {
				continue
			}
			if input.BuildTarget != buildName {
				return e.New(e.CodeVerifyFailed, "lifecycle output %q carries foreign producer %q", expected.Name, input.BuildTarget)
			}
			if seen[input.Component] {
				return e.New(e.CodeVerifyFailed, "lifecycle output %q has ambiguous producer bytes for %q", expected.Name, input.Component)
			}
			seen[input.Component] = true
			result, err := observeProducerPayload(ctx, plan, input, artifacts)
			if err != nil {
				return err
			}
			checkedResults[input.Component] = result
			pinned, err := observeReleaseCompanions(ctx, plan, input, artifacts)
			if err != nil {
				return err
			}
			for name, digest := range pinned {
				if _, exists := companions[name]; exists {
					return e.New(e.CodeVerifyFailed, "lifecycle output %q repeats companion %q", expected.Name, name)
				}
				companions[name] = digest
			}
		}
		if len(seen) != len(expected.Components) {
			return e.New(e.CodeVerifyFailed, "lifecycle output %q producer membership differs from its plan binding", expected.Name)
		}
		for _, component := range expected.Components {
			if !seen[component] {
				return e.New(e.CodeVerifyFailed, "lifecycle output %q omits producer bytes for %q", expected.Name, component)
			}
		}
		return nil
	}
	switch artifact.Kind {
	case PackageImage:
		if err := verifyRawResults(); err != nil {
			return LifecyclePayloadObservation{}, err
		}
		image, err := inspectFactoryImage(ctx, plan, artifact)
		if err != nil {
			return LifecyclePayloadObservation{}, err
		}
		expectedDigest, err := reproduceLifecyclePackage(ctx, plan, artifact, artifacts)
		if err != nil {
			return LifecyclePayloadObservation{}, err
		}
		if expectedDigest != image.ManifestDigest {
			return LifecyclePayloadObservation{}, e.New(e.CodeVerifyFailed, "image output %q differs from its observed producer archive", expected.Name)
		}
		return LifecyclePayloadObservation{Digest: image.ManifestDigest, SemanticDigest: image.ManifestDigest, Components: components}, nil
	case PackageBinaryBundle:
		if err := verifyRawResults(); err != nil {
			return LifecyclePayloadObservation{}, err
		}
		bundle, inspection, err := delivery.InspectBinaryBundle(ctx, artifact.Path)
		if err != nil {
			return LifecyclePayloadObservation{}, err
		}
		if bundle.OS+"/"+bundle.Arch != buildPlatform {
			return LifecyclePayloadObservation{}, e.New(e.CodeVerifyFailed, "lifecycle output %q bundle platform differs from its exact build target", expected.Name)
		}
		member, err := imagerBundleMember(plan, expected.Name, buildPlatform, bundle)
		if err != nil {
			return LifecyclePayloadObservation{}, err
		}
		components = components[:0]
		var subjects []delivery.BuildSubject
		delivered := 0
		for _, entry := range bundle.Entries {
			if digest, ok := companions[entry.Name]; ok {
				if entry.SHA256 != digest || entry.Mode&0o111 != 0 {
					return LifecyclePayloadObservation{}, e.New(e.CodeVerifyFailed, "lifecycle output %q companion %q differs from its pin", expected.Name, entry.Name)
				}
				delivered++
				continue
			}
			name := entry.Name
			if member != "" && name == member && len(expected.Components) == 1 {
				// An imager bundle names its one entry after the declared member.
				name = expected.Components[0]
			}
			components = append(components, name)
			resultRecord, ok := checkedResults[name]
			if !ok || resultRecord.SHA256 != entry.SHA256 || resultRecord.Size != entry.Size {
				return LifecyclePayloadObservation{}, e.New(e.CodeVerifyFailed, "lifecycle output %q component %q has no exact producer result", expected.Name, name)
			}
			subjects = append(subjects, delivery.BuildSubject{Component: entry.Name, Digest: resultRecord.SHA256})
		}
		if !equalFactoryStrings(components, expected.Components) || delivered != len(companions) {
			return LifecyclePayloadObservation{}, e.New(e.CodeVerifyFailed, "lifecycle output %q members differ from its plan binding", expected.Name)
		}
		descriptor, err := delivery.PayloadDescriptor(ctx, artifact.Path)
		if err != nil {
			return LifecyclePayloadObservation{}, err
		}
		return LifecyclePayloadObservation{Digest: descriptor.Digest, SemanticDigest: inspection.SemanticDigest, Components: components, BuildSubjects: subjects}, nil
	case PackageAPT:
		repository, err := delivery.InspectAPTRepository(ctx, artifact.Path)
		if err != nil {
			return LifecyclePayloadObservation{}, err
		}
		if err := verifyRawResults(); err != nil {
			return LifecyclePayloadObservation{}, err
		}
		expectedDigest, err := reproduceLifecyclePackage(ctx, plan, artifact, artifacts)
		if err != nil || expectedDigest != repository.Digest {
			return LifecyclePayloadObservation{}, e.New(e.CodeVerifyFailed, "lifecycle APT output %q differs from independently reproduced package bytes", expected.Name)
		}
		return LifecyclePayloadObservation{Digest: repository.Digest, SemanticDigest: repository.Digest, Components: components}, nil
	case PackageHelm:
		if len(expected.Components) != 0 {
			if err := verifyRawResults(); err != nil {
				return LifecyclePayloadObservation{}, err
			}
		}
		descriptor, err := delivery.PayloadDescriptor(ctx, artifact.Path)
		if err != nil {
			return LifecyclePayloadObservation{}, err
		}
		expectedDigest, err := reproduceLifecyclePackage(ctx, plan, artifact, artifacts)
		if err != nil {
			return LifecyclePayloadObservation{}, e.Wrap(e.CodeVerifyFailed, err, "independently reproduce lifecycle Helm output %q", expected.Name)
		}
		if expectedDigest != descriptor.Digest {
			return LifecyclePayloadObservation{}, e.New(e.CodeVerifyFailed, "lifecycle Helm output %q differs from independently reproduced package (%s != %s)", expected.Name, descriptor.Digest, expectedDigest)
		}
		return LifecyclePayloadObservation{Digest: descriptor.Digest, SemanticDigest: descriptor.Digest, Components: components}, nil
	case PackageBundle:
		if err := verifyRawResults(); err != nil {
			return LifecyclePayloadObservation{}, err
		}
		descriptor, payload, err := delivery.ReadArtifact(ctx, artifact.Path)
		if err != nil {
			return LifecyclePayloadObservation{}, err
		}
		if descriptor.ArtifactType != delivery.MediaBundle && descriptor.ArtifactType != delivery.MediaAICRArtifact {
			return LifecyclePayloadObservation{}, e.New(e.CodeVerifyFailed, "bundle output %q has the wrong artifact media type", expected.Name)
		}
		expectedDigest, err := reproduceLifecyclePackage(ctx, plan, artifact, artifacts)
		if err != nil {
			return LifecyclePayloadObservation{}, err
		}
		if expectedDigest != descriptor.Digest {
			return LifecyclePayloadObservation{}, e.New(e.CodeVerifyFailed, "bundle output %q differs from independently reproduced package", expected.Name)
		}
		return LifecyclePayloadObservation{Digest: descriptor.Digest, SemanticDigest: pipeline.FileDigest(payload), Components: components}, nil
	default:
		return LifecyclePayloadObservation{}, e.New(e.CodeEngineCapability, "package kind %q cannot be observed for lifecycle output", artifact.Kind)
	}
}

func lifecyclePublicationOutputs(ctx context.Context, plan *Plan, node Node, artifacts map[string]Artifact) ([]delivery.Output, error) {
	return lifecyclePublicationOutputsForSelection(ctx, plan, node, artifacts, selectedPublicationOutputs(plan, node))
}

// publicationPayloadInputs limits what reproduction can read. It is not the
// Plan's artifact index: attestation and publication still need the full graph.
func publicationPayloadInputs(node Node, expected LifecycleOutputPlan, artifacts map[string]Artifact) (map[string]Artifact, error) {
	artifact, ok := artifacts[expected.ArtifactID]
	if !ok || artifact.Kind != lifecyclePackageKind(expected.Kind) {
		return nil, e.New(e.CodeReleaseIncomplete, "lifecycle output %q has no typed payload", expected.Name)
	}
	visible := make(map[string]Artifact, prealloc.Hint(len(node.Inputs), 1))
	visible[artifact.ID] = artifact
	for _, id := range node.Inputs {
		visible[id] = artifacts[id]
	}
	return visible, nil
}

func lifecyclePublicationOutputsForSelection(ctx context.Context, plan *Plan, node Node, artifacts map[string]Artifact, selected []LifecycleOutputPlan) ([]delivery.Output, error) {
	var outputs []delivery.Output
	for _, expected := range selected {
		if expected.Kind == PackageDiskImage {
			if !containsString(node.Inputs, "package/"+expected.Name) || !containsString(node.Inputs, expected.ArtifactID) {
				return nil, e.New(e.CodeReleaseIncomplete, "publication omits exact disk wrapper and raw subject")
			}
			output, err := ObserveDiskPublicationPayload(ctx, plan, expected, artifacts)
			if err != nil {
				return nil, err
			}
			outputs = append(outputs, output)
			continue
		}
		visible, err := publicationPayloadInputs(node, expected, artifacts)
		if err != nil {
			return nil, err
		}
		observation, err := ObserveLifecyclePayload(ctx, plan, expected, visible)
		if err != nil {
			return nil, err
		}
		components := observation.Components
		payloadDigest := observation.Digest
		if !equalFactoryStrings(components, expected.Components) || payloadDigest == "" || expected.BuildDigest == "" {
			return nil, e.New(e.CodeVerifyFailed, "lifecycle output %q payload differs from its exact plan binding", expected.Name)
		}
		bound := delivery.Output{Name: expected.Name, Kind: expected.Kind,
			ExecutableIndex: observation.ExecutableIndex.Clone(),
			Derived:         expected.Derived.Clone(),
			Digest:          payloadDigest, BuildDigest: expected.BuildDigest, ImageIndex: observation.ImageIndex.Clone(), Components: append([]string(nil), components...)}
		outputs = append(outputs, bound)
	}
	sort.Slice(outputs, func(i, j int) bool { return outputs[i].Name < outputs[j].Name })
	if err := ValidateLifecycleOutputs(selected, outputs); err != nil {
		return nil, err
	}
	return outputs, nil
}

// imagerBundleMember returns the member an imager output declares, after
// checking the bundle's inspected original binding and its one packaged
// member. Other outputs return "" and may not carry a binding.
func imagerBundleMember(plan *Plan, output, platform string, bundle delivery.BinaryBundle) (string, error) {
	for _, declared := range plan.Definition.Outputs {
		if declared.Name != output || declared.Imager == nil {
			continue
		}
		if declared.Format != definition.OutputExecutable || declared.Platform != platform || len(declared.Components) != 1 {
			return "", e.New(e.CodeVerifyFailed, "imager output %q differs from its one declared executable producer", output)
		}
		entry, err := bundle.BootMember(definition.BootImager{Output: output, Member: declared.Imager.Member,
			Profile: declared.Imager.Profile, Platform: platform})
		if err != nil {
			return "", err
		}
		// Packaging writes exactly this one regular member and no release metadata.
		if len(bundle.Entries) != 1 || entry.Mode != 0o644 || entry.InstallPath != "/efi/"+entry.Name ||
			bundle.ReleaseSetDigest != "" || bundle.InventoryDigest != "" {
			return "", e.New(e.CodeVerifyFailed, "imager output %q bundle differs from its one packaged member", output)
		}
		return entry.Name, nil
	}
	if bundle.Boot != nil && localBootMockBinding(plan, output) == nil {
		return "", e.New(e.CodeVerifyFailed, "lifecycle output %q carries an undeclared boot binding", output)
	}
	return "", nil
}

func reproduceLifecyclePackage(ctx context.Context, plan *Plan, artifact Artifact, artifacts map[string]Artifact) (string, error) {
	stage, err := os.MkdirTemp(filepath.Dir(artifact.Path), ".lifecycle-reproduce-*")
	if err != nil {
		return "", e.Wrap(e.CodeInternal, err, "creating lifecycle package reproduction stage")
	}
	defer func() { _ = os.RemoveAll(stage) }()
	clone := make(map[string]Artifact, len(artifacts))
	for id, value := range artifacts {
		clone[id] = value
	}
	reproduced := artifact
	reproduced.Path = filepath.Join(stage, "output")
	clone[artifact.ID] = reproduced
	node := planNode(plan, artifact.Producer)
	if err := executePackage(ctx, plan, node, clone, io.Discard); err != nil {
		return "", err
	}
	switch artifact.Kind {
	case PackageImage:
		image, err := inspectFactoryImage(ctx, plan, reproduced)
		if err != nil {
			return "", err
		}
		return image.ManifestDigest, nil
	case PackageAPT:
		result, err := delivery.InspectAPTRepository(ctx, reproduced.Path)
		if err != nil {
			return "", err
		}
		return result.Digest, nil
	case PackageHelm, PackageBundle:
		result, err := delivery.PayloadDescriptor(ctx, reproduced.Path)
		if err != nil {
			return "", err
		}
		return result.Digest, nil
	default:
		return "", e.New(e.CodeEngineCapability, "package kind %q cannot be reproduced for lifecycle binding", artifact.Kind)
	}
}

func planNode(plan *Plan, id string) Node {
	for _, node := range plan.Graph.Nodes {
		if node.ID == id {
			return node
		}
	}
	return Node{}
}

// ValidateLifecycleOutputs owns the exact join from compiled output requirements
// to observed public payloads, including each output name and build identity.
func ValidateLifecycleOutputs(expected []LifecycleOutputPlan, observed []LifecycleBoundOutput) error {
	outputs := make(map[string]LifecycleBoundOutput, len(observed))
	for _, output := range observed {
		if _, exists := outputs[output.Name]; exists || lifecyclePackageKind(output.Kind) == "" || !canonical.IsDigest(output.Digest) ||
			!canonical.IsDigest(output.BuildDigest) || (output.Kind != "helm-oci" && output.Derived == nil && len(output.Components) == 0) {
			return e.New(e.CodeVerifyFailed, "lifecycle outputs are not unique exact payload bindings")
		}
		if err := output.Validate(); err != nil {
			return err
		}
		outputs[output.Name] = output
	}
	if len(outputs) != len(expected) {
		return e.New(e.CodeReleaseIncomplete, "lifecycle output observation count differs from its plan")
	}
	for _, want := range expected {
		got, ok := outputs[want.Name]
		if (want.ExecutableIndex == nil) != (got.ExecutableIndex == nil) {
			return e.New(e.CodeVerifyFailed, "output %q changes executable aggregate membership", want.Name)
		}
		if want.ExecutableIndex != nil {
			if err := want.ExecutableIndex.ValidateFor(want.Name, want.BuildDigest, want.Components); err != nil {
				return err
			}
			if err := got.ExecutableIndex.Validate(); err != nil {
				return err
			}
			if !equalFactoryStrings(want.ExecutableIndex.RequiredPlatforms, got.ExecutableIndex.Description.RequiredPlatforms) {
				return e.New(e.CodeVerifyFailed, "output %q changes executable platforms", want.Name)
			}
			for i, child := range want.ExecutableIndex.Children {
				observed := got.ExecutableIndex.Builds[i]
				if child.Platform != observed.Platform || child.BuildDigest != observed.BuildDigest {
					return e.New(e.CodeVerifyFailed, "output %q changes native executable build", want.Name)
				}
			}
		}
		if (want.ImageIndex == nil) != (got.ImageIndex == nil) {
			return e.New(e.CodeVerifyFailed, "output %q changes aggregate membership", want.Name)
		}
		if want.ImageIndex != nil {
			if err := want.ImageIndex.ValidateFor(want.Name, want.BuildDigest, want.Components); err != nil {
				return err
			}
			if err := got.ImageIndex.Validate(); err != nil {
				return err
			}
			if !equalFactoryStrings(want.ImageIndex.RequiredPlatforms, got.ImageIndex.RequiredPlatforms) {
				return e.New(e.CodeVerifyFailed, "output %q changes required platforms", want.Name)
			}
			for i, child := range want.ImageIndex.Children {
				observed := got.ImageIndex.Children[i]
				if child.Platform != observed.Platform || child.BuildDigest != observed.BuildDigest || child.Component != observed.Component {
					return e.New(e.CodeVerifyFailed, "output %q changes native build binding", want.Name)
				}
			}
		}
		if !ok || got.Kind != want.Kind || got.BuildDigest != want.BuildDigest || !equalFactoryStrings(got.Components, want.Components) || !reflect.DeepEqual(got.Derived, want.Derived) {
			return e.New(e.CodeVerifyFailed, "lifecycle output %q changes its build or component binding", want.Name)
		}
	}
	return nil
}

func equalFactoryStrings(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index] != right[index] {
			return false
		}
	}
	return true
}
