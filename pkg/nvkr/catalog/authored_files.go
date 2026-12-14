// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package catalog

import (
	"context"
	"errors"
	"maps"
	"os"
	"path"
	"slices"
	"strings"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/material"
	"sigs.k8s.io/yaml"
)

// FileTreeProvider captures normalized executable modes and complete directory membership
// through the same bounded no-follow boundary as ordinary catalog reads.
type FileTreeProvider interface {
	ReadFileTreeContext(context.Context, string) (material.FileTree, error)
}

func (provider dirProvider) ReadFileTreeContext(ctx context.Context, name string) (material.FileTree, error) {
	if err := material.ValidateAuthoredPath(name); err != nil {
		return material.FileTree{}, err
	}
	tree, err := readAuthoredTree(ctx, provider.root, name)
	if err != nil {
		return material.FileTree{}, normalizeCatalogContextError(ctx, e.Wrap(e.CodeInvalidCatalog, err, "capturing authored path %q", name), "authored file capture")
	}
	return tree, nil
}

func (provider *boundContextProvider) readFileTree(name string) (material.FileTree, error) {
	reader, ok := provider.provider.(FileTreeProvider)
	if !ok {
		return material.FileTree{}, e.New(e.CodeEngineCapability, "catalog provider cannot capture authored file trees")
	}
	if err := requireCatalogContext(provider.ctx, "authored file capture"); err != nil {
		return material.FileTree{}, err
	}
	provider.mu.Lock()
	defer provider.mu.Unlock()
	if err := requireCatalogContext(provider.ctx, "authored file capture"); err != nil {
		return material.FileTree{}, err
	}
	if tree, ok := provider.fileTrees[name]; ok {
		return material.CloneFileTrees([]material.FileTree{tree})[0], nil
	}
	tree, err := reader.ReadFileTreeContext(provider.ctx, name)
	if err != nil {
		return material.FileTree{}, err
	}
	if tree.Path != name {
		return material.FileTree{}, e.New(e.CodeInvalidCatalog, "authored reader returned another root")
	}
	if err := material.ValidateFileTrees([]material.FileTree{tree}); err != nil {
		return material.FileTree{}, err
	}
	var size int64
	for _, entry := range tree.Entries {
		if err := material.ValidateAuthoredDepth(entry.Path); err != nil {
			return material.FileTree{}, err
		}
		size += entry.Size
	}
	if size > MaxCatalogTotalBytes-provider.totalBytes || len(tree.Entries) > MaxCatalogDirectoryEntries-provider.directoryEntries {
		return material.FileTree{}, e.New(e.CodeInvalidCatalog, "authored capture exceeds catalog aggregate bounds")
	}
	provider.totalBytes += size
	provider.directoryEntries += len(tree.Entries)
	if provider.fileTrees == nil {
		provider.fileTrees = map[string]material.FileTree{}
	}
	provider.fileTrees[name] = material.CloneFileTrees([]material.FileTree{tree})[0]
	return material.CloneFileTrees([]material.FileTree{tree})[0], nil
}

func resolveFiles(p DataProvider, c *Component, names []string) error {
	if len(names) == 0 {
		return nil
	}
	if c.BuilderType != BuilderPinnedTool {
		return e.New(e.CodeInvalidCatalog, "files require pinned-tool")
	}
	if err := material.ValidateFileDeclarations(names); err != nil {
		return err
	}
	// Admit the existing platform, tool and output contracts before reading files.
	if c.ToolExecutable == nil || len(c.Platforms) != 1 || c.ToolExecutable.Platform != c.Platforms[0] {
		return e.New(e.CodeEngineCapability, "authored files require an exact tool platform")
	}
	reader, ok := p.(*boundContextProvider)
	if !ok {
		return e.New(e.CodeEngineCapability, "authored files require a bounded context reader")
	}
	ordered := slices.Clone(names)
	slices.Sort(ordered)
	for _, name := range ordered {
		if err := material.ValidateAuthoredDepth(name); err != nil {
			return err
		}
		tree, err := reader.readFileTree(name)
		if err != nil {
			return err
		}
		c.Files = append(c.Files, tree)
	}
	return nil
}

// FilterProducerFilesContext removes producer-owned files and directory contents from an
// authored-file discovery list. Ownership is admitted by the catalog parser and
// resolved tool contract before it can hide nested registry names. Other nested
// producer catalogs remain in the list, including individually declared registry
// files. Names are repository-relative.
func FilterProducerFilesContext(ctx context.Context, root string, names []string) ([]string, error) {
	return filterProducerFiles(ctx, root, names, false)
}

// FilterMaintenanceFilesContext also retains lock-free templates for the caller
// to check for changes. Their declarations never establish ownership: callers
// must authenticate any template they change before staging edits.
// Explicitly imported fragments remain maintenance inputs even when captured by
// a producer; unrelated captured files remain excluded.
func FilterMaintenanceFilesContext(ctx context.Context, root string, names []string) ([]string, error) {
	return filterProducerFiles(ctx, root, names, true)
}

