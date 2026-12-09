// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/sbom"
)

// Synthetic native files/results exercise the publication joins, not execution.
func executableObservationFixture(t *testing.T) (*Plan, Node, map[string]Artifact) {
	t.Helper()
	plan := executableIndexTestPlan(t)
	plan.Environment.Publication.Mode = ""
	plan = compileImageIndexFixture(t, plan, plan.Environment)
	root := t.TempDir()
	_, artifacts := planIndex(plan)
	for id, artifact := range artifacts {
		artifact.Path = filepath.Join(root, artifact.Path)
		artifacts[id] = artifact
	}
	node := planNode(plan, "package/nvkectl")
	for _, child := range node.ExecutableIndex.Children {
		var entries []sbom.IndexEntry
		for _, component := range child.Components {
			artifact := artifacts["artifact/"+child.BuildTarget+"/"+component]
			instruction, err := producerInstructionFor(plan, artifact)
			if err != nil {
				t.Fatal(err)
			}
			payload := []byte(child.Platform + ":" + component)
			if err := writeFactoryFile(t.Context(), artifact.Path, payload, 0o755); err != nil {
				t.Fatal(err)
			}
			digest, err := digestFactoryPath(t.Context(), artifact.Path)
			if err != nil {
				t.Fatal(err)
			}
			record := pipeline.ArtifactResult{Component: component, OutputType: instruction.OutputType, SHA256: digest, Size: int64(len(payload)), Toolchain: instruction.Toolchain, BuilderType: instruction.BuilderType, Path: instruction.ArtifactPath}
			raw, err := canonical.Marshal(record)
			if err != nil {
				t.Fatal(err)
			}
			if err := writeFactoryFile(t.Context(), artifacts["result/"+child.BuildTarget+"/"+component].Path, raw, 0o600); err != nil {
				t.Fatal(err)
			}
			bom, err := sbom.NewSubject(child.BuildDigest, component, digest)
			if err != nil {
				t.Fatal(err)
			}
			bom, err = sbom.WithDependencies(bom, []sbom.Component{{Type: "library", Name: "synthetic-library", Version: "1"}}, "syft-cyclonedx/v1", toolExecutableDigest(plan, sbomToolName(plan, planNode(plan, child.BuildTarget+"/sbom"))))
			if err != nil {
				t.Fatal(err)
			}
			bomRaw, err := bom.Marshal()
			if err != nil {
				t.Fatal(err)
			}
			bomDigest, err := bom.Digest()
			if err != nil {
				t.Fatal(err)
			}
			entries = append(entries, sbom.IndexEntry{Artifact: component, ArtifactSHA: digest, SBOMDigest: bomDigest})
			if err := writeFactoryFile(t.Context(), filepath.Join(artifacts["sbom/"+child.BuildTarget].Path, component+".cdx.json"), bomRaw, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		raw, err := canonical.Marshal(sbom.Index{SchemaVersion: sbom.IndexSchemaVersion, BuildDigest: child.BuildDigest, Entries: entries})
		if err != nil {
			t.Fatal(err)
		}
		if err := writeFactoryFile(t.Context(), filepath.Join(artifacts["sbom/"+child.BuildTarget].Path, "index.json"), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return plan, node, artifacts
}

func TestExecutableIndexPackagingAndRetainedPublication(t *testing.T) {
	plan, node, artifacts := executableObservationFixture(t)
	if err := executePackage(t.Context(), plan, node, artifacts, io.Discard); err != nil {
		t.Fatal(err)
	}
	observed, err := ObserveLifecyclePayload(t.Context(), plan, plan.LifecycleOutputs[0], artifacts)
	if err != nil || observed.ExecutableIndex == nil {
		t.Fatalf("observation=%+v, %v", observed, err)
	}
	held, digest, err := captureRetainedOrdinaryPublication(t.Context(), plan, artifacts)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	outputs, _, err := held.Artifacts("example.test/local/release@" + digest)
	if err != nil || len(outputs) != 1 || outputs[0].ExecutableIndex == nil {
		t.Fatalf("retention=%+v, %v", outputs, err)
	}
	layout := filepath.Join(t.TempDir(), "retained")
	if err := held.WriteLayout(t.Context(), layout); err != nil {
		t.Fatal(err)
	}
	inspection, err := delivery.Inspect(t.Context(), layout)
	if err != nil {
		t.Fatal(err)
	}
	subjects, err := publicationOutputSubjects("example.test/local/release@"+digest, inspection)
	if err != nil || len(subjects) != 3 {
		t.Fatalf("signing subjects=%+v, %v", subjects, err)
	}
	if subjects[0].Digest != observed.Digest {
		t.Fatal("missing index signature subject")
	}
	for i, child := range observed.ExecutableIndex.Description.Children {
		if subjects[i+1].Digest != child.ManifestDigest {
			t.Fatal("missing native signature subject")
		}
	}
}

func TestExecutableIndexPackagingRejectsMissingNativeResult(t *testing.T) {
	plan, node, artifacts := executableObservationFixture(t)
	child := node.ExecutableIndex.Children[1]
	delete(artifacts, "result/"+child.BuildTarget+"/"+child.Components[0])
	assertFactoryErrorCode(t, executePackage(t.Context(), plan, node, artifacts, io.Discard), e.CodeReleaseIncomplete)
	if _, err := os.Stat(artifacts[node.Outputs[0]].Path); !os.IsNotExist(err) {
		t.Fatalf("partial output: %v", err)
	}
}
