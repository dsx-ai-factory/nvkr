// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"path/filepath"
	"sort"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	authored "github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestInventoryProducerPrecedesConsumingBuilds(t *testing.T) {
	d, environment, stack := inventoryProducerInputs(t, "linux/amd64")
	_, _, tools := pinnedToolFactoryInputs(t, nil)
	recipe := tools.Catalog.Components["recipe"]
	recipe.Materials = map[string]string{"inventory": "inventory"}
	recipe.ToolArgs = []string{"recipe", "--data", "{{.Material \"inventory\"}}", "--output", "{{.Output}}/recipe.yaml"}
	stack.Catalog.Components["recipe"] = recipe
	bundle := tools.Catalog.Components["recipe"]
	bundle.OutputType, bundle.ArtifactPath = "oci-layout", ""
	bundle.Materials = map[string]string{"recipe.yaml": "recipe"}
	bundle.ToolArgs = []string{"bundle", "--recipe", `{{.Material "recipe.yaml"}}`, "--deployer", "flux", "--output", "oci-layout:{{.Output}}"}
	stack.Catalog.Components["consumer"] = bundle
	d.Outputs[1].Components = []string{"consumer", "inventory", "recipe"}
	if environment.ToolchainAccess == nil {
		environment.ToolchainAccess = &authored.ToolchainAccess{}
	}
	environment.ToolchainAccess.PublicRoots = append(environment.ToolchainAccess.PublicRoots, "example.test/consumer", "example.test/runner")
	sort.Strings(environment.ToolchainAccess.PublicRoots)
	stack, err := catalog.ApplyStack(stack.Catalog)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := Compile(t.Context(), d, environment, stack, "test")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		node   string
		inputs []string
	}{
		{"inventory/build-inventory", []string{"package/chart", "result/chart/containerd"}},
		{"inventory/build-recipe", []string{"artifact/inventory/inventory", "result/inventory/inventory", "package/chart", "result/chart/containerd"}},
		{"inventory/build-consumer", []string{"artifact/inventory/recipe", "result/inventory/recipe"}},
		{"package/inventory", []string{"artifact/inventory/consumer", "artifact/inventory/recipe", "artifact/inventory/inventory", "package/chart"}},
	} {
		t.Run(tc.node, func(t *testing.T) {
			node := planNode(plan, tc.node)
			for _, id := range tc.inputs {
				if !containsString(node.Inputs, id) {
					t.Fatalf("%s lacks %s", tc.node, id)
				}
			}
		})
	}
	if err := plan.Validate(); err != nil {
		t.Fatal(err)
	}
	_, siblings := derivedInventoryWorkspace(t)
	root := t.TempDir()
	for i := range plan.Graph.Artifacts {
		artifact := &plan.Graph.Artifacts[i]
		if old, ok := siblings[artifact.ID]; ok {
			artifact.Path = old.Path
		} else {
			artifact.Path = filepath.Join(root, artifact.Path)
		}
	}
	node := planNode(plan, "inventory/build-inventory")
	_, instruction, err := plan.producerInstruction(node)
	if err != nil {
		t.Fatal(err)
	}
	if err := executeInventoryProducer(t.Context(), plan, node, instruction); err != nil {
		t.Fatal(err)
	}
	consumer := planNode(plan, "inventory/build-recipe")
	materials, err := observeBuildMaterials(t.Context(), plan, consumer)
	if err != nil {
		t.Fatal(err)
	}
	if err := materials.Close(); err != nil {
		t.Fatal(err)
	}
	_, artifacts := planIndex(plan)
	resultPath := artifacts["result/inventory/inventory"].Path
	result, err := readProducerResult(t.Context(), resultPath)
	if err != nil {
		t.Fatal(err)
	}
	result.InputDigest = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	raw, err := canonical.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeFactoryFile(t.Context(), resultPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = observeBuildMaterials(t.Context(), plan, consumer)
	assertFactoryErrorCode(t, err, e.CodeVerifyFailed)
	d.Outputs[1].Components = []string{"consumer", "recipe"}
	_, err = Compile(t.Context(), d, environment, stack, "test")
	assertFactoryErrorCode(t, err, e.CodeNoMatch)
}

func TestInventoryProducerWithRunBuiltRuntime(t *testing.T) {
	for _, platform := range []string{"linux/amd64", "linux/arm64"} {
		t.Run(platform, func(t *testing.T) {
			d, environment, stack := inventoryProducerInputs(t, platform)
			_, _, tools := pinnedToolFactoryInputs(t, nil)
			runtime := tools.Catalog.Components["consumer"]
			runtime.Platforms, runtime.Materials = []string{platform}, nil
			runtime.OutputType, runtime.ArtifactPath = "oci-image", "out/runtime.tar"
			stack.Catalog.Components["runtime"] = runtime
			recipe := tools.Catalog.Components["recipe"]
			pin := *recipe.ToolExecutable
			pin.Platform = platform
			recipe.Platforms, recipe.ToolExecutable = []string{platform}, &pin
			recipe.ToolchainImage, recipe.ToolchainTool = "", "runtime"
			recipe.Materials = map[string]string{"inventory": "inventory"}
			recipe.ToolArgs = []string{"recipe", "--data", `{{.Material "inventory"}}`, "--output", "{{.Output}}/recipe.yaml"}
			stack.Catalog.Components["recipe"] = recipe
			bundle := recipe
			bundle.OutputType, bundle.ArtifactPath = "oci-layout", ""
			bundle.Materials = map[string]string{"recipe.yaml": "recipe"}
			bundle.ToolArgs = []string{"bundle", "--recipe", `{{.Material "recipe.yaml"}}`, "--deployer", "flux", "--output", "oci-layout:{{.Output}}"}
			stack.Catalog.Components["consumer"] = bundle
			d.Outputs[1].Components = []string{"consumer", "inventory", "recipe"}
			d.InternalTools = []authored.InternalTool{{Name: "runtime", Platform: platform, Format: authored.OutputOCI, Components: []string{"runtime"}, Result: "runtime"}}
			environment.RunsOn = ""
			environment.GitHubRunners = map[string]string{"linux/amd64": "ubuntu-24.04", "linux/arm64": "ubuntu-24.04-arm"}
			if environment.ToolchainAccess == nil {
				environment.ToolchainAccess = &authored.ToolchainAccess{}
			}
			environment.ToolchainAccess.PublicRoots = append(environment.ToolchainAccess.PublicRoots, "example.test/consumer")
			sort.Strings(environment.ToolchainAccess.PublicRoots)
			stack, err := catalog.ApplyStack(stack.Catalog)
			if err != nil {
				t.Fatal(err)
			}
			plan, err := Compile(t.Context(), d, environment, stack, "test")
			if err != nil {
				t.Fatal(err)
			}
			if err := plan.Validate(); err != nil {
				t.Fatal(err)
			}
			consumer := planNode(plan, "inventory/build-recipe")
			for _, input := range []string{"artifact/inventory/inventory", "package/chart", "artifact/internal/runtime/runtime"} {
				if !containsString(consumer.Inputs, input) {
					t.Fatalf("inventory consumer lost prerequisite %s: %v", input, consumer.Inputs)
				}
			}
		})
	}
}
