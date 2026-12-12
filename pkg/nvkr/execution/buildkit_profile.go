// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package execution

import (
	"strings"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

const RootlessNestedBuildProfile = "rootless-nested-build-v1"

// ValidateBuildKitCommand checks producer argv case-insensitively, including
// catalog buildCommand and buildCommandByPlatform commands. Catalog {file: ...}
// operands are inlined before this lint; build-time source files, patches,
// Dockerfiles and image contents are not inspected. The caller permits
// security.insecure only for a profile request (catalog) or matched grant (IR).
// This lint grants no execution authority and does not interpret shell code;
// command review and the outer rootless container remain necessary.
func ValidateBuildKitCommand(label string, command []string, allowSecurityInsecure bool) error {
	for _, argument := range command {
		argument = strings.ToLower(argument)
		for _, token := range []string{"security.insecure", "--allow-insecure-entitlement", "BUILDKITD"} {
			if token == "security.insecure" && allowSecurityInsecure {
				continue
			}
			if strings.Contains(argument, strings.ToLower(token)) {
				return e.New(e.CodeInvalidCatalog, "rootless BuildKit command for %q contains forbidden token %q", label, token)
			}
		}
	}
	return nil
}

// ValidateBuildKitProfiles admits the independent Environment allowlist. Empty
// grants no nested privilege; unknown profiles never fall back to a known one.
func ValidateBuildKitProfiles(profiles []string) error {
	if len(profiles) == 0 {
		return nil
	}
	if len(profiles) != 1 || profiles[0] != RootlessNestedBuildProfile {
		return e.New(e.CodeEngineCapability, "unsupported or repeated rootless BuildKit profile")
	}
	return nil
}

// ValidateNestedBuildRequest describes the narrowly admitted imager route. It
// grants no execution authority: Environment matching and a native namespace
// probe must precede any input fetch, and pipeline owns the execution receipt.
func ValidateNestedBuildRequest(profile, component, platform, outputType string) error {
	if profile == "" {
		return nil
	}
	nativeImager := (platform == "linux/amd64" && component == "qcow-imager-amd64") ||
		(platform == "linux/arm64" && component == "qcow-imager-arm64")
	if profile != RootlessNestedBuildProfile || outputType != "host-package" || !nativeImager {
		return e.New(e.CodeEngineCapability, "rootless nested-build profile requires a native qcow-imager executable producer")
	}
	return nil
}
