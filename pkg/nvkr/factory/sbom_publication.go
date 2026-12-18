// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/buildgraph"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/heldfile"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/sbom"
)

// sbomPublicationObjects reopens evidence once and returns those exact held bytes.
// Packaging and hosted finalization share this subject/index/scanner validation.
// These objects gain issuer authentication only when their enclosing root is signed.
func sbomPublicationObjects(ctx context.Context, plan *Plan, artifact Artifact, artifacts map[string]Artifact, local func(string) (string, error)) ([]delivery.ObjectInput, error) {
	path, err := local(artifact.Path)
	if err != nil {
		return nil, err
	}
	node := planNode(plan, artifact.Producer)
	if err := validateInternalToolUseEvidence(ctx, plan, node, path, artifacts, local); err != nil {
		return nil, err
	}
	raw, err := readFactorySBOMFile(ctx, filepath.Join(path, "index.json"), "hosted SBOM index")
	if err != nil {
		return nil, e.Wrap(e.CodeProvenanceMissing, err, "reading hosted SBOM index")
	}
	var index sbom.Index
	if err := canonical.UnmarshalExact(bytes.TrimSuffix(raw, []byte{'\n'}), &index); err != nil {
		return nil, e.Wrap(e.CodeProvenanceMissing, err, "decoding hosted SBOM index")
	}
	if err := index.Validate(); err != nil {
		return nil, err
	}
	results := map[string]pipeline.ArtifactResult{}
	for _, inputID := range node.Inputs {
		if containsString(node.InventoryInputs, inputID) {
			continue
		}
		input := artifacts[inputID]
		if input.Kind != "producer-result" || plan.internalToolInput(node, input) {
			continue
		}
		inputPath, err := local(input.Path)
		if err != nil {
			return nil, err
		}
		result, err := readProducerResult(ctx, inputPath)
		if err != nil {
			return nil, e.Wrap(e.CodeProvenanceMissing, err, "reading hosted producer result")
		}
		if result.Component != input.Component || input.BuildTarget != artifact.BuildTarget || results[result.Component].Component != "" {
			return nil, e.New(e.CodeVerifyFailed, "SBOM producer identity is ambiguous")
		}
		results[result.Component] = result
	}
	var selected BuildPlan
	for _, build := range plan.Builds {
		if build.Name == artifact.BuildTarget {
			selected = build
		}
	}
	buildDigest := selected.BuildDigest
	if index.BuildDigest != buildDigest || buildDigest == "" {
		return nil, e.New(e.CodeVerifyFailed, "SBOM index has the wrong build")
	}
	indexDigest, err := index.Digest()
	if err != nil {
		return nil, err
	}
	objects := []delivery.ObjectInput{{Name: "sbom-index-" + strings.TrimPrefix(indexDigest, "sha256:"), Kind: "sbom-index", ArtifactType: "application/vnd.nvkr.sbom-index.v2+json", LayerMediaType: "application/vnd.nvkr.sbom-index.v2+json", SemanticDigest: indexDigest, Bytes: raw}}
	if len(results) != len(index.Entries) {
		return nil, e.New(e.CodeProvenanceMissing, "hosted SBOM index does not cover every producer result")
	}
	for _, entry := range index.Entries {
		result, ok := results[entry.Artifact]
		if !ok || entry.ArtifactSHA != result.SHA256 {
			return nil, e.New(e.CodeVerifyFailed, "hosted SBOM entry %q has the wrong subject", entry.Artifact)
		}
		bomRaw, err := readFactorySBOMFile(ctx, filepath.Join(path, entry.Artifact+".cdx.json"), "hosted per-artifact SBOM")
		if err != nil {
			return nil, e.Wrap(e.CodeProvenanceMissing, err, "reading hosted per-artifact SBOM")
		}
		var bom sbom.BOM
		if err := canonical.UnmarshalExact(bytes.TrimSuffix(bomRaw, []byte{'\n'}), &bom); err != nil {
			return nil, e.Wrap(e.CodeProvenanceMissing, err, "decoding hosted per-artifact SBOM")
		}
		digest, err := bom.Digest()
		if err != nil || digest != entry.SBOMDigest {
			return nil, e.New(e.CodeVerifyFailed, "hosted per-artifact SBOM %q differs from its index", entry.Artifact)
		}
		if len(bom.Metadata.Component.Hashes) != 1 || "sha256:"+bom.Metadata.Component.Hashes[0].Content != entry.ArtifactSHA || bom.Metadata.Component.Name != entry.Artifact {
			return nil, e.New(e.CodeVerifyFailed, "hosted SBOM subject differs from its producer")
		}
		for _, prop := range bom.Metadata.Props {
			if prop.Name == "nvkr:buildDigest" && prop.Value != buildDigest {
				return nil, e.New(e.CodeVerifyFailed, "SBOM document has the wrong build")
			}
		}
		objects = append(objects, delivery.ObjectInput{Name: "sbom-" + strings.TrimPrefix(digest, "sha256:"), Kind: "sbom", ArtifactType: "application/vnd.cyclonedx+json", LayerMediaType: "application/vnd.cyclonedx+json", SemanticDigest: digest, Bytes: bomRaw})
		if plan.hasCompiledDiskTarget(artifact.BuildTarget, artifacts) {
			if err := validateReconciledDiskDocument(plan, artifact.BuildTarget, entry.Artifact, entry.ArtifactSHA, &bom, result); err != nil {
				return nil, err
			}
			continue
		}
		if selectedScanner := sbomToolName(plan, node); selectedScanner != "" || plan.hasBundleTarget(artifact.BuildTarget) {
			kind, producer := "", ""
			for _, inputID := range node.Inputs {
				input := artifacts[inputID]
				if input.Component == entry.Artifact && input.BuildTarget == node.BuildTarget && input.Kind != "producer-result" {
					var err error
					kind, err = plan.sbomPayloadKind(input)
					if err != nil {
						return nil, err
					}
					producer = input.Producer
				}
			}
			method, scanner := "", ""
			for _, property := range bom.Metadata.Props {
				if property.Name == "nvkr:dependencyInspection" {
					method = property.Value
				}
				if property.Name == "nvkr:dependencyScannerDigest" {
					scanner = property.Value
				}
			}
			if (kind == "file" || kind == "bundle-material") && selectedScanner == "" {
				if method != "" || scanner != "" || len(bom.Dependencies) != 0 {
					return nil, e.New(e.CodeVerifyFailed, "composition-only SBOM claims dependency inspection")
				}
				continue
			}
			if len(bom.Components) == 0 && kind != "file" {
				return nil, e.New(e.CodeProvenanceMissing, "hosted SBOM omits required dependency inventory")
			}
			matches := false
			switch kind {
			case "imager":
				// A self-consistent replacement document and index are not
				// enough. Reproduce the projection from the report the open Run
				// holds for the named producer; no file can supply that report.
				report, err := plan.runOwner.imagerReport(ctx, plan, producer, result.SHA256)
				if err != nil {
					return nil, err
				}
				resolved := &buildgraph.Resolved{Platform: selected.Platform, Components: selected.ResolvedComponents}
				sources, _, err := sbom.PerArtifact(resolved, buildDigest, map[string]string{entry.Artifact: result.SHA256})
				if err != nil {
					return nil, err
				}
				expected, err := sbom.WithImagerInventory(sources[entry.Artifact], selected.Platform, report)
				if err != nil {
					return nil, err
				}
				want, err := expected.Digest()
				if err != nil || want != digest {
					return nil, e.New(e.CodeVerifyFailed, "imager SBOM differs from its in-build package manifest")
				}
				matches = true
			case "file":
				matches = method == sbom.FilePayloadMethod && scanner == toolExecutableDigest(plan, selectedScanner)
			case "tarball":
				matches = method == "helm-manifests/v1" && scanner == ""
			case "bundle-archive", "bundle-layout":
				matches = method == sbom.BundleFilesMethod && scanner == ""
			case "file-archive":
				matches = method == "archive-content/v1" && scanner == ""
			case "host-package":
				if plan.debianPublicationTarget(artifact.BuildTarget) {
					profile, err := debianPublicationInspectionProfile(plan)
					if err != nil {
						return nil, err
					}
					platform, reader := "", ""
					for _, build := range plan.Builds {
						if build.Name == artifact.BuildTarget {
							platform = build.Platform
						}
					}
					for _, property := range bom.Metadata.Props {
						if property.Name == "nvkr:packageReaderDigest" {
							reader = property.Value
						}
					}
					matches = scanner == profile.ScannerDigest && reader == profile.PackageReaderDigest && sbom.ValidateDebianPayloadEvidence(&bom, platform, entry.ArtifactSHA) == nil
				} else {
					matches = method == "syft-cyclonedx/v1" && scanner == toolExecutableDigest(plan, selectedScanner)
				}
			case "oci-image":
				matches = method == "syft-cyclonedx/v1" && scanner == toolExecutableDigest(plan, selectedScanner)
			}
			if !matches {
				return nil, e.New(e.CodeVerifyFailed, "hosted SBOM inspection does not match the planned scanner")
			}
		}
	}
	return objects, nil
}

func readFactorySBOMFile(ctx context.Context, path, label string) ([]byte, error) {
	held, err := heldfile.OpenContext(ctx, path, heldfile.Options{Label: label, MaxBytes: sbom.MaxDocumentBytes})
	if err != nil {
		return nil, classifyContext(ctx, e.Wrap(e.CodeProvenanceMissing, err, "opening bounded complete SBOM"))
	}
	defer func() { _ = held.Close() }()
	raw, err := held.ReadAllContext(ctx, sbom.MaxDocumentBytes)
	if err != nil {
		return nil, classifyContext(ctx, e.Wrap(e.CodeVerifyFailed, err, "reading bounded complete SBOM"))
	}
	return raw, nil
}
