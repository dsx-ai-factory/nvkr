// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package catalog

import (
	"maps"
	"slices"
	"sort"
	"strings"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/sourceinput"
)

func validateSourcePreparationDeclarations(sources map[string]Source) error {
	for _, name := range sortedSourceNames(sources) {
		source := sources[name]
		if len(source.Submodules)+len(source.Patches) == 0 {
			continue
		}
		if source.Kind != "" || source.Tool != nil || len(source.VendorCommand) != 0 {
			return e.New(e.CodeEngineCapability, "source %q preparation requires ordinary Git without vendoring", name)
		}
		if len(source.Patches) > 64 || len(source.Submodules) > 256 {
			return e.New(e.CodeInvalidCatalog, "source %q preparation exceeds its bound", name)
		}
		seen := map[string]bool{}
		for _, patch := range source.Patches {
			if !sourceinput.SafePath(patch.Name) || seen[patch.Name] {
				return e.New(e.CodeInvalidCatalog, "source %q has an unsafe or duplicate patch", name)
			}
			if !canonical.IsDigest(patch.SHA256) {
				return e.New(e.CodeUnpinnedSource, "source %q patch is not pinned", name)
			}
			seen[patch.Name] = true
		}
		paths := make([]string, 0, len(source.Submodules))
		for path := range source.Submodules {
			paths = append(paths, path)
		}
		sort.Strings(paths)
		for i, path := range paths {
			if !sourceinput.SafePath(path) {
				return e.New(e.CodeInvalidCatalog, "source %q has unsafe submodule path %q", name, path)
			}
			if _, exists := sources[source.Submodules[path]]; !exists {
				return e.New(e.CodeInvalidCatalog, "source %q references unknown child source %q", name, source.Submodules[path])
			}
			for _, previous := range paths[:i] {
				if strings.HasPrefix(path, previous+"/") {
					return e.New(e.CodeInvalidCatalog, "source %q has overlapping child paths", name)
				}
			}
		}
		remaining := 257
		var visit func(string, []string) error
		visit = func(current string, parents []string) error {
			remaining--
			if remaining < 0 || len(parents) > 8 || slices.Contains(parents, current) {
				return e.New(e.CodeInvalidCatalog, "source %q has cyclic or excessive submodules", name)
			}
			for _, child := range slices.Sorted(maps.Keys(sources[current].Submodules)) {
				if err := visit(sources[current].Submodules[child], append(slices.Clone(parents), current)); err != nil {
					return err
				}
			}
			return nil
		}
		if err := visit(name, nil); err != nil {
			return err
		}
	}
	return nil
}

func validateSourcePreparationComponent(component Component) error {
	if component.SourcePreparation != nil && (!component.FromSource || len(component.VendorCommand) != 0) {
		return e.New(e.CodeEngineCapability, "source preparation requires an ordinary from-source producer without vendoring")
	}
	return sourceinput.Validate(component.SourcePreparation)
}

func resolveSourcePreparation(provider DataProvider, sources map[string]Source, lock *PinLock, name string, ancestors []string) (*sourceinput.Preparation, error) {
	remaining := 256
	return resolveBoundedSourcePreparation(provider, sources, lock, name, ancestors, &remaining)
}

func resolveBoundedSourcePreparation(provider DataProvider, sources map[string]Source, lock *PinLock, name string, ancestors []string, remaining *int) (*sourceinput.Preparation, error) {
	source, ok := sources[name]
	if !ok {
		return nil, e.New(e.CodeInvalidCatalog, "unknown submodule source %q", name)
	}
	if slices.Contains(ancestors, name) || len(ancestors) > 8 {
		return nil, e.New(e.CodeInvalidCatalog, "cyclic or excessive submodule source depth at %q", name)
	}
	if len(source.Submodules) == 0 && len(source.Patches) == 0 {
		return nil, nil
	}
	if source.Kind != "" || source.Tool != nil || len(source.VendorCommand) != 0 {
		return nil, e.New(e.CodeEngineCapability, "source %q preparation requires an ordinary Git source without a vendor command", name)
	}
	if len(source.Submodules) > 256 {
		return nil, e.New(e.CodeInvalidCatalog, "source %q exceeds its submodule bound", name)
	}
	resolved := Component{FromSource: true}
	if err := resolvePatches(provider, name, &resolved, source.Patches); err != nil {
		return nil, err
	}
	preparation := &sourceinput.Preparation{}
	for _, patch := range resolved.Patches {
		preparation.Patches = append(preparation.Patches, sourceinput.Patch(patch))
	}
	paths := make([]string, 0, len(source.Submodules))
	for path := range source.Submodules {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	for _, path := range paths {
		*remaining--
		if *remaining < 0 || !sourceinput.SafePath(path) {
			return nil, e.New(e.CodeInvalidCatalog, "unsafe or excessive submodule materials")
		}
		childName := source.Submodules[path]
		child, exists := sources[childName]
		pin, pinned := lock.Pins[childName]
		if !exists || !pinned {
			return nil, e.New(e.CodeUnpinnedSource, "submodule %q source %q has no independent catalog pin", path, childName)
		}
		if child.Kind != "" || child.Tool != nil || len(child.VendorCommand) != 0 {
			return nil, e.New(e.CodeEngineCapability, "submodule %q must be an ordinary Git source without vendoring", path)
		}
		nested, err := resolveBoundedSourcePreparation(provider, sources, lock, childName, append(slices.Clone(ancestors), name), remaining)
		if err != nil {
			return nil, err
		}
		preparation.Submodules = append(preparation.Submodules, sourceinput.Material{Path: path, Repo: child.Repo, Commit: pin.Commit, TreeHash: pin.TreeHash, Preparation: nested})
	}
	if err := sourceinput.Validate(preparation); err != nil {
		return nil, err
	}
	return preparation, nil
}
