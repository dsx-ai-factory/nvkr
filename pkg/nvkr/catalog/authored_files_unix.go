// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package catalog

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path"
	"slices"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/material"
	"golang.org/x/sys/unix"
)

func readAuthoredTree(ctx context.Context, root, name string) (material.FileTree, error) {
	tree := material.FileTree{Path: name}
	file, info, err := openCatalogPath(ctx, root, name, true)
	if errors.Is(err, unix.ENOTDIR) {
		file, info, err = openCatalogPath(ctx, root, name, false)
	}
	if err != nil {
		return tree, err
	}
	defer file.Close()
	var total int64
	err = captureAuthoredEntry(ctx, file, info, name, 0, &tree.Entries, &total)
	if err != nil {
		return material.FileTree{}, err
	}
	slices.SortFunc(tree.Entries, func(a, b material.FileEntry) int {
		if a.Path < b.Path {
			return -1
		}
		if a.Path > b.Path {
			return 1
		}
		return 0
	})
	if err := material.ValidateFileTrees([]material.FileTree{tree}); err != nil {
		return material.FileTree{}, err
	}
	return tree, nil
}

func captureAuthoredEntry(ctx context.Context, file *os.File, before os.FileInfo, name string, depth int, entries *[]material.FileEntry, total *int64) error {
	if err := requireCatalogContext(ctx, "authored capture"); err != nil {
		return err
	}
	if err := material.ValidateAuthoredPath(name); err != nil {
		return err
	}
	if depth > material.MaxAuthoredDepth || len(*entries) >= material.MaxAuthoredEntries {
		return fmt.Errorf("authored entry count exceeds bound")
	}
	if before.Mode()&(os.ModeSetuid|os.ModeSetgid|os.ModeSticky) != 0 {
		return fmt.Errorf("authored path %q has special permission bits", name)
	}
	entry := material.FileEntry{Path: name, Mode: material.NormalizedFileMode(uint32(before.Mode().Perm()), before.IsDir()), Directory: before.IsDir()}
	if !before.IsDir() {
		if before.Size() < 0 || before.Size() > material.MaxAuthoredFileBytes || before.Size() > material.MaxAuthoredTotalBytes-*total {
			return fmt.Errorf("authored file %q exceeds byte bound", name)
		}
		raw, err := readCatalogFile(ctx, file, material.MaxAuthoredFileBytes)
		if err != nil {
			return err
		}
		entry.Data = raw
		entry.Size = int64(len(raw))
		entry.Digest = fmt.Sprintf("sha256:%x", sha256.Sum256(raw))
		*total += entry.Size
	}
	*entries = append(*entries, entry)
	if before.IsDir() {
		state := &catalogWalkState{entries: len(*entries)}
		children, err := readCatalogDirectoryEntries(ctx, file, state)
		if err != nil {
			return err
		}
		for _, child := range children {
			opened, info, err := openCatalogChild(file, child.Name(), child.IsDir())
			if err != nil {
				return err
			}
			captureErr := captureAuthoredEntry(ctx, opened, info, path.Join(name, child.Name()), depth+1, entries, total)
			if err := errors.Join(captureErr, opened.Close()); err != nil {
				return err
			}
		}
	}
	after, err := file.Stat()
	if err != nil {
		return err
	}
	if before.Mode() != after.Mode() || before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime()) || !os.SameFile(before, after) || (!before.IsDir() && entry.Size != after.Size()) {
		return fmt.Errorf("authored path %q changed during capture", name)
	}
	return requireCatalogContext(ctx, "authored capture")
}
