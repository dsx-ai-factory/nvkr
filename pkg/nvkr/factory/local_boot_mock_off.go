// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build !nvkrbootmock

package factory

import "github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"

// Production builds contain no mock disk producer; see local_boot_mock.go.
const localBootMockBuild = false

func applyLocalBootMock(*Plan, *LocalRunOptions, *localRunDeps) {}

func localBootMockBinding(*Plan, string) *delivery.BinaryBootBinding { return nil }
