// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package catalog

import e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"

// Validate every declared execution route before capturing authored files. Graph
// lowering selects one exact pin without changing the producer's logical name.
func validatePinnedToolPlatforms(name string, c Component) error {
	if c.Tool == "" || c.ToolExecutable == nil && len(c.ToolExecutables) == 0 {
		return e.New(e.CodeUnpinnedSource, "pinned-tool component %q has no resolved tool pin", name)
	}
	if c.ToolExecutable != nil && c.ToolExecutables != nil {
		return e.New(e.CodeInvalidCatalog, "pinned-tool component %q has competing executable pin forms", name)
	}
	pins := c.ToolExecutables
	if c.ToolExecutable != nil {
		pins = []ToolPin{*c.ToolExecutable}
	}
	if len(c.Platforms) != len(pins) {
		return e.New(e.CodeEngineCapability, "pinned-tool component %q lacks exact platform coverage", name)
	}
	for i, pin := range pins {
		if err := validateToolPin(pin); err != nil {
			return e.Wrap(e.CodeUnpinnedSource, err, "pinned-tool component %q tool %q", name, c.Tool)
		}
		if (pin.Platform != "linux/amd64" && pin.Platform != "linux/arm64") ||
			pin.Platform != c.Platforms[i] || i > 0 && pins[i-1].Platform >= pin.Platform {
			return e.New(e.CodeEngineCapability, "pinned-tool component %q requires exact sorted native Linux pins", name)
		}
	}
	return nil
}
