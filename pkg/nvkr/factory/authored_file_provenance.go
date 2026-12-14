// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"net/url"
	"sort"
	"strings"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/material"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/provenance"
)

// authoredFileDependencies binds the metadata-only captured manifest using the
// existing build-material manifest family. The schema distinguishes authored
// capture from observed producer materials; neither digest grants authority.
func authoredFileDependencies(plan *Plan) ([]provenance.Dependency, error) {
	var dependencies []provenance.Dependency
	for _, build := range plan.Builds {
		if build.Graph == nil {
			continue
		}
		for _, node := range build.Graph.Nodes {
			if len(node.Files) == 0 {
				continue
			}
			if err := material.ValidateFileTrees(node.Files); err != nil {
				return nil, err
			}
			manifest := struct {
				SchemaVersion string              `json:"schemaVersion"`
				Files         []material.FileTree `json:"files"`
			}{SchemaVersion: "nvkr.dev/authored-file-manifest/v1", Files: material.FileManifest(node.Files)}
			digest, err := canonical.Digest(canonical.KindBuildMaterialManifest, manifest)
			if err != nil {
				return nil, err
			}
			dependencies = append(dependencies, provenance.Dependency{URI: "nvkr:authored-files/" + url.PathEscape(build.Name) + "/" + url.PathEscape(node.ID) + "?" + url.Values{"platform": {build.Platform}}.Encode(), Digest: map[string]string{"sha256": strings.TrimPrefix(digest, "sha256:")}})
		}
	}
	sort.Slice(dependencies, func(i, j int) bool { return dependencies[i].URI < dependencies[j].URI })
	return dependencies, nil
}
