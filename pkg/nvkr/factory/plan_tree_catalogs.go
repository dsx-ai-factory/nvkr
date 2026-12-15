// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"context"
	"encoding/json"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

// pathListStorage reports whether snapshots use a sorted path list rather than digest keys.
func pathListStorage(storage string) bool {
	return storage == pathListPlanTreeStorage || storage == rootCatalogPlanTreeStorage
}

func joinTreeCatalogs(ctx context.Context, raw json.RawMessage, files map[string][]byte, storage string) (planFields, error) {
	refs := planFields{}
	if pathListStorage(storage) {
		if err := canonical.ValidateJSONDocument(raw); err != nil {
			return nil, e.Wrap(e.CodePipelineDrift, err, "invalid Plan snapshot list")
		}
		var list []map[string]string
		if err := json.Unmarshal(raw, &list); err != nil || len(list) == 0 || len(list) > maxGeneratedDirEntries {
			return nil, e.New(e.CodePipelineDrift, "invalid Plan snapshot list")
		}
		previous := ""
		for _, ref := range list {
			file, present := ref["file"]
			if len(ref) != 1 || !present {
				return nil, e.New(e.CodePipelineDrift, "invalid Plan snapshot reference")
			}
			if !isPlanStoreRecord(file) || file <= previous {
				return nil, e.New(e.CodePipelineDrift, "unordered, duplicate or unsafe Plan snapshot")
			}
			previous = file
			encoded, err := canonical.Marshal(ref)
			if err != nil {
				return nil, err
			}
			refs[file] = encoded
		}
	} else if err := json.Unmarshal(raw, &refs); err != nil {
		return nil, e.Wrap(e.CodePipelineDrift, err, "reading Plan snapshots")
	}
	catalogs := planFields{}
	size := int64(0)
	for _, key := range sortedKeys(refs) {
		if err := ctx.Err(); err != nil {
			return nil, e.Wrap(e.CodeTimeout, err, "joining Plan snapshots canceled")
		}
		value, err := treeCatalogRecords(refs[key], files, true)
		if err != nil {
			return nil, err
		}
		size += int64(len(value))
		if size > MaxPlanBytes {
			return nil, e.New(e.CodePipelineDrift, "catalog snapshots exceed decoded size bound")
		}
		digest := key
		if pathListStorage(storage) {
			var snapshot catalog.Catalog
			if err := canonical.UnmarshalExact(value, &snapshot); err != nil {
				return nil, e.Wrap(e.CodePipelineDrift, err, "decoding Plan snapshot")
			}
			digest, err = snapshot.SnapshotDigest()
			if err != nil {
				return nil, e.Wrap(e.CodePipelineDrift, err, "deriving Plan snapshot identity")
			}
			if _, duplicate := catalogs[digest]; duplicate {
				return nil, e.New(e.CodePipelineDrift, "duplicate Plan snapshot identity")
			}
		}
		catalogs[digest] = value
	}
	return catalogs, nil
}