func filterProducerFiles(ctx context.Context, root string, names []string, allowTemplates bool) ([]string, error) {
	ordered := slices.Clone(names)
	slices.SortFunc(ordered, func(a, b string) int {
		if d := strings.Count(a, "/") - strings.Count(b, "/"); d != 0 {
			return d
		}
		return strings.Compare(a, b)
	})
	owned := []string{}
	ownedFiles := map[string]bool{}
	imports := map[string]bool{}
	result := []string{}
	for _, name := range ordered {
		if err := requireCatalogContext(ctx, "producer discovery"); err != nil {
			return nil, err
		}
		if slices.ContainsFunc(owned, func(owner string) bool { return name == owner || strings.HasPrefix(name, owner+"/") }) {
			if path.Base(name) == RegistryFile {
				if err := rejectOwnedCatalog(ctx, root, name); err != nil {
					return nil, err
				}
			}
			continue
		}
		result = append(result, name)
		if path.Base(name) != RegistryFile {
			continue
		}
		if err := material.ValidateAuthoredPath(name); err != nil {
			return nil, err
		}
		provider, err := BindContext(ctx, discoveryProvider{inspectionProvider{source: Dir(root).(ContextDataProvider), directory: path.Dir(name)}})
		if err != nil {
			return nil, err
		}
		reg, err := readRegistry(provider)
		if err != nil {
			return nil, err
		}
		if allowTemplates {
			// readRegistry has authenticated each explicit fragment against its
			// digest. Retain only names already present in the caller's inventory.
			for _, imp := range reg.Imports {
				fragmentName := path.Join(path.Dir(name), imp.Path)
				if !slices.Contains(names, fragmentName) {
					continue
				}
				if err := material.ValidateAuthoredPath(fragmentName); err != nil {
					return nil, err
				}
				imports[fragmentName] = true
			}
		}
		hasFiles := false
		for _, component := range reg.Components {
			hasFiles = hasFiles || len(component.Files) != 0
		}
		if !hasFiles {
			continue
		}
		lock, err := readLock(provider)
		if allowTemplates && errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if err := validateLockAgainstRegistry(reg, lock, true); err != nil {
			return nil, err
		}
		loaded, err := resolveRecordedCatalog(ctx, provider, reg, lock)
		if err != nil {
			return nil, err
		}
		for _, component := range slices.Sorted(maps.Keys(loaded.Components)) {
			for _, tree := range loaded.Components[component].Files {
				if tree.Entries[0].Directory {
					for _, entry := range tree.Entries {
						if !entry.Directory && path.Base(entry.Path) == RegistryFile {
							if err := rejectOwnedRegistry(entry.Data, path.Join(path.Dir(name), entry.Path)); err != nil {
								return nil, err
							}
						}
					}
					owned = append(owned, path.Join(path.Dir(name), tree.Path))
				} else if path.Base(tree.Path) != RegistryFile {
					ownedFiles[path.Join(path.Dir(name), tree.Path)] = true
				}
			}
		}

	}
	// An individual file can sort before its declaring registry at the same
	// depth. Remove it only after all ownership declarations have been admitted.
	result = slices.DeleteFunc(result, func(name string) bool { return ownedFiles[name] })
	for _, name := range names {
		if imports[name] {
			result = append(result, name)
		}
	}
	slices.Sort(result)
	return slices.Compact(result), nil
}

// Discovery confines ordinary paths beneath the supplied root, but an explicit
// fragment import retains its independent sibling-root boundary. Inventory may
// start at a leaf catalog whose authenticated fragments are beside that leaf.
type discoveryProvider struct{ inspectionProvider }

func (p discoveryProvider) ReadFragmentContext(ctx context.Context, name string) ([]byte, error) {
	if err := ValidateFragmentPath(name); err != nil {
		return nil, err
	}
	resolved := path.Join(p.directory, name)
	if resolved != ".." && !strings.HasPrefix(resolved, "../") {
		// The reference bound belongs to name; the joined repository path uses
		// the ordinary provider's independent traversal bound.
		return p.source.ReadFileContext(ctx, resolved)
	}
	reader, ok := p.source.(FragmentDataProvider)
	if !ok {
		return nil, e.New(e.CodeEngineCapability, "discovery reader cannot read catalog fragments")
	}
	return reader.ReadFragmentContext(ctx, resolved)
}

func (p inspectionProvider) ReadFileTreeContext(ctx context.Context, name string) (material.FileTree, error) {
	if err := material.ValidateAuthoredPath(name); err != nil {
		return material.FileTree{}, err
	}
	if err := material.ValidateAuthoredDepth(name); err != nil {
		return material.FileTree{}, err
	}
	if p.directory != "." {
		if err := validateCatalogPath(p.directory); err != nil {
			return material.FileTree{}, err
		}
	}
	resolved := path.Join(p.directory, name)
	reader, ok := p.source.(FileTreeProvider)
	if !ok {
		return material.FileTree{}, e.New(e.CodeEngineCapability, "inspection reader cannot capture authored files")
	}
	tree, err := reader.ReadFileTreeContext(ctx, resolved)
	if err != nil {
		return material.FileTree{}, err
	}
	prefix := strings.TrimSuffix(resolved, name)
	tree.Path = name
	for i := range tree.Entries {
		tree.Entries[i].Path = strings.TrimPrefix(tree.Entries[i].Path, prefix)
	}
	return tree, nil
}

// An owned data tree may contain another registry format, but cannot hide an
// NVKR registry even when that registry is malformed or not directly selected.
func rejectOwnedCatalog(ctx context.Context, root, name string) error {
	provider, err := BindContext(ctx, Dir(root))
	if err != nil {
		return err
	}
	raw, err := provider.ReadFile(name)
	if err != nil {
		return err
	}
	return rejectOwnedRegistry(raw, name)
}

func rejectOwnedRegistry(raw []byte, name string) error {
	var document any
	if err := yaml.UnmarshalStrict(raw, &document); err != nil {
		return e.Wrap(e.CodeInvalidCatalog, err, "reading owned registry %q", name)
	}
	header, object := document.(map[string]any)
	if !object {
		return nil
	}
	kind, _ := header["kind"].(string)
	version, _ := header["apiVersion"].(string)
	if kind == "SourceBuildRegistry" || strings.HasPrefix(version, "nvkr.dev/catalog/") {
		return e.New(e.CodeAmbiguous, "NVKR catalog %q is inside a producer-owned data directory", name)
	}
	return nil
}
