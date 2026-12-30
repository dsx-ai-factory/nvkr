// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"io"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func writeObserveOutput(ctx context.Context, writer io.Writer, raw []byte) error {
	if ctx.Err() != nil {
		return e.New(e.CodeTimeout, "observe: output interrupted")
	}
	n, err := writer.Write(raw)
	if ctx.Err() != nil {
		return e.New(e.CodeTimeout, "observe: output interrupted")
	}
	if err != nil || n != len(raw) {
		return e.New(e.CodeUnavailable, "observe: writing diagnostic output failed")
	}
	return nil
}
