// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	authored "github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
)

// Each caller supplies its own recipe materials, bundle arguments and assertions.
func runBuiltInventoryInputs(t *testing.T, platform string) (authored.Definition, authored.Environment, *catalog.Stack) {
	t.Helper()
	definition, environment, stack := inventoryProducerInputs(t, platform)
	_, _, tools := pinnedToolFactoryInputs(t, nil)
	runtime := tools.Catalog.Components["consumer"]
	runtime.Materials = nil
	runtime.Platforms = []string{platform}
	runtime.OutputType, runtime.ArtifactPath = "oci-image", "out/runtime.tar"
	stack.Catalog.Components["runtime"] = runtime
	recipe := tools.Catalog.Components["recipe"]
	pin := *recipe.ToolExecutable
	pin.Platform = platform
	recipe.Platforms, recipe.ToolExecutable = []string{platform}, &pin
	recipe.ToolchainImage, recipe.ToolchainTool = "", "runtime"
	stack.Catalog.Components["recipe"] = recipe
	definition.InternalTools = []authored.InternalTool{{Name: "runtime", Platform: platform, Format: authored.OutputOCI, Components: []string{"runtime"}, Result: "runtime"}}
	return definition, environment, stack
}
