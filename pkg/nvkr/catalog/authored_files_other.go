// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build !linux && !darwin

package catalog

import (
	"context"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/material"
)

func readAuthoredTree(context.Context, string, string) (material.FileTree, error) {
	return material.FileTree{}, e.New(e.CodeEngineCapability, "authored capture requires bounded no-follow filesystem support")
}
