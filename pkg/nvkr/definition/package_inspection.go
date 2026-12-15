// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package definition

import (
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/execution"
)

// PackageInspectionProfile selects a runtime produced in the consuming job,
// exact package-reader/scanner executables, and bounded offline expansion.
// It grants no disk or installed-package inspection capability.
type PackageInspectionProfile struct {
	RuntimeTool         string                    `json:"runtimeTool"`
	ScannerDigest       string                    `json:"scannerDigest"`
	PackageReaderDigest string                    `json:"packageReaderDigest"`
	Resources           execution.ResourceRequest `json:"resources"`
	TimeoutSeconds      uint64                    `json:"timeoutSeconds"`
	MaxFilesystemBytes  uint64                    `json:"maxFilesystemBytes"`
}

func (profile PackageInspectionProfile) Validate(platform string) error {
	if platform != "linux/amd64" && platform != "linux/arm64" {
		return e.New(e.CodeEngineCapability, "package inspection requires a native Linux platform")
	}
	if !namePattern.MatchString(profile.RuntimeTool) {
		return e.New(e.CodeInvalidCatalog, "package inspection requires a named in-Run runtime tool")
	}
	if !canonical.IsDigest(profile.ScannerDigest) || !canonical.IsDigest(profile.PackageReaderDigest) {
		return e.New(e.CodeUnpinnedInput, "package inspection requires exact scanner and package-reader pins")
	}
	if profile.Resources.CPUMillis < 10 || profile.Resources.CPUMillis > 1024000 || profile.Resources.MemoryMiB < 2048 || profile.Resources.MemoryMiB > 1<<20 || profile.Resources.EphemeralStorageMiB == 0 || profile.Resources.EphemeralStorageMiB > 1<<20 || profile.TimeoutSeconds == 0 || profile.TimeoutSeconds > 600 || profile.MaxFilesystemBytes == 0 || profile.MaxFilesystemBytes > 16<<30 {
		return e.New(e.CodeEngineCapability, "package inspection requires bounded CPU, memory, scratch, expansion and wall time")
	}
	return nil
}
