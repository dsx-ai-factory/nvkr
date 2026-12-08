// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package packageinspect

import (
	"context"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/cyclonedx"
)

const (
	// MaxDiagnosticBytes bounds tool diagnostics in user-visible errors.
	MaxDiagnosticBytes = 4096
)

func validateContext(ctx context.Context) error {
	if ctx == nil {
		return e.New(e.CodeUsage, "package inspection requires a non-nil context")
	}
	if err := ctx.Err(); err != nil {
		return e.Wrap(e.CodeTimeout, err, "package inspection canceled")
	}
	return nil
}

type boundedScanBuffer = cyclonedx.ScanBuffer
