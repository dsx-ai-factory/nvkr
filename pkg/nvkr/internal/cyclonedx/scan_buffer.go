// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cyclonedx

import (
	"bytes"
	"fmt"
)

// ScanBuffer bounds scanner reports and diagnostics before decoding.
type ScanBuffer struct{ data bytes.Buffer }

func (buffer *ScanBuffer) Write(raw []byte) (int, error) {
	const maxScannerOutput = 32 << 20
	if len(raw) > maxScannerOutput-buffer.Len() {
		return 0, fmt.Errorf("scanner output exceeds %d bytes", maxScannerOutput)
	}
	return buffer.data.Write(raw)
}

func (buffer *ScanBuffer) Len() int       { return buffer.data.Len() }
func (buffer *ScanBuffer) Bytes() []byte  { return buffer.data.Bytes() }
func (buffer *ScanBuffer) String() string { return buffer.data.String() }
