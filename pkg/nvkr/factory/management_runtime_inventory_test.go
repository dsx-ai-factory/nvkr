// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"sort"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	authored "github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestManagementInventoryWithRunBuiltRuntime(t *testing.T) {
	for _, platform := range []string{"linux/amd64", "linux/arm64"} {
		t.Run(platform, func(t *testing.T) {
			definition, environment, stack := inventoryProducerInputs(t, platform)
			_, _, tools := pinnedToolFactoryInputs(t, nil)
			runtime := tools.Catalog.Components["consumer"]
			runtime.Materials = nil
			runtime.Platforms = []string{platform}
			runtime.OutputType, runtime.ArtifactPath = "oci-image", "out/runtime.tar"
			stack.Catalog.Components["runtime"] = runtime
			definition.InternalTools = []authored.InternalTool{{Name: "runtime", Platform: platform, Format: authored.OutputOCI, Components: []string{"runtime"}, Result: "runtime"}}
			recipe := tools.Catalog.Components["recipe"]
			recipe.Platforms = []string{platform}
			pin := *recipe.ToolExecutable
			pin.Platform = platform
			recipe.ToolExecutable = &pin
			recipe.ToolchainImage, recipe.ToolchainTool = "", "runtime"
			recipe.Materials = map[string]string{"inventory": "inventory"}
			recipe.ToolArgs = []string{"recipe", "--data", `{{.Material "inventory"}}`, "--output", "{{.Output}}/recipe.yaml"}
			stack.Catalog.Components["recipe"] = recipe
			bundle := recipe
			bundle.OutputType, bundle.ArtifactPath = "oci-layout", ""
			bundle.Materials = map[string]string{"recipe.yaml": "recipe"}
			bundle.ToolArgs = []string{"bundle", "--recipe", `{{.Material "recipe.yaml"}}`, "--output", "oci-layout:{{.Output}}"}
			stack.Catalog.Components["consumer"] = bundle
			definition.Outputs[1].Components = []string{"consumer", "inventory", "recipe"}
			if environment.ToolchainAccess == nil {
				environment.ToolchainAccess = &authored.ToolchainAccess{}
			}
			environment.ToolchainAccess.PublicRoots = append(environment.ToolchainAccess.PublicRoots, "example.test/consumer", "example.test/runner")
			sort.Strings(environment.ToolchainAccess.PublicRoots)
			stack, err := catalog.ApplyStack(stack.Catalog)
			if err != nil {
				t.Fatal(err)
			}
			plan, err := Compile(t.Context(), definition, environment, stack, "test")
			if err != nil {
				t.Fatal(err)
			}
			if err := plan.Validate(); err != nil {
				t.Fatal(err)
			}
			for _, id := range []string{"inventory/build-recipe", "inventory/build-consumer"} {
				_, instruction, err := plan.producerInstruction(planNode(plan, id))
				if err != nil {
					t.Fatal(err)
				}
				if instruction.ToolchainProducer == nil || instruction.ToolchainProducer.Platform != platform || instruction.Toolchain != "" {
					t.Fatalf("%s lost the native Run-built runtime", id)
				}
			}
			if !containsString(planNode(plan, "inventory/build-inventory").Inputs, "package/chart") {
				t.Fatal("inventory lost its packaged chart dependency")
			}
			environment.Publication.RepositoryPrefix = "localhost:5000/nightly"
			changed, err := Compile(t.Context(), definition, environment, stack, "test")
			if err != nil {
				t.Fatal(err)
			}
			for i, build := range plan.Builds {
				if (build.Name == "inventory") == (build.BuildDigest == changed.Builds[i].BuildDigest) {
					t.Fatalf("namespace change must affect only the inventory-consuming output, got %s", build.Name)
				}
			}
			definition.InternalTools = nil
			_, err = Compile(t.Context(), definition, environment, stack, "test")
			assertFactoryErrorCode(t, err, e.CodeEngineCapability)
		})
	}
}
