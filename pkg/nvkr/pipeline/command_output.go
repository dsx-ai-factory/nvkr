// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

import (
	"bytes"
	"strconv"
	"strings"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func commandDiagnostic(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	const maxBytes = 4096
	truncated := len(raw) > maxBytes
	if truncated {
		raw = raw[:maxBytes]
	}
	return strconv.Quote(strings.TrimSpace(string(raw))) + " (truncated=" + strconv.FormatBool(truncated) + ")"
}

// Do not embed bytes.Buffer: promoted ReadFrom and WriteString would let
// io.Copy and io.WriteString bypass the bounded Write operation below.
type boundedCommandOutput struct {
	data  bytes.Buffer
	limit int
}

func (buffer *boundedCommandOutput) Len() int       { return buffer.data.Len() }
func (buffer *boundedCommandOutput) Bytes() []byte  { return buffer.data.Bytes() }
func (buffer *boundedCommandOutput) String() string { return buffer.data.String() }
func (buffer *boundedCommandOutput) Reset()         { buffer.data.Reset() }

func (buffer *boundedCommandOutput) Write(raw []byte) (int, error) {
	limit := buffer.limit
	if limit == 0 {
		limit = 8 << 20
	}
	if len(raw) > limit-buffer.Len() {
		return 0, e.New(e.CodeEnvelopeDecode, "command output exceeds its bound")
	}
	return buffer.data.Write(raw)
}
