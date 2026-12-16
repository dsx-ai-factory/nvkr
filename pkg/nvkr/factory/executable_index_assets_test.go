// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/sbom"
)

const executableAssetScanner = "#!/bin/sh\nprintf '%s' '{\"bomFormat\":\"CycloneDX\",\"specVersion\":\"1.5\",\"components\":[{\"type\":\"library\",\"name\":\"dependency\",\"version\":\"1.0.0\",\"purl\":\"pkg:generic/dependency@1.0.0\"}]}'\n"

func executableAssetPlan(t *testing.T, scan bool) *Plan {
	t.Helper()
	plan := archiveAssetPlan(t)
	output := &plan.Definition.Outputs[0]
	output.Platform = ""
	output.Platforms = []string{"linux/amd64", "linux/arm64"}
	output.Components = []string{"nico-sim-runtime-assets", "nico-simctl"}
	plan.Definition.SBOMTool = ""
	if scan {
		plan.Definition.SBOMTool = "syft"
		plan.CatalogSnapshot.Tools["syft"] = fileSBOMFixturePin("amd64", []byte(executableAssetScanner))
	}
	return compileImageIndexFixture(t, plan, plan.Environment)
}

func exerciseExecutableAssetSBOM(t *testing.T, scan bool) {
	t.Helper()
	observed := packageExecutableFixture(t, executableAssetPlan(t, scan), "package/assets", scan)
	for i, child := range observed.ExecutableIndex.Description.Children {
		if !slices.Equal(child.Executables, []string{"nico-simctl"}) || len(child.Record.Entries) != 2 || len(observed.ExecutableIndex.Builds[i].BuildSubjects) != 2 {
			t.Fatalf("mixed child lost executable or asset membership: %+v", child)
		}
	}
}

// packageExecutableFixture writes each native producer's bytes and result,
// then packages and observes the Plan's first lifecycle output.
func packageExecutableFixture(t *testing.T, plan *Plan, packageID string, scan bool) LifecyclePayloadObservation {
	t.Helper()
	_, artifacts := planIndex(plan)
	root := t.TempDir()
	for id, artifact := range artifacts {
		artifact.Path = filepath.Join(root, artifact.Path)
		artifacts[id] = artifact
	}
	if scan {
		if err := writeFactoryFile(t.Context(), artifacts["tool/syft"].Path, []byte(executableAssetScanner), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	node := planNode(plan, packageID)
	for _, child := range node.ExecutableIndex.Children {
		for _, component := range child.Components {
			artifact := artifacts["artifact/"+child.BuildTarget+"/"+component]
			instruction, err := producerInstructionFor(plan, artifact)
			if err != nil {
				t.Fatal(err)
			}
			body := []byte(child.Platform + ":" + component)
			if artifact.Kind == "tarball" {
				body = archiveAssetBytes(t)
				kind, err := plan.sbomPayloadKind(artifact)
				if err != nil || kind != "file-archive" {
					t.Fatalf("archive classification = %q, %v", kind, err)
				}
				// Exercise the archive reader on every host; scanner subprocesses
				// require Linux and are covered by the separate execution case.
				inventory, err := sbom.InspectDependencies(t.Context(), writeAssetArchive(t, body), pipeline.FileDigest(body), kind, sbom.Scanner{})
				if err != nil || len(inventory.Components) != 2 {
					t.Fatalf("archive inventory = %+v, %v", inventory, err)
				}
			}
			if err := writeFactoryFile(t.Context(), artifact.Path, body, 0o755); err != nil {
				t.Fatal(err)
			}
			record := pipeline.ArtifactResult{Component: component, OutputType: instruction.OutputType, SHA256: pipeline.FileDigest(body),
				Size: int64(len(body)), Toolchain: instruction.Toolchain, BuilderType: instruction.BuilderType, Path: instruction.ArtifactPath}
			raw, err := canonical.Marshal(record)
			if err != nil {
				t.Fatal(err)
			}
			if err := writeFactoryFile(t.Context(), artifacts["result/"+child.BuildTarget+"/"+component].Path, raw, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if err := executeSBOM(t.Context(), plan, planNode(plan, child.BuildTarget+"/sbom"), artifacts, io.Discard); err != nil {
			t.Fatal(err)
		}
	}
	if err := executePackage(t.Context(), plan, node, artifacts, io.Discard); err != nil {
		t.Fatal(err)
	}
	observed, err := ObserveLifecyclePayload(t.Context(), plan, plan.LifecycleOutputs[0], artifacts)
	if err != nil {
		t.Fatal(err)
	}
	return observed
}

func writeAssetArchive(t *testing.T, body []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "assets.tar")
	if err := os.WriteFile(path, body, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestExecutableIndexMixedAssetSBOMAndPackaging(t *testing.T) {
	exerciseExecutableAssetSBOM(t, false)
}

func TestExecutableIndexMixedAssetScannerAndPackaging(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("held scanner execution requires Linux")
	}
	exerciseExecutableAssetSBOM(t, true)
}

func TestExecutableIndexSourceIdentityIncludesAsset(t *testing.T) {
	plan := executableAssetPlan(t, false)
	for i := range plan.Builds {
		for j := range plan.Builds[i].ResolvedComponents {
			component := &plan.Builds[i].ResolvedComponents[j]
			if component.Name == "nico-sim-runtime-assets" {
				component.Repo = "https://example.test/asset-source"
			}
		}
	}
	identity, err := executableIndexIdentity(plan, "assets", plan.LifecycleOutputs[0].ExecutableIndex)
	if err != nil || len(identity.Sources) != 2 {
		t.Fatalf("mixed source identity = %+v, %v", identity, err)
	}
	found := false
	for _, source := range identity.Sources {
		found = found || source.Repository == "https://example.test/asset-source"
	}
	if !found {
		t.Fatal("asset's pinned source identity was omitted")
	}
}
