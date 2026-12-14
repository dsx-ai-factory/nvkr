// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package material

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestAuthoredFileBoundsAndDestinations(t *testing.T) {
	for _, tc := range []struct {
		name     string
		trees    func() []FileTree
		bindings []string
		code     e.Code
	}{
		{name: "nested destination", bindings: []string{"recipes/artifacts/inventory.yaml"}},
		{name: "overlapping materials", bindings: []string{"recipes/a", "recipes/a/b"}, code: e.CodeInvalidCatalog},
		{name: "traversal", bindings: []string{"recipes/../outside"}, code: e.CodeInvalidCatalog},
		{name: "nested destination depth", bindings: []string{"recipes/" + strings.Repeat("nested/", 16) + "inventory.yaml"}, code: e.CodeInvalidCatalog},
		{name: "root collision", bindings: []string{"recipes"}, code: e.CodeInvalidCatalog},
		{name: "count overflow", trees: func() []FileTree {
			entries := []FileEntry{{Path: "recipes", Directory: true, Mode: 0755}}
			for i := 0; i < MaxAuthoredEntries; i++ {
				entries = append(entries, FileEntry{Path: fmt.Sprintf("recipes/%04d", i), Directory: true, Mode: 0755})
			}
			return []FileTree{{Path: "recipes", Entries: entries}}
		}, code: e.CodeInvalidCatalog},
		{name: "aggregate bytes", trees: func() []FileTree {
			data := make([]byte, MaxAuthoredFileBytes)
			digest := fmt.Sprintf("sha256:%x", sha256.Sum256(data))
			entries := []FileEntry{{Path: "recipes", Directory: true, Mode: 0755}}
			for i := 0; i < 9; i++ {
				entries = append(entries, FileEntry{Path: fmt.Sprintf("recipes/%d", i), Mode: 0644, Data: data, Size: int64(len(data)), Digest: digest})
			}
			return []FileTree{{Path: "recipes", Entries: entries}}
		}, code: e.CodeInvalidCatalog},
		{name: "special permissions", trees: func() []FileTree {
			return []FileTree{{Path: "recipes", Entries: []FileEntry{{Path: "recipes", Directory: true, Mode: 04755}}}}
		}, code: e.CodeInvalidCatalog},
	} {
		t.Run(tc.name, func(t *testing.T) {
			trees := []FileTree{{Path: "recipes", Entries: []FileEntry{{Path: "recipes", Directory: true, Mode: 0755}}}}
			if tc.trees != nil {
				trees = tc.trees()
			}
			err := ValidateFileDestinations(trees, tc.bindings)
			var coded *e.Error
			var code e.Code
			if errors.As(err, &coded) {
				code = coded.Code
			} else if err != nil {
				t.Fatalf("uncoded: %v", err)
			}
			if code != tc.code {
				t.Fatalf("code %s want %s: %v", code, tc.code, err)
			}
		})
	}
}
