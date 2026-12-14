// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"context"
	"path"
	"strings"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/material"
)

func (provider *snapshotCatalogProvider) ReadFileTreeContext(ctx context.Context, name string) (material.FileTree, error) {
	if err := snapshotContext(ctx); err != nil {
		return material.FileTree{}, err
	}
	if err := material.ValidateAuthoredPath(name); err != nil {
		return material.FileTree{}, err
	}
	key := path.Join(provider.prefix, name)
	state := provider.state
	tree, found := state.trees[key]
	if !found {
		reader, ok := state.source.(catalog.FileTreeProvider)
		if !ok {
			return material.FileTree{}, e.New(e.CodeInvalidCatalog, "input snapshot omits authored tree %q", key)
		}
		var err error
		tree, err = reader.ReadFileTreeContext(ctx, key)
		if err != nil {
			return material.FileTree{}, err
		}
		if err := material.ValidateFileTrees([]material.FileTree{tree}); err != nil {
			return material.FileTree{}, err
		}
		var size int64
		for _, entry := range tree.Entries {
			size += entry.Size
		}
		if size > catalog.MaxCatalogTotalBytes-state.totalBytes || len(tree.Entries) > catalog.MaxCatalogDirectoryEntries-state.entries {
			return material.FileTree{}, e.New(e.CodeInvalidCatalog, "input snapshot authored trees exceed bounds")
		}
		state.totalBytes += size
		state.entries += len(tree.Entries)
		state.trees[key] = material.CloneFileTrees([]material.FileTree{tree})[0]
	}
	state.usedTrees[key] = true
	result := material.CloneFileTrees([]material.FileTree{tree})[0]
	result.Path = name
	for i := range result.Entries {
		result.Entries[i].Path = strings.TrimPrefix(result.Entries[i].Path, provider.prefix+"/")
	}
	return result, nil
}
