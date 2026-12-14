// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build !nvkrbootmock

package factory

import (
	"context"
	"io"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

// Production builds contain no mock disk producer; see local_boot_mock.go.
const localBootMockBuild = false

func applyLocalBootMock(*Plan, *LocalRunOptions, *localRunDeps) {}

func localBootMockBinding(*Plan, string) *delivery.BinaryBootBinding { return nil }

func localMockDiskNode(*Plan, Node) (LifecycleOutputPlan, string) { return LifecycleOutputPlan{}, "" }

func completeLocalMockDisk(context.Context, *Plan, Node, string, *LocalRunResult, io.Writer) error {
	return e.New(e.CodeInternal, "production builds contain no mock disk operation")
}
