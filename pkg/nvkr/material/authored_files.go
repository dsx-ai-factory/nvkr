// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package material

import (
	"crypto/sha256"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strings"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

const (
	MaxAuthoredFileBytes  int64 = 4 << 20
	MaxAuthoredTotalBytes int64 = 32 << 20
	MaxAuthoredEntries          = 1024
	MaxAuthoredDepth            = 16
)

// FileEntry describes captured bytes or an explicit directory, including empty
// directories. Data travels with the Plan but is excluded from its Build projection.
type FileEntry struct {
	Path      string `json:"path"`
	Mode      uint32 `json:"mode"`
	Size      int64  `json:"size"`
	Digest    string `json:"digest,omitempty"`
	Directory bool   `json:"directory,omitempty"`
	Data      []byte `json:"data,omitempty"`
}

// FileTree is one rooted declaration and its complete captured closure.
// It is descriptive; ValidateFileTrees authenticates its byte correspondence.
type FileTree struct {
	Path    string      `json:"path"`
	Entries []FileEntry `json:"entries"`
}

func ValidateAuthoredPath(name string) error {
	if name == "." || !fs.ValidPath(name) || strings.ContainsAny(name, "\\:\x00") || !canonicalText(name, 4096) {
		return e.New(e.CodeInvalidCatalog, "unsafe authored-file path %q", name)
	}
	return nil
}

// ValidateAuthoredDepth applies to catalog-relative names, never checkout prefixes.
func ValidateAuthoredDepth(name string) error {
	if err := ValidateAuthoredPath(name); err != nil {
		return err
	}
	if strings.Count(name, "/") > MaxAuthoredDepth {
		return e.New(e.CodeInvalidCatalog, "authored path %q exceeds depth bound", name)
	}
	return nil
}

// NormalizedFileMode is the permission mode exposed by staging and Build identity.
func NormalizedFileMode(mode uint32, directory bool) uint32 {
	if directory || mode&0111 != 0 {
		return 0555
	}
	return 0444
}

func ValidateFileDeclarations(names []string) error {
	if len(names) > MaxAuthoredEntries {
		return e.New(e.CodeInvalidCatalog, "too many authored-file declarations")
	}
	ordered := slices.Clone(names)
	slices.Sort(ordered)
	for i, name := range ordered {
		if err := ValidateAuthoredPath(name); err != nil {
			return err
		}
		for _, prior := range ordered[:i] {
			if name == prior || strings.HasPrefix(name, prior+"/") {
				return e.New(e.CodeInvalidCatalog, "overlapping authored-file declarations %q and %q", prior, name)
			}
		}
	}
	return nil
}

// ValidateFileTrees checks canonical membership, ancestry, modes, bounds and bytes.
func ValidateFileTrees(trees []FileTree) error {
	names := make([]string, 0, len(trees))
	count := 0
	var total int64
	previous := ""
	for _, tree := range trees {
		names = append(names, tree.Path)
		if tree.Path <= previous {
			return e.New(e.CodeInvalidCatalog, "authored trees must be sorted and unique")
		}
		previous = tree.Path
		if len(tree.Entries) == 0 || tree.Entries[0].Path != tree.Path {
			return e.New(e.CodeInvalidCatalog, "authored tree %q omits its root", tree.Path)
		}
		seen := map[string]bool{}
		last := ""
		for _, entry := range tree.Entries {
			count++
			if count > MaxAuthoredEntries || entry.Size < 0 || entry.Size > MaxAuthoredFileBytes || entry.Size > MaxAuthoredTotalBytes-total {
				return e.New(e.CodeInvalidCatalog, "authored files exceed count or size bound")
			}
			total += entry.Size
			if err := ValidateAuthoredPath(entry.Path); err != nil {
				return err
			}
			if strings.Count(strings.TrimPrefix(entry.Path, tree.Path), "/") > MaxAuthoredDepth {
				return e.New(e.CodeInvalidCatalog, "authored tree exceeds depth bound")
			}
			if entry.Path <= last || entry.Mode & ^uint32(0777) != 0 {
				return e.New(e.CodeInvalidCatalog, "authored entries must have sorted unique paths and permission-only modes")
			}
			last = entry.Path
			if entry.Path != tree.Path {
				if !strings.HasPrefix(entry.Path, tree.Path+"/") || !seen[path.Dir(entry.Path)] {
					return e.New(e.CodeInvalidCatalog, "authored entry %q has no declared directory parent", entry.Path)
				}
			}
			if entry.Directory {
				if entry.Size != 0 || entry.Digest != "" || len(entry.Data) != 0 {
					return e.New(e.CodeInvalidCatalog, "authored directory %q carries file data", entry.Path)
				}
			} else if int64(len(entry.Data)) != entry.Size || entry.Digest != fmt.Sprintf("sha256:%x", sha256.Sum256(entry.Data)) {
				return e.New(e.CodeVerifyFailed, "authored file %q differs from its manifest", entry.Path)
			}
			seen[entry.Path] = entry.Directory
		}
	}
	return ValidateFileDeclarations(names)
}

func CloneFileTrees(trees []FileTree) []FileTree {
	result := slices.Clone(trees)
	for i := range result {
		result[i].Entries = slices.Clone(trees[i].Entries)
		for j := range result[i].Entries {
			result[i].Entries[j].Data = slices.Clone(trees[i].Entries[j].Data)
		}
	}
	return result
}

// FileManifest projects only metadata and exact-byte digests into Build identity.
func FileManifest(trees []FileTree) []FileTree {
	result := slices.Clone(trees)
	for i := range result {
		result[i].Entries = slices.Clone(trees[i].Entries)
		for j := range result[i].Entries {
			result[i].Entries[j].Data = nil
			entry := &result[i].Entries[j]
			entry.Mode = NormalizedFileMode(entry.Mode, entry.Directory)
		}
	}
	return result
}

// FileDestination preserves legacy material naming outside declared directory
// roots; nested bindings name a regular file under the authored input root.
func FileDestination(binding string, trees []FileTree) (string, error) {
	for _, tree := range trees {
		if binding == tree.Path {
			return "", e.New(e.CodeInvalidCatalog, "material %q collides with authored input", binding)
		}
		if !strings.HasPrefix(binding, tree.Path+"/") {
			continue
		}
		if err := ValidateAuthoredDepth(binding); err != nil {
			return "", err
		}
		if len(tree.Entries) == 0 || !tree.Entries[0].Directory {
			return "", e.New(e.CodeInvalidCatalog, "material %q traverses authored file", binding)
		}
		for _, entry := range tree.Entries {
			if binding == entry.Path || strings.HasPrefix(entry.Path, binding+"/") || (!entry.Directory && strings.HasPrefix(binding, entry.Path+"/")) {
				return "", e.New(e.CodeInvalidCatalog, "material %q collides with authored entry %q", binding, entry.Path)
			}
		}
		return "files/" + binding, nil
	}
	return StagingPath(binding)
}

func ValidateFileDestinations(trees []FileTree, bindings []string) error {
	if err := ValidateFileTrees(trees); err != nil {
		return err
	}
	for _, tree := range trees {
		for _, entry := range tree.Entries {
			if err := ValidateAuthoredDepth(entry.Path); err != nil {
				return err
			}
		}
	}
	destinations := make([]string, 0, len(bindings))
	for _, binding := range bindings {
		destination, err := FileDestination(binding, trees)
		if err != nil {
			return err
		}
		destinations = append(destinations, destination)
	}
	slices.Sort(destinations)
	for i, destination := range destinations {
		for _, prior := range destinations[:i] {
			if destination == prior || strings.HasPrefix(destination, prior+"/") {
				return e.New(e.CodeInvalidCatalog, "overlapping material destinations %q and %q", prior, destination)
			}
		}
	}
	return nil
}
