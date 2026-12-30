// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"context"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/sbom"
)

// heldImagerReport is the mkosi report one nested producer attempt of this
// open Run collected, bound to the EFI bytes that same attempt returned.
type heldImagerReport struct {
	efiDigest string
	report    string
}

// imagerReportTarget reports whether target's producer collects the in-build
// package report. Its SBOM and packaging read that report only from the open
// local Run, so they cannot run in a child process or a hosted step.
func (plan Plan) imagerReportTarget(target string) bool {
	for _, output := range plan.Definition.Outputs {
		if output.Name == target && output.Imager != nil {
			return plan.sbomToolForBuild(target) != ""
		}
	}
	return false
}

// hasImagerReports reports whether any selected output collects a package report.
func (plan Plan) hasImagerReports() bool {
	for _, output := range plan.Definition.Outputs {
		if plan.imagerReportTarget(output.Name) {
			return true
		}
	}
	return false
}

// retainImagerReport takes the report from the producer result this Run just
// received. Only the open owner keeps it; the result file never carries it.
func (owner *LocalRunResult) retainImagerReport(ctx context.Context, plan *Plan, producer string, result *pipeline.ArtifactResult) error {
	if err := owner.openImagerReports(ctx, plan); err != nil {
		return err
	}
	if result == nil || result.ImagerInventory == "" {
		return e.New(e.CodeProvenanceMissing, "producer %q returned no in-build package report", producer)
	}
	if len(result.ImagerInventory) > sbom.MaxImagerInventoryBytes {
		return e.New(e.CodeVerifyFailed, "producer %q package report exceeds %d bytes", producer, sbom.MaxImagerInventoryBytes)
	}
	owner.diskMu.Lock()
	defer owner.diskMu.Unlock()
	if owner.diskClosed || owner.diskClosing {
		return e.New(e.CodeGateUnmet, "package report requires its original open Run")
	}
	if _, exists := owner.imagerReports[producer]; exists {
		return e.New(e.CodeImmutableViolation, "producer %q already recorded a package report", producer)
	}
	if owner.imagerReports == nil {
		owner.imagerReports = make(map[string]heldImagerReport)
	}
	owner.imagerReports[producer] = heldImagerReport{efiDigest: result.SHA256, report: result.ImagerInventory}
	return nil
}

// imagerReport returns the report the named producer collected in this open
// Run for exactly efiDigest. A result file, a caller or a later process cannot
// supply it: without the original owner the report does not exist.
func (owner *LocalRunResult) imagerReport(ctx context.Context, plan *Plan, producer, efiDigest string) (string, error) {
	if err := owner.openImagerReports(ctx, plan); err != nil {
		return "", err
	}
	owner.diskMu.Lock()
	defer owner.diskMu.Unlock()
	if owner.diskClosed || owner.diskClosing {
		return "", e.New(e.CodeGateUnmet, "package report requires its original open Run")
	}
	held, found := owner.imagerReports[producer]
	if !found {
		return "", e.New(e.CodeProvenanceMissing, "producer %q has no package report in this Run", producer)
	}
	if held.efiDigest != efiDigest {
		return "", e.New(e.CodeVerifyFailed, "package report of %q describes other EFI bytes", producer)
	}
	return held.report, nil
}

func (owner *LocalRunResult) openImagerReports(ctx context.Context, plan *Plan) error {
	if ctx == nil || plan == nil {
		return e.New(e.CodeUsage, "package report requires its context and Plan")
	}
	if err := ctx.Err(); err != nil {
		return e.Wrap(e.CodeTimeout, err, "package report canceled")
	}
	if owner == nil {
		return e.New(e.CodeEngineCapability, "the in-build package report requires its original local Run owner")
	}
	identity, err := plan.IdentityDigest()
	if err != nil {
		return err
	}
	if identity != owner.PlanDigest {
		return e.New(e.CodeVerifyFailed, "package report belongs to another Run")
	}
	return nil
}
