// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package definition

import (
	"maps"
	"slices"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

// DiskEvidenceFor is the sole resolution of an output's authored evidence mode.
// Empty retains strict inspection only on an admitted evidence route. GitLab's
// empty mode selects build and observation alone. This grants no inspection authority.
func (environment Environment) DiskEvidenceFor(output string) string {
	if mode, ok := environment.DiskEvidenceOverrides[output]; ok {
		return mode
	}
	return environment.DiskEvidence
}

func (environment Environment) validateDiskEvidence() error {
	if environment.GitLab != nil {
		if environment.DiskEvidence != "" || len(environment.DiskEvidenceOverrides) != 0 {
			return e.New(e.CodeEngineCapability, "GitLab does not support disk evidence modes or overrides")
		}
		return nil
	}
	valid := func(mode string) bool {
		return mode == "" || mode == "build-provenance-v1" || mode == "installed-packages-v1"
	}
	// Local publication's test-only mock producer completes build provenance
	// alone. It has no installed-package inspector.
	arc := environment.GitHubARC == "native-kvm-v1"
	route := arc || localBootMockBuild && environment.LocalPublication != nil
	if !arc && route {
		const mockOnly = "is unsupported under the local publication profile's test-only mock disk producer, which completes build-provenance-v1 only"
		valid = func(mode string) bool { return mode == "" || mode == "build-provenance-v1" }
		if !valid(environment.DiskEvidence) {
			return e.New(e.CodeEngineCapability, "disk evidence mode %q "+mockOnly, environment.DiskEvidence)
		}
		// Sorted, so the refusal names the same output and mode on every run.
		for _, name := range slices.Sorted(maps.Keys(environment.DiskEvidenceOverrides)) {
			if mode := environment.DiskEvidenceOverrides[name]; !valid(mode) {
				return e.New(e.CodeEngineCapability, "disk evidence override %q mode %q "+mockOnly, name, mode)
			}
		}
	}
	if !valid(environment.DiskEvidence) ||
		((environment.DiskEvidence != "" || len(environment.DiskEvidenceOverrides) != 0) &&
			(!route || environment.Publication == nil)) {
		return e.New(e.CodeEngineCapability, "disk evidence mode requires a supported native disk evidence route")
	}
	for _, name := range slices.Sorted(maps.Keys(environment.DiskEvidenceOverrides)) {
		if name == "" || !valid(environment.DiskEvidenceOverrides[name]) {
			return e.New(e.CodeEngineCapability, "unsupported disk evidence override for %q", name)
		}
	}
	return nil
}

// ValidateDiskEvidenceOutputs rejects misspelled and non-disk overrides against
// the complete resolved Definition, before graph compilation or execution.
func (environment Environment) ValidateDiskEvidenceOutputs(definition Definition) error {
	if environment.GitLab != nil && len(environment.DiskInspectionProfiles) != 0 {
		for _, output := range definition.Outputs {
			if output.Format == "disk-image" {
				return e.New(e.CodeEngineCapability, "GitLab disk outputs do not support diskInspectionProfiles")
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(environment.DiskEvidenceOverrides)) {
		found := false
		for _, output := range definition.Outputs {
			if output.Name == name && output.Format == "disk-image" {
				found = true
			}
		}
		if !found {
			return e.New(e.CodeInvalidCatalog, "disk evidence override %q is not a selected disk output", name)
		}
	}
	return nil
}
