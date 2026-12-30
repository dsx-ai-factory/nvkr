// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"bytes"
	"context"
	"path/filepath"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
)

// Descriptive evidence issued only after the original runtime owner completes
// the offline scan. This record cannot recreate an execution capability.
type packageRuntimeUse struct {
	SchemaVersion string                        `json:"schemaVersion"`
	PlanDigest    string                        `json:"planDigest"`
	Consumer      string                        `json:"consumer"`
	Tool          string                        `json:"tool"`
	Binding       pipeline.ProducedImageBinding `json:"binding"`
	SubjectDigest string                        `json:"subjectDigest"`
	SubjectSize   int64                         `json:"subjectSize"`
	Observation   string                        `json:"observation"`
	SBOM          string                        `json:"sbom"`
	ConsumerIndex string                        `json:"consumerIndex"`
	RuntimeResult string                        `json:"runtimeResult"`
}

func (record packageRuntimeUse) validate() error {
	if record.SchemaVersion != "nvkr.dev/package-runtime-use/v1" || record.Consumer == "" || record.Tool == "" || record.SubjectSize <= 0 || record.Binding.Component == "" || (record.Binding.Platform != "linux/amd64" && record.Binding.Platform != "linux/arm64") {
		return e.New(e.CodeVerifyFailed, "package runtime use lacks its exact bounded identity")
	}
	if record.Binding.LocalImageDigest == "" || (record.Binding.LocalImageDigest != record.Binding.ConfigDigest && record.Binding.LocalImageDigest != record.Binding.ManifestDigest) {
		return e.New(e.CodeVerifyFailed, "package runtime use lacks its admitted local image address")
	}
	for _, digest := range []string{record.PlanDigest, record.SubjectDigest, record.Observation, record.SBOM, record.ConsumerIndex, record.RuntimeResult, record.Binding.BuildDigest, record.Binding.ArchiveDigest, record.Binding.ManifestDigest, record.Binding.ConfigDigest} {
		if !canonical.IsDigest(digest) {
			return e.New(e.CodeVerifyFailed, "package runtime use has an invalid byte binding")
		}
	}
	return nil
}

func (owner *LocalRunResult) recordPackageRuntimeUse(ctx context.Context, plan *Plan, node Node) error {
	tool, ok := plan.runtimeToolForNode(node)
	if !ok || node.Kind != NodeSBOM || !plan.debianPublicationTarget(node.BuildTarget) {
		return e.New(e.CodeEngineCapability, "package scan has no selected runtime")
	}
	image, err := owner.borrowInternalImage(ctx, plan, tool.Name)
	if err != nil {
		return err
	}
	binding, err := image.BindingContext(ctx)
	if err != nil {
		return err
	}
	record, directory, err := expectedPackageRuntimeUse(ctx, plan, node, func(path string) (string, error) { return path, nil })
	if err != nil {
		return err
	}
	record.Binding = binding
	if err := record.validate(); err != nil {
		return err
	}
	raw, err := canonical.Marshal(record)
	if err != nil {
		return err
	}
	return writeFactoryFile(ctx, filepath.Join(directory, internalToolUseFile), raw, 0o600)
}

