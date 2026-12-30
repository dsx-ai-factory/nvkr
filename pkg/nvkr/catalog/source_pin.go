// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package catalog

import (
	"sort"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

// SourcePin returns the validated pin from the same registry-and-lock snapshot
// that produced the Catalog. It never reloads the lock or accepts an unvalidated
// caller-provided PinLock.
func (c *Catalog) SourcePin(name string) (Pin, error) {
	if c == nil {
		return Pin{}, e.New(e.CodeInvalidCatalog, "catalog is nil")
	}
	if _, ok := c.Sources[name]; !ok {
		return Pin{}, e.New(e.CodeInvalidCatalog, "catalog source %q does not exist", name)
	}
	pin, ok := c.sourcePins[name]
	if !ok {
		return Pin{}, e.New(e.CodeUnpinnedSource, "catalog source %q has no validated lock pin", name)
	}
	return clonePin(pin), nil
}

// SourceComponents lists source-built fetch consumers that declare this source
// in the base registry. Prebuilt components do not consume a source fetch.
// It does not infer bindings from equal revisions, or authorize an overlay's
// replacement bytes. Consumers must check those bytes against the selected pin.
//
// Deprecated: for source identity checks, use SourcePin's exact commit and tree.
// SourcePin does not replace the descriptive membership projection. This query
// retains its behavior for at least two minor releases after deprecation ships,
// following ADR-17's compatibility window.
func (c *Catalog) SourceComponents(name string) ([]string, error) {
	if _, err := c.SourcePin(name); err != nil {
		return nil, err
	}
	if c.sourceNames == nil {
		return nil, e.New(e.CodeInvalidCatalog, "catalog has no loaded source declarations")
	}
	names := []string{}
	for component, source := range c.sourceNames {
		if source == name {
			names = append(names, component)
		}
	}
	sort.Strings(names)
	return names, nil
}
