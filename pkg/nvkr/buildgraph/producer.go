// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package buildgraph

import (
	"maps"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/provenance"
)

// ProducerFacts is the common projection of a resolved native component for
// factory and the SBOM writer. Resolution has already rendered the stamps and
// applied the output's pins. Never look up the component in a catalog again.
func ProducerFacts(c catalog.NamedComponent) provenance.Producer {
	p := provenance.Producer{Component: c.Name, VersionStamps: maps.Clone(c.VersionStamp)}
	if c.FromSource {
		p.Source = &provenance.Revision{Repository: c.Repo, Commit: c.Commit, Tree: c.TreeHash}
		p.SourceTag = c.Tag
	}
	return p
}
