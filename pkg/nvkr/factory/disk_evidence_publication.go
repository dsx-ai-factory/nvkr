// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"context"
	"path/filepath"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/prealloc"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/sbom"
)

// Persisted evidence is descriptive until the normal publication gates authenticate it.
func validateReconciledDiskDocument(plan *Plan, output, component, subject string, bom *sbom.BOM, observed pipeline.ArtifactResult) error {
	runtimes, err := recordedDiskRuntimeToolchain(plan, output, component, observed)
	if err != nil {
		return err
	}
	if diskGuestInventory(plan, output) {
		return validateGuestDiskDocument(plan, output, component, subject, bom, runtimes...)
	}
	if diskBuildProvenance(plan, output) {
		return validateDiskBuildDocument(plan, output, component, subject, bom, runtimes...)
	}
	return e.New(e.CodeEngineCapability, "disk evidence mode is not supported")
}

type reconciledEvidenceFiles struct {
	directory string
	files     map[string][]byte
}

// prepareReconciledEvidence admits every canonical document and exact producer
// record before package output construction. The returned bytes are descriptions
// of an already-authenticated export, never a substitute for that export.
func prepareReconciledEvidence(ctx context.Context, plan *Plan, expected LifecycleOutputPlan, root *sbom.BOM,
	documents map[string]*sbom.BOM,
) (reconciledEvidenceFiles, error) {
	_, artifacts := planIndex(plan)
	rootArtifact := artifacts[expected.ArtifactID]
	if root == nil || rootArtifact.Component == "" {
		return reconciledEvidenceFiles{}, e.New(e.CodeProvenanceMissing, "reconciled evidence lacks its raw root")
	}
	if documents == nil {
		documents = make(map[string]*sbom.BOM)
	}
	if previous := documents[rootArtifact.Component]; previous != nil {
		left, err := previous.Digest()
		if err != nil {
			return reconciledEvidenceFiles{}, err
		}
		right, err := root.Digest()
		if err != nil || left != right {
			return reconciledEvidenceFiles{}, e.New(e.CodeVerifyFailed, "root inventory conflicts with component evidence")
		}
	}
	documents[rootArtifact.Component] = root
	if len(documents) != len(expected.Components) {
		return reconciledEvidenceFiles{}, e.New(e.CodeProvenanceMissing, "disk evidence does not cover every exact component slot")
	}
	set := artifacts["sbom/"+expected.Name]
	if set.Kind != "sbom-set" || set.BuildTarget != expected.Name || set.Path == "" {
		return reconciledEvidenceFiles{}, e.New(e.CodePipelineDrift, "disk output has no compiler-issued evidence set")
	}
	result := reconciledEvidenceFiles{directory: set.Path, files: make(map[string][]byte, prealloc.Hint(len(documents), 1))}
	index := &sbom.Index{SchemaVersion: sbom.IndexSchemaVersion, BuildDigest: expected.BuildDigest}
	for _, component := range expected.Components {
		bom := documents[component]
		record := artifacts["result/"+expected.Name+"/"+component]
		if record.Kind != "producer-result" || record.Component != component || record.BuildTarget != expected.Name {
			return reconciledEvidenceFiles{}, e.New(e.CodeProvenanceMissing, "disk inventory lacks its exact component producer record")
		}
		observed, err := readProducerResult(ctx, record.Path)
		if err != nil {
			return reconciledEvidenceFiles{}, err
		}
		if observed.Component != component || !canonical.IsDigest(observed.SHA256) {
			return reconciledEvidenceFiles{}, e.New(e.CodeVerifyFailed, "disk inventory producer record differs from its planned component")
		}
		if err := validateReconciledDiskDocument(plan, expected.Name, component, observed.SHA256, bom, observed); err != nil {
			return reconciledEvidenceFiles{}, err
		}
		raw, err := bom.Marshal()
		if err != nil {
			return reconciledEvidenceFiles{}, err
		}
		if len(raw) >= sbom.MaxDocumentBytes {
			return reconciledEvidenceFiles{}, e.New(e.CodeVerifyFailed, "complete disk SBOM exceeds its newline-delimited file bound")
		}
		digest, err := bom.Digest()
		if err != nil {
			return reconciledEvidenceFiles{}, err
		}
		result.files[component+".cdx.json"] = append(raw, '\n')
		index.Entries = append(index.Entries, sbom.IndexEntry{Artifact: component, SBOMDigest: digest, ArtifactSHA: observed.SHA256})
	}
	if err := index.Validate(); err != nil {
		return reconciledEvidenceFiles{}, err
	}
	raw, err := canonical.Marshal(index)
	if err != nil || len(raw) >= sbom.MaxDocumentBytes {
		return reconciledEvidenceFiles{}, e.New(e.CodeVerifyFailed, "disk evidence index exceeds its bounded canonical policy")
	}
	result.files["index.json"] = append(raw, '\n')
	return result, nil
}

// writeTo is used only beneath an invocation-private package stage. Final
// evidence membership is published with its disk wrapper, never file by file.
func (files reconciledEvidenceFiles) writeTo(ctx context.Context, directory string) error {
	for _, name := range sortedKeys(files.files) {
		if name == "." || name == ".." || filepath.Base(name) != name {
			return e.New(e.CodePipelineDrift, "disk evidence has an unsafe staged member")
		}
		if err := writeFactoryFile(ctx, filepath.Join(directory, name), files.files[name], 0o644); err != nil {
			return err
		}
	}
	return nil
}
