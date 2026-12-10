// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package execution

import e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"

const RootlessNestedBuildProfile = "rootless-nested-build-v1"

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
