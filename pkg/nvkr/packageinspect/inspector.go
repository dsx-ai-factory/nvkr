// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package packageinspect

import (
	"bytes"
	"context"
	"fmt"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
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

type boundedScanBuffer struct{ data bytes.Buffer }

func (buffer *boundedScanBuffer) Write(raw []byte) (int, error) {
	const maxScannerOutput = 32 << 20
	if buffer.Len()+len(raw) > maxScannerOutput {
		return 0, fmt.Errorf("scanner output exceeds %d bytes", maxScannerOutput)
	}
	return buffer.data.Write(raw)
}

func (buffer *boundedScanBuffer) Len() int { return buffer.data.Len() }

func (buffer *boundedScanBuffer) Bytes() []byte { return buffer.data.Bytes() }

func (buffer *boundedScanBuffer) String() string { return buffer.data.String() }
