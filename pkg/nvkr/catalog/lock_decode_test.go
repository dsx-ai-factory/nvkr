// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package catalog

import (
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestDecodePinLockDocument(t *testing.T) {
	for _, tc := range []struct {
		name, raw string
		code      e.Code
	}{
		{"partial", "pins: {}\n", ""},
		{"invalid YAML", "pins: [", e.CodeInvalidCatalog},
		{"duplicate", "pins: {}\npins: {}\n", e.CodeInvalidCatalog},
		{"unknown", "pins: {}\nfuture: true\n", e.CodeInvalidCatalog},
		{"alias", "Pins: {}\n", e.CodeInvalidCatalog},
		{"nested alias", "pins:\n  signer:\n    Tool: {}\n", e.CodeInvalidCatalog},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lock, err := DecodePinLockDocument([]byte(tc.raw))
			if codeOf(err) != tc.code {
				t.Fatalf("decode = %v, want %s", err, tc.code)
			}
			if tc.code != "" {
				if lock != nil {
					t.Fatal("invalid document returned a lock")
				}
				return
			}
			if lock == nil || lock.Pins == nil {
				t.Fatal("partial lock was not decoded")
			}
			if _, err := decodePinLock([]byte(tc.raw), "partial lock"); codeOf(err) != e.CodeInvalidCatalog {
				t.Fatalf("catalog schema admitted a partial lock: %v", err)
			}
		})
	}
}
