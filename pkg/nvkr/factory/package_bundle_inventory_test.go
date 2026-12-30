// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"io"
	"maps"
	"os"
	"path/filepath"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
)

// Like the management bundle, this bundle consumes an inventory whose acquired
// native images revalidate the Plan during output-local package reproduction.
func TestBundleInventoryPublicationReproduction(t *testing.T) {
	ctx := t.Context()
	layout, err := filepath.Abs("../delivery/testdata/aicr-v1.1.2-helm")
	if err != nil {
		t.Fatal(err)
	}
	def, env, stack := inventoryProducerInputs(t, "linux/amd64")
	_, tools, bundle := fileSBOMInputs(t, "amd64", "file", "", catalog.ToolPin{})
	image, _, _ := acquiredIndexFixture(t)
	def.Outputs[0], def.Outputs[1] = def.Outputs[1], image.Definition.Outputs[0]
	def.Outputs[0].Components = []string{"consumer", "inventory"}
	env.Publication.Mode = "per-output-v1"
	env.ToolchainAccess = tools.ToolchainAccess
	env.RunsOn = ""
	components := stack.Catalog.Components
	components["worker"] = image.CatalogSnapshot.Components["worker"]
	producer := components["inventory"]
	producer.Materials = map[string]string{"worker": "worker"}
	components["inventory"] = producer
	consumer := bundle.Catalog.Components["consumer"]
	consumer.Materials = map[string]string{"recipe.yaml": "inventory"}
	components["consumer"] = consumer
	stack, err = catalog.ApplyStack(stack.Catalog)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := Compile(ctx, def, env, stack, "test")
	if err != nil {
		t.Fatal(err)
	}
	plan.DefinitionPath, plan.EnvironmentPath = "definition.yaml", "environment.yaml"
	nodes, artifacts := planIndex(plan)
	if err := executePackage(ctx, plan, nodes["package/worker"], artifacts, io.Discard); err != nil {
		t.Fatal(err)
	}
	inventory := nodes["inventory/build-inventory"]
	_, instruction, err := plan.producerInstruction(inventory)
	if err != nil {
		t.Fatal(err)
	}
	if err := executeInventoryProducer(ctx, plan, inventory, instruction); err != nil {
		t.Fatal(err)
	}
	writeInventoryBundleFixture(t, plan, artifacts, layout)
	if err := executeSBOM(ctx, plan, nodes["inventory/sbom"], artifacts, io.Discard); err != nil {
		t.Fatal(err)
	}
	// The image bytes stay on disk. Package reproduction observes the acquired
	// image index from the visible inputs before it observes bundle materials.
	visible := maps.Clone(artifacts)
	delete(visible, nodes["package/worker"].ImageIndex.Children[1].ArtifactID)
	if err := executePackage(ctx, plan, nodes["package/inventory"], visible, io.Discard); err == nil {
		t.Fatal("package reproduction accepted an omitted native image")
	} else {
		assertFactoryErrorCode(t, err, e.CodeReleaseIncomplete)
	}
	if err := executePackage(ctx, plan, nodes["package/inventory"], artifacts, io.Discard); err != nil {
		t.Fatal(err)
	}
	publication := nodes["package/publication-inventory"]
	if err := executePackage(ctx, plan, publication, artifacts, io.Discard); err != nil {
		t.Fatal(err)
	}
	controls := artifacts[preparedEvidenceMetadataID(outputPublicationRoute("inventory"))]
	inspection, err := delivery.InspectMetadata(ctx, controls.Path)
	if err != nil {
		t.Fatal(err)
	}
	outputs, err := delivery.MetadataOutputs(inspection.Root)
	if err != nil {
		t.Fatal(err)
	}
	if len(outputs) != 1 || outputs[0].Name != "inventory" {
		t.Fatalf("wrong publication membership: %+v", outputs)
	}
	reproduced, err := delivery.PayloadDescriptor(ctx, artifacts["package/inventory"].Path)
	if err != nil {
		t.Fatal(err)
	}
	if outputs[0].Digest != reproduced.Digest {
		t.Fatalf("publication output digest %s, want reproduced bundle %s", outputs[0].Digest, reproduced.Digest)
	}
	reject := func(t *testing.T, visible map[string]Artifact, code e.Code) {
		t.Helper()
		materials, err := observeProducerMaterialsWithLimits(t.Context(), plan, nodes["inventory/build-consumer"], productionProducerMaterialLimits, false, visible)
		if err == nil {
			_ = materials.Close()
			t.Fatal("accepted invalid material inputs")
		}
		assertFactoryErrorCode(t, err, code)
	}
	for _, key := range []string{"artifact/inventory/inventory", "result/inventory/inventory"} {
		t.Run("mismatched ID/"+key, func(t *testing.T) {
			visible := maps.Clone(artifacts)
			entry := visible[key]
			entry.ID = "foreign"
			visible[key] = entry
			reject(t, visible, e.CodePipelineDrift)
		})
	}
	t.Run("native image omitted", func(t *testing.T) {
		// The bytes still exist on disk. Do not recover them from the Plan.
		visible := maps.Clone(artifacts)
		delete(visible, nodes["package/worker"].ImageIndex.Children[1].ArtifactID)
		reject(t, visible, e.CodeReleaseIncomplete)
	})
}

func writeInventoryBundleFixture(t *testing.T, plan *Plan, artifacts map[string]Artifact, layout string) {
	t.Helper()
	ctx := t.Context()
	payload := artifacts["artifact/inventory/consumer"]
	instruction, err := producerInstructionFor(plan, payload)
	if err != nil {
		t.Fatal(err)
	}
	materials, err := observeBuildMaterials(ctx, plan, planNode(plan, payload.Producer))
	if err != nil {
		t.Fatal(err)
	}
	defer materials.Close()
	if err := os.CopyFS(payload.Path, os.DirFS(layout)); err != nil {
		t.Fatal(err)
	}
	index, err := os.ReadFile(filepath.Join(payload.Path, "index.json"))
	if err != nil {
		t.Fatal(err)
	}
	descriptor, layer, err := delivery.ReadArtifact(ctx, payload.Path)
	if err != nil {
		t.Fatal(err)
	}
	result := pipeline.ArtifactResult{Component: payload.Component, OutputType: payload.Kind, Toolchain: instruction.Toolchain,
		BuilderType: instruction.BuilderType, Path: instruction.ArtifactPath, InputDigest: instruction.Digest,
		MaterialManifestDigest: materials.manifest.Digest(), SHA256: pipeline.FileDigest(index), Size: int64(len(index)),
		AICRValidation: &pipeline.AICRValidation{ToolDigest: instruction.Digest, IndexDigest: pipeline.FileDigest(index),
			ManifestDigest: descriptor.Digest, LayerDigest: pipeline.FileDigest(layer)}}
	raw, err := canonical.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeFactoryFile(ctx, artifacts["result/inventory/consumer"].Path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
}
