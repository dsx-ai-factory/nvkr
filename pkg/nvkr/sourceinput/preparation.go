// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package sourceinput describes and identifies pinned source preparation. These
// values never grant filesystem, acquisition or build authority.
package sourceinput

import (
	"crypto/sha256"
	"fmt"
	"io/fs"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

// Patch contains catalog-authenticated bytes; executable boundaries recheck them.
type Patch struct {
	Name    string `json:"name"`
	SHA256  string `json:"sha256"`
	Content string `json:"content"`
}

// Material selects one gitlink in its immediate parent. Each nested preparation
// is separately pinned and authenticated before its bytes enter the parent.
type Material struct {
	Path        string       `json:"path"`
	Repo        string       `json:"repo"`
	Commit      string       `json:"commit"`
	TreeHash    string       `json:"treeHash"`
	Preparation *Preparation `json:"preparation,omitempty"`
}

// Preparation is applied after exact Git checkout and before source hashing.
// Submodules are sorted by path; patches retain their authored order.
type Preparation struct {
	Submodules []Material `json:"submodules,omitempty"`
	Patches    []Patch    `json:"patches,omitempty"`
}

var objectID = regexp.MustCompile(`^[0-9a-f]{40}$`)

const maxMaterials = 256

// ExactObjectID recognizes an exact lowercase Git commit/tree pin.
func ExactObjectID(value string) bool { return objectID.MatchString(value) }

// ValidateMaterials admits one immediate material set without entering nested
// preparations. Empty sets permit patch-only preparation; inspectors may require
// a nonempty set separately. Validate owns the complete recursive budgets.
func ValidateMaterials(materials []Material) error {
	if len(materials) > maxMaterials {
		return e.New(e.CodeInvalidCatalog, "source material set exceeds its 256-material bound")
	}
	for i, material := range materials {
		if !SafePath(material.Path) || i > 0 && materials[i-1].Path >= material.Path {
			return e.New(e.CodeInvalidCatalog, "submodule paths must be safe, sorted and unique")
		}
		for _, previous := range materials[:i] {
			if strings.HasPrefix(material.Path, previous.Path+"/") {
				return e.New(e.CodeInvalidCatalog, "nested submodule belongs to its immediate parent")
			}
		}
		if !ExactObjectID(material.Commit) || !ExactObjectID(material.TreeHash) {
			return e.New(e.CodeUnpinnedSource, "submodule %q needs exact commit/tree pins", material.Path)
		}
		if !SafeRepository(material.Repo) {
			return e.New(e.CodeEngineCapability, "submodule %q requires a credential-free explicit HTTPS repository", material.Path)
		}
	}
	return nil
}

// SafePath excludes Git metadata and parent/absolute paths on every admitted host.
func SafePath(name string) bool {
	if name == "." || !fs.ValidPath(name) || strings.ContainsAny(name, "\\\x00\r\n\t") {
		return false
	}
	for _, part := range strings.Split(name, "/") {
		if strings.EqualFold(part, ".git") || strings.EqualFold(part, ".gitmodules") {
			return false
		}
	}
	return true
}

// Validate admits a complete bounded preparation before any source work.
func Validate(preparation *Preparation) error {
	remaining := maxMaterials
	return validate(preparation, 0, &remaining)
}

func validate(preparation *Preparation, depth int, remaining *int) error {
	if depth > 8 {
		return e.New(e.CodeInvalidCatalog, "source preparation exceeds its depth bound")
	}
	if preparation == nil {
		return nil
	}
	if len(preparation.Submodules)+len(preparation.Patches) == 0 || len(preparation.Patches) > 64 {
		return e.New(e.CodeInvalidCatalog, "source preparation is empty or exceeds its depth/patch bound")
	}
	seen := map[string]bool{}
	for _, patch := range preparation.Patches {
		if !SafePath(patch.Name) || seen[patch.Name] || !utf8.ValidString(patch.Content) || len(patch.Content) > 8<<20 {
			return e.New(e.CodeInvalidCatalog, "source patch has an unsafe/duplicate name or invalid/bounded content")
		}
		seen[patch.Name] = true
		if !canonical.IsDigest(patch.SHA256) || fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(patch.Content))) != patch.SHA256 {
			return e.New(e.CodeUnpinnedSource, "source patch %q bytes do not match its digest", patch.Name)
		}
	}
	if err := ValidateMaterials(preparation.Submodules); err != nil {
		return err
	}
	for _, material := range preparation.Submodules {
		*remaining--
		if *remaining < 0 {
			return e.New(e.CodeInvalidCatalog, "source preparation exceeds its 256-material bound")
		}
		if err := validate(material.Preparation, depth+1, remaining); err != nil {
			return err
		}
	}
	return nil
}

// SafeRepository admits explicit credential-free HTTPS transport descriptions.
// Empty query and fragment delimiters are excluded along with their values.
func SafeRepository(repository string) bool {
	uri, err := url.Parse(repository)
	return err == nil && utf8.ValidString(repository) && uri.Scheme == "https" && uri.Host != "" &&
		uri.Path != "" && uri.Path != "/" && uri.User == nil && uri.Opaque == "" &&
		!strings.ContainsAny(repository, "?#\x00\r\n\t ")
}

// Clone detaches the complete bounded description from its caller.
func Clone(preparation *Preparation) *Preparation {
	return clone(preparation, make(map[*Preparation]*Preparation))
}

func clone(preparation *Preparation, seen map[*Preparation]*Preparation) *Preparation {
	if preparation == nil {
		return nil
	}
	if copied, exists := seen[preparation]; exists {
		return copied
	}
	copy := &Preparation{Patches: slices.Clone(preparation.Patches), Submodules: slices.Clone(preparation.Submodules)}
	seen[preparation] = copy
	for i := range copy.Submodules {
		copy.Submodules[i].Preparation = clone(copy.Submodules[i].Preparation, seen)
	}
	return copy
}

type logicalMaterial struct {
	Path        string              `json:"path"`
	Commit      string              `json:"commit"`
	TreeHash    string              `json:"treeHash"`
	Preparation *logicalPreparation `json:"preparation,omitempty"`
}
type logicalPreparation struct {
	Submodules []logicalMaterial `json:"submodules,omitempty"`
	Patches    []Patch           `json:"patches,omitempty"`
}

func logical(preparation *Preparation) *logicalPreparation {
	if preparation == nil {
		return nil
	}
	result := &logicalPreparation{Patches: preparation.Patches}
	for _, material := range preparation.Submodules {
		result.Submodules = append(result.Submodules, logicalMaterial{material.Path, material.Commit, material.TreeHash, logical(material.Preparation)})
	}
	return result
}

// Digest excludes repository transport while retaining paths, exact child pins
// and ordered patch bytes. Nil preserves existing unprepared source identities.
func Digest(preparation *Preparation) (string, error) {
	if err := Validate(preparation); err != nil {
		return "", err
	}
	if preparation == nil {
		return "", nil
	}
	return canonical.Digest(canonical.KindSourceInput, struct {
		Schema      string              `json:"schema"`
		Preparation *logicalPreparation `json:"preparation"`
	}{"nvkr.dev/source-preparation/v1", logical(preparation)})
}
