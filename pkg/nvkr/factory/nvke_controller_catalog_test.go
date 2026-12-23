// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"testing"

	"github.com/dsx-ai-factory/nvkr/internal/testutil/nvkefixture"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
)

func controllerCatalogFixture(t *testing.T) (*catalog.Catalog, string) {
	t.Helper()
	cat := nvkefixture.Catalog(t)
	pin, err := cat.SourcePin("nvke")
	if err != nil {
		t.Fatal(err)
	}
	return cat, pin.Commit
}
