// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"runtime"

	authored "github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

// Local raw packages retain their original staging lane. Publication packages
// separately authenticate the exact raw producer/result in their OCI carrier.
func rejectUnjoinedDebianPlan(plan *Plan, adapter string) error {
	for _, output := range plan.Definition.Outputs {
		if output.Format == authored.OutputDebianPackage && !plan.debianPublicationTarget(output.Name) {
			return e.New(e.CodeEngineCapability, "%s does not admit raw Debian outputs; use local lifecycle execution", adapter)
		}
	}
	return nil
}

func admitLocalDebianHost(plan *Plan, options LocalRunOptions) error {
	for _, output := range plan.Definition.Outputs {
		if output.Format != authored.OutputDebianPackage {
			continue
		}
		if options.nativeSelection != nil && !options.nativeSelection.includes("package/"+output.Name) {
			continue
		}
		if options.DryRun {
			continue
		}
		if runtime.GOOS != "linux" || output.Platform != "linux/"+runtime.GOARCH {
			return e.New(e.CodeEngineCapability, "raw Debian output %q requires native host %s; use --native-only to select this Linux host's operations", output.Name, output.Platform)
		}
	}
	return nil
}
