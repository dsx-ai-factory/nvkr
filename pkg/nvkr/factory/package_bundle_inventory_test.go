// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"io"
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
	if err := executePackage(ctx, plan, nodes["package/inventory"], artifacts, io.Discard); err != nil {
		t.Fatal(err)
	}
	publication := nodes["package/publication-inventory"]
	outputs, err := lifecyclePublicationOutputs(ctx, plan, publication, artifacts)
	if err != nil {
		t.Fatal(err)
	}
	if len(outputs) != 1 || outputs[0].Name != "inventory" {
		t.Fatalf("wrong publication membership: %+v", outputs)
	}
	// The native bytes still exist on disk. The material observer must not
	// recover an omitted input from the complete Plan's artifact paths.
	delete(artifacts, nodes["package/worker"].ImageIndex.Children[1].ArtifactID)
	materials, err := observeProducerMaterialsWithLimits(ctx, plan, nodes["inventory/build-consumer"], productionProducerMaterialLimits, false, artifacts)
	if err == nil {
		_ = materials.Close()
		t.Fatal("observed a native image outside the supplied artifacts")
	}
	assertFactoryErrorCode(t, err, e.CodeReleaseIncomplete)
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
