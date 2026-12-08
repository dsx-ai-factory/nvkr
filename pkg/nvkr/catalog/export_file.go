// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package catalog

import (
	"context"
	"crypto/sha256"
	"fmt"
	"maps"
	"sort"
	"strings"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

// Validate checks the export file lock shape and byte identity fields.
func (pin ExportFilePin) Validate() error { return validateExportFilePin("export", pin) }

func validateExportFilePin(name string, pin ExportFilePin) error {
	if strings.TrimSpace(name) == "" || strings.TrimSpace(name) != name || pin.Type != "export-file/v1" || strings.TrimSpace(pin.Source) == "" || strings.TrimSpace(pin.Source) != pin.Source {
		return e.New(e.CodeInvalidCatalog, "export file %q requires its exact type and a source", name)
	}
	if !fullSHA.MatchString(pin.Commit) {
		return e.New(e.CodeUnpinnedSource, "export file %q requires a full 40-hex commit", name)
	}
	if err := validatePinSetFilePath(pin.Path); err != nil {
		return err
	}
	if !canonical.IsDigest(pin.SHA256) {
		return e.New(e.CodeUnpinnedSource, "export file %q requires sha256:<64-hex>", name)
	}
	return nil
}

func sortedExportFileNames(pins map[string]ExportFilePin) []string {
	names := make([]string, 0, len(pins))
	for name := range pins {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func sortedExportFileDeclarationNames(declarations map[string]ExportFileDeclaration) []string {
	names := make([]string, 0, len(declarations))
	for name := range declarations {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func cloneExportFiles(pins map[string]ExportFilePin) map[string]ExportFilePin {
	if len(pins) == 0 {
		return nil
	}
	return maps.Clone(pins)
}

// ExportFile resolves only the selected catalog's own lock and source keys.
func (cat *Catalog) ExportFile(name string) (ExportFilePin, Source, error) {
	if cat == nil {
		return ExportFilePin{}, Source{}, e.New(e.CodeInvalidCatalog, "export file requires a catalog")
	}
	pin, ok := cat.exportFiles[name]
	if !ok {
		return ExportFilePin{}, Source{}, e.New(e.CodeInvalidCatalog, "export file %q is missing from the root catalog lock", name)
	}
	if err := validateExportFilePin(name, pin); err != nil {
		return ExportFilePin{}, Source{}, err
	}
	src, ok := cat.Sources[pin.Source]
	if !ok || strings.TrimSpace(src.Repo) == "" {
		return ExportFilePin{}, Source{}, e.New(e.CodeInvalidCatalog, "export file %q has no declared repository", name)
	}
	return pin, src, nil
}

// FetchExportFile reads one bounded regular blob and authenticates its exact bytes.
func FetchExportFile(ctx context.Context, src Source, pin ExportFilePin) ([]byte, error) {
	return fetchExportFile(ctx, src, pin, readExportFile)
}

func fetchExportFile(ctx context.Context, src Source, pin ExportFilePin, read func(context.Context, Source, ExportFilePin) ([]byte, error)) ([]byte, error) {
	if err := pinContextError(ctx); err != nil {
		return nil, err
	}
	if err := validateExportFilePin("export", pin); err != nil {
		return nil, err
	}
	if err := checkSourceRepoScheme("export", src.Repo); err != nil {
		return nil, err
	}
	data, err := read(ctx, src, pin)
	if err != nil {
		return nil, err
	}
	if fmt.Sprintf("sha256:%x", sha256.Sum256(data)) != pin.SHA256 {
		return nil, e.New(e.CodeFetchFailed, "export file %q bytes differ from its pinned SHA-256", pin.Path)
	}
	return data, nil
}

func readExportFile(ctx context.Context, src Source, pin ExportFilePin) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, pinTreeTimeout)
	defer cancel()
	// Export acquisition needs only repository identity, never build toolchains.
	revision, err := ResolveCommitPin(ctx, Source{Repo: src.Repo}, pin.Commit)
	if err != nil {
		return nil, err
	}
	tree, err := openPinnedTree(ctx, Source{Repo: src.Repo}, revision)
	if err != nil {
		return nil, err
	}
	data, readErr := tree.ReadFile(ctx, pin.Path)
	closeErr := tree.Close()
	if readErr != nil {
		return nil, readErr
	}
	if closeErr != nil {
		return nil, closeErr
	}
	return data, nil
}
