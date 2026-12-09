// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build !linux && !darwin

package main

import (
	"context"
	"io"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func writeObserveOutput(context.Context, io.Writer, []byte) error {
	return e.New(e.CodeEngineCapability, "observe: bounded stdout requires Linux or macOS")
}