func expectedPackageRuntimeUse(ctx context.Context, plan *Plan, node Node, local func(string) (string, error)) (packageRuntimeUse, string, error) {
	var record packageRuntimeUse
	tool, ok := plan.runtimeToolForNode(node)
	if !ok || node.Kind != NodeSBOM || !plan.debianPublicationTarget(node.BuildTarget) || len(node.InternalTools) != 1 || node.InternalTools[0] != tool.Name {
		return record, "", e.New(e.CodeVerifyFailed, "package evidence changes its planned runtime use")
	}
	identity, err := plan.IdentityDigest()
	if err != nil {
		return record, "", err
	}
	_, artifacts := planIndex(plan)
	for _, output := range plan.LifecycleOutputs {
		if output.Name != node.BuildTarget {
			continue
		}
		root := artifacts[output.ArtifactID]
		path, err := local(artifacts["result/"+output.Name+"/"+root.Component].Path)
		if err != nil {
			return record, "", err
		}
		subject, err := readProducerResult(ctx, path)
		if err != nil {
			return record, "", err
		}
		if subject.Component != root.Component {
			return record, "", e.New(e.CodeVerifyFailed, "package runtime evidence changes its subject")
		}
		record.SubjectDigest, record.SubjectSize = subject.SHA256, subject.Size
	}
	if !canonical.IsDigest(record.SubjectDigest) || record.SubjectSize <= 0 {
		return record, "", e.New(e.CodeProvenanceMissing, "package runtime evidence lacks its exact subject")
	}
	directory, err := local(artifacts["sbom/"+node.BuildTarget].Path)
	if err != nil {
		return record, "", err
	}
	record.SchemaVersion, record.PlanDigest, record.Consumer, record.Tool = "nvkr.dev/package-runtime-use/v1", identity, node.ID, tool.Name
	for _, item := range []struct {
		path string
		out  *string
	}{
		{artifacts[tool.ObservationArtifactID].Path, &record.Observation}, {filepath.Join(artifacts[tool.SBOMArtifactID].Path, "index.json"), &record.SBOM},
		{filepath.Join(artifacts["sbom/"+node.BuildTarget].Path, "index.json"), &record.ConsumerIndex},
		{artifacts[tool.ResultArtifactID].Path, &record.RuntimeResult},
	} {
		path, err := local(item.path)
		if err != nil {
			return record, "", err
		}
		*item.out, err = digestFactoryPath(ctx, path)
		if err != nil {
			return record, "", err
		}
	}
	return record, directory, nil
}

func validatePackageRuntimeUse(ctx context.Context, plan *Plan, node Node, directory string, local func(string) (string, error)) error {
	expected, _, err := expectedPackageRuntimeUse(ctx, plan, node, local)
	if err != nil {
		return err
	}
	raw, err := readSmallFactoryFile(ctx, filepath.Join(directory, internalToolUseFile), "package runtime use")
	if err != nil {
		return e.Wrap(e.CodeProvenanceMissing, err, "package scan lacks its original runtime use")
	}
	var record packageRuntimeUse
	if err := canonical.UnmarshalExact(bytes.TrimSuffix(raw, []byte{'\n'}), &record); err != nil {
		return e.Wrap(e.CodeVerifyFailed, err, "decode package runtime use")
	}
	if err := record.validate(); err != nil {
		return err
	}
	tool, _ := plan.runtimeToolForNode(node)
	binding := record.Binding
	if binding.BuildDigest != tool.BuildDigest || binding.Component != tool.Component || binding.Platform != tool.Platform || !canonical.IsDigest(binding.ArchiveDigest) || !canonical.IsDigest(binding.ManifestDigest) || !canonical.IsDigest(binding.ConfigDigest) {
		return e.New(e.CodeVerifyFailed, "package runtime evidence changes its selected image")
	}
	expected.Binding = binding
	if expected != record {
		return e.New(e.CodeVerifyFailed, "package runtime evidence changes its completed scan")
	}
	nodes, artifacts := planIndex(plan)
	for _, id := range []string{tool.ObservationArtifactID, tool.SBOMArtifactID} {
		if err := validateInternalToolEvidenceAt(ctx, plan, tool, nodes[artifacts[id].Producer], artifacts, local); err != nil {
			return err
		}
	}
	path, err := local(artifacts[tool.ResultArtifactID].Path)
	if err != nil {
		return err
	}
	result, err := readProducerResult(ctx, path)
	if err != nil {
		return err
	}
	if result.Component != binding.Component || result.SHA256 != binding.ArchiveDigest {
		return e.New(e.CodeVerifyFailed, "package scan substitutes its runtime result")
	}
	archive, err := local(artifacts[tool.ArtifactID].Path)
	if err != nil {
		return err
	}
	return pipeline.ValidateProducedImageArchive(ctx, archive, binding)
}
