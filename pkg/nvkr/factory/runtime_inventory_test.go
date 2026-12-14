// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	authored "github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestRunBuiltRuntimeInventoryConsumer(t *testing.T) {
	for _, platform := range []string{"linux/amd64", "linux/arm64"} {
		t.Run(platform, func(t *testing.T) {
			definition, environment, stack := inventoryProducerInputs(t, platform)
			_, _, tools := pinnedToolFactoryInputs(t, nil)
			producer := tools.Catalog.Components["consumer"]
			producer.Platforms, producer.Materials = []string{platform}, nil
			producer.OutputType, producer.ArtifactPath = "oci-image", "out/runtime.tar"
			stack.Catalog.Components["runtime"] = producer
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
			bundle.ToolArgs = []string{"bundle", "--recipe", `{{.Material "recipe.yaml"}}`, "--deployer", "flux", "--output", "oci-layout:{{.Output}}"}
			stack.Catalog.Components["consumer"] = bundle
			definition.Outputs[1].Components = []string{"consumer", "inventory", "recipe"}
			definition.InternalTools = []authored.InternalTool{{Name: "runtime", Platform: platform, Format: authored.OutputOCI, Components: []string{"runtime"}, Result: "runtime"}}
			environment.RunsOn = ""
			environment.GitHubRunners = map[string]string{"linux/amd64": "ubuntu-24.04", "linux/arm64": "ubuntu-24.04-arm"}
			environment.ToolchainAccess.PublicRoots = uniqueSorted(append(environment.ToolchainAccess.PublicRoots, "example.test/consumer"))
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
			recipeNode := planNode(plan, "inventory/build-recipe")
			for _, input := range []string{"package/chart", "result/chart/containerd", "artifact/inventory/inventory", "result/inventory/inventory"} {
				if !containsString(recipeNode.Inputs, input) {
					t.Fatalf("recipe lacks authenticated input %s", input)
				}
			}
			_, jobs, err := githubStages(plan)
			if err != nil {
				t.Fatal(err)
			}
			owner := jobs["internal/runtime/build-runtime"]
			if owner == "" || jobs["inventory/build-recipe"] != owner || jobs["inventory/build-consumer"] != owner {
				t.Fatal("inventory consumers lost the original runtime owner")
			}
			definition.InternalTools = nil
			_, err = Compile(t.Context(), definition, environment, stack, "test")
			assertFactoryErrorCode(t, err, e.CodeEngineCapability)
		})
	}
}
