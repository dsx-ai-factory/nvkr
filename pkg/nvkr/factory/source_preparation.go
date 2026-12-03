// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"net/url"
	"strings"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/provenance"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/sourceinput"
)

// The validated fetch description already binds these inputs to its IR digest.
// Keep every transitive source and exact patch visible in signed provenance too.
func sourcePreparationDependencies(preparation *sourceinput.Preparation) []provenance.Dependency {
	var dependencies []provenance.Dependency
	if preparation == nil {
		return dependencies
	}
	for _, child := range preparation.Submodules {
		dependencies = append(dependencies, provenance.SourceDependency(child.Repo, child.Commit, child.TreeHash))
		dependencies = append(dependencies, sourcePreparationDependencies(child.Preparation)...)
	}
	for _, patch := range preparation.Patches {
		dependencies = append(dependencies, provenance.Dependency{URI: "nvkr:source-patch/" + url.PathEscape(patch.Name) + "@" + patch.SHA256,
			Digest: map[string]string{"sha256": strings.TrimPrefix(patch.SHA256, "sha256:")}})
	}
	return dependencies
}
