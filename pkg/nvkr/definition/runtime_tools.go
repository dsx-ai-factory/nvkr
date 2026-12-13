// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package definition

import (
	"maps"
	"slices"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func (definition Definition) validateRuntimeTools(output DefinitionOutput) error {
	if len(output.RuntimeTools) == 0 {
		return nil
	}
	if output.Format != OutputDiskImage || output.Derived != nil || len(output.Platforms) != 0 || (output.Platform != "linux/amd64" && output.Platform != "linux/arm64") {
		return e.New(e.CodeEngineCapability, "in-Run runtime tools require a native disk output")
	}
	for _, component := range slices.Sorted(maps.Keys(output.RuntimeTools)) {
		name := output.RuntimeTools[component]
		if !slices.Contains(output.Components, component) || !namePattern.MatchString(name) {
			return e.New(e.CodeInvalidCatalog, "runtime tool for %q requires an exact selected component and tool name", component)
		}
		found := false
		for _, tool := range definition.InternalTools {
			if tool.Name == name && tool.Format == OutputOCI && tool.Platform == output.Platform {
				found = true
			}
		}
		if !found {
			return e.New(e.CodeEngineCapability, "runtime tool %q lacks its selected native OCI producer", name)
		}
	}
	return nil
}
