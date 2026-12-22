// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package catalog

import (
	"testing"

	"github.com/dsx-ai-factory/nvkr/internal/testutil"
)

// These declaration tests need the exact shipped pins (including the overlay
// predecessor digest). Resolve them as offline inspection does. The extended
// suite also rederives the chart versions from the pinned upstream tree.
func recordedTestCatalog(t *testing.T, directory string) *Catalog {
	t.Helper()
	ctx := t.Context()
	provider, err := BindContext(ctx, Dir(directory))
	if err != nil {
		t.Fatal(err)
	}
	if testutil.Extended() {
		cat, err := load(ctx, provider)
		if err != nil {
			t.Fatal(err)
		}
		return cat
	}
	reg, err := readRegistry(provider)
	if err != nil {
		t.Fatal(err)
	}
	lock, err := readLock(provider)
	if err != nil {
		t.Fatal(err)
	}
	if err := validateLockAgainstRegistry(reg, lock, true); err != nil {
		t.Fatal(err)
	}
	cat, err := resolveRecordedCatalog(ctx, provider, reg, lock)
	if err != nil {
		t.Fatal(err)
	}
	return cat
}
