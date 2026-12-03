// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"context"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	authored "github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
)

// Historical fixtures exercise old saved Plan semantics through the replay
// compiler. Public entry points reject newly authored derived declarations.
func compileHistoricalInventory(ctx context.Context, definition authored.Definition, environment authored.Environment, stack *catalog.Stack, version string) (*Plan, error) {
	return compileWithTargetStacks(ctx, definition, environment, stack, nil, version, "", "")
}
