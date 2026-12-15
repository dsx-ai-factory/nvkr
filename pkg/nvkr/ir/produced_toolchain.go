// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ir

import (
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

// ProducedToolchain is a logical dependency, never proof of image bytes. The
// complete factory Plan authenticates the selected Build and its use edges.
type ProducedToolchain struct {
	BuildDigest string `json:"buildDigest"`
	Component   string `json:"component"`
}

func (tool *ProducedToolchain) Clone() *ProducedToolchain {
	if tool == nil {
		return nil
	}
	copy := *tool
	return &copy
}

func validateBuildToolchain(node Node) error {
	if tool := node.ProducedToolchain; tool != nil {
		if node.Toolchain != "" || !canonical.IsDigest(tool.BuildDigest) || !canonicalNodeID.MatchString(tool.Component) ||
			(node.BuilderType != BuilderOCIHermetic && node.BuilderType != BuilderVMImage) ||
			(node.Platform != "linux/amd64" && node.Platform != "linux/arm64") || node.ToolchainPlatform != node.Platform {
			return e.New(e.CodeEngineCapability, "produced toolchain requires an exact native OCI build input with no prebuilt fallback")
		}
		return nil
	}
	if !exactOCIIdentity(node.Toolchain) {
		return e.New(e.CodeTagToolchain, "build node %q toolchain %q is not an exact OCI digest pin", node.ID, node.Toolchain)
	}
	return nil
}
