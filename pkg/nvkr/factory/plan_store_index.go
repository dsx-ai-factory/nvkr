// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"context"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/dsx-ai-factory/nvkr/internal/securepath"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

// PlanStoreIndexPath is the retired descriptive index. Generation sweeps a
// leftover file at this reserved path; navigation is reconstructed on demand.
const PlanStoreIndexPath = PlanStoreDirectory + "/index.json"

// ReadPlanStoreIndex reconstructs descriptive navigation from the repository's
// owning manifests and frozen records. It does not read the stored index, write
// files, resolve catalogs, or confer execution authority.
func ReadPlanStoreIndex(ctx context.Context, root string) ([]byte, error) {
	if ctx == nil || strings.TrimSpace(root) == "" {
		return nil, e.New(e.CodeUsage, "Plan-store navigation requires context and repository root")
	}
	if err := ctx.Err(); err != nil {
		return nil, e.Wrap(e.CodeTimeout, err, "reading Plan-store navigation")
	}
	raw, err := planStoreIndex(ctx, root)
	var coded *e.Error
	if err != nil && !errors.As(err, &coded) {
		return nil, e.Wrap(e.CodePipelineDrift, err, "reading Plan-store navigation")
	}
	return raw, err
}

type planStoreOwner struct {
	Member  GeneratedMember
	Bundles []string
	// Observed is populated only for path-only owners, with bounded disk bytes.
	Observed []byte
}

type planStoreVariant struct {
	File    string   `json:"file"`
	SHA256  string   `json:"sha256"`
	Bundles []string `json:"bundles"`
}

func planStoreIndex(ctx context.Context, root string) ([]byte, error) {
	owners, bundles, err := planStoreOwnership(ctx, root)
	if err != nil {
		return nil, err
	}
	jobs, err := planStoreNavigation(ctx, root, bundles)
	if err != nil {
		return nil, err
	}
	return encodePlanStoreIndex(owners, jobs)
}

func encodePlanStoreIndex(owners map[string]planStoreOwner, jobs map[string][]planStoreJobVariant) ([]byte, error) {
	groups := map[string][]planStoreVariant{}
	for _, name := range sortedKeys(owners) {
		owner := owners[name]
		slices.Sort(owner.Bundles)
		relative := strings.TrimPrefix(name, PlanStoreDirectory+"/")
		logical := strings.TrimSuffix(relative, path.Ext(relative))
		if index := strings.LastIndex(logical, "@"); index >= 0 {
			logical = logical[:index]
		}
		groups[logical] = append(groups[logical], planStoreVariant{relative, owner.Member.SHA256, owner.Bundles})
	}
	raw, err := treeJSON(planStoreIndexDocument{Objects: groups, Jobs: jobs})
	if err != nil {
		return nil, err
	}
	if int64(len(raw)) > maxGeneratedFileBytes {
		return nil, e.New(e.CodePipelineDrift, "shared Plan index exceeds member bound")
	}
	return raw, nil
}

// Traverse only the reserved store, without following links. Both existing
// files and directories count toward the finite inventory bound.
func planStoreInventory(ctx context.Context, root string) ([]string, []string, error) {
	directory := filepath.Join(root, PlanStoreDirectory)
	if _, err := os.Lstat(directory); errors.Is(err, os.ErrNotExist) {
		return nil, nil, nil
	}
	var files, directories []string
	count := 0
	var walk func(string) error
	walk = func(relative string) error {
		if err := ctx.Err(); err != nil {
			return e.Wrap(e.CodeTimeout, err, "reading shared Plan inventory")
		}
		name := path.Join(PlanStoreDirectory, relative)
		if err := validateGeneratedDirectoryChain(root, name); err != nil {
			return e.Wrap(e.CodePipelineDrift, err, "unsafe shared Plan directory")
		}
		dir, _, err := securepath.OpenDirectory(filepath.Join(root, filepath.FromSlash(name)))
		if err != nil {
			return e.Wrap(e.CodePipelineDrift, err, "opening shared Plan directory")
		}
		entries, readErr := dir.ReadDir(maxGeneratedDirEntries - count + 1)
		closeErr := dir.Close()
		count += len(entries)
		if (readErr != nil && !errors.Is(readErr, io.EOF)) || closeErr != nil || count > maxGeneratedDirEntries {
			return e.New(e.CodePipelineDrift, "shared Plan store exceeds directory bound or cannot be read")
		}
		for _, entry := range entries {
			child := path.Join(relative, entry.Name())
			if entry.IsDir() {
				if strings.HasPrefix(entry.Name(), ".nvkr-run-stage-") || !isPlanStorePath(PlanStoreDirectory+"/"+child+"/object@000000000000.json") {
					return e.New(e.CodePipelineDrift, "unexpected shared Plan directory %q", child)
				}
				directories = append(directories, child)
				if err := walk(child); err != nil {
					return err
				}
			} else {
				files = append(files, child)
			}
		}
		return nil
	}
	if err := walk("."); err != nil {
		return nil, nil, err
	}
	slices.Sort(files)
	return files, directories, nil
}

// Empty generated directories can remain after a crash during object retirement.
// Remove only empty directories in the already admitted store; never recursively.
func prunePlanStoreDirectories(ctx context.Context, root string) error {
	var directories []string
	count := 0
	err := filepath.WalkDir(filepath.Join(root, PlanStoreDirectory), func(name string, entry os.DirEntry, err error) error {
		if errors.Is(err, os.ErrNotExist) && name == filepath.Join(root, PlanStoreDirectory) {
			return nil // No shared records in a packed legacy bundle.
		}
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return e.Wrap(e.CodeTimeout, err, "pruning shared Plan directories")
		}
		count++
		if count > maxGeneratedDirEntries+1 {
			return e.New(e.CodePipelineDrift, "shared Plan store exceeds directory bound")
		}
		if entry.IsDir() && name != filepath.Join(root, PlanStoreDirectory) {
			directories = append(directories, name)
		}
		return nil
	})
	if err != nil {
		return err
	}
	slices.SortFunc(directories, func(a, b string) int { return len(b) - len(a) })
	for _, name := range directories {
		if err := ctx.Err(); err != nil {
			return e.Wrap(e.CodeTimeout, err, "pruning shared Plan directories")
		}
		entries, err := os.ReadDir(name)
		if err != nil {
			return err
		}
		if len(entries) == 0 {
			if err := os.Remove(name); err != nil {
				return err
			}
		}
	}
	return nil
}
