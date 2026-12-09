// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build !linux && !darwin

package main

import (
	"bytes"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestObserveOutputUnsupported(t *testing.T) {
	for _, raw := range [][]byte{nil, []byte("private diagnostic")} {
		var out bytes.Buffer
		if err := writeObserveOutput(t.Context(), &out, raw); cliErrorCode(err) != e.CodeEngineCapability || out.Len() != 0 {
			t.Fatalf("unsupported output: %v %q", err, out.String())
		}
	}
}
