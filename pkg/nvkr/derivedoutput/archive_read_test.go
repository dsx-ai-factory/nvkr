// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package derivedoutput

import (
	"bytes"
	"errors"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestReadInventoryArchive(t *testing.T) {
	document := []byte("kind: ArtifactInventory\n")
	archive, err := InventoryArchive(t.Context(), document)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		raw  []byte
		code e.Code
	}{
		{"exact", archive, ""},
		{"trailing bytes", append(append([]byte(nil), archive...), 1), e.CodeVerifyFailed},
		{"truncated", archive[:len(archive)-1], e.CodeVerifyFailed},
		{"plain document", document, e.CodeVerifyFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := ReadInventoryArchive(t.Context(), tc.raw)
			if tc.code == "" {
				if err != nil || !bytes.Equal(raw, document) {
					t.Fatalf("read: %q %v", raw, err)
				}
				return
			}
			var coded *e.Error
			if !errors.As(err, &coded) || coded.Code != tc.code {
				t.Fatalf("got %v, want %s", err, tc.code)
			}
		})
	}
}
