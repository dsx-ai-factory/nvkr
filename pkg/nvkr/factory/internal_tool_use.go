// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"context"
	"os"
	"path/filepath"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

const internalToolUseFile = "internal-tools.json"

// Serialized use evidence never restores the original execution capability.
func validateInternalToolUseEvidence(ctx context.Context, plan *Plan, node Node, directory string, _ map[string]Artifact, local func(string) (string, error)) error {
	if plan.debianPublicationTarget(node.BuildTarget) && len(node.InternalTools) != 0 {
		return validatePackageRuntimeUse(ctx, plan, node, directory, local)
	}
	if len(node.InternalTools) != 0 {
		return e.New(e.CodeEngineCapability, "internal tool evidence has no admitted consumer")
	}
	if _, err := os.Lstat(filepath.Join(directory, internalToolUseFile)); os.IsNotExist(err) {
		return nil
	}
	return e.New(e.CodeVerifyFailed, "SBOM evidence contains an undeclared internal tool use")
}
