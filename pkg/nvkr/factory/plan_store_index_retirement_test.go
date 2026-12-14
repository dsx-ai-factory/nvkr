// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"bytes"
	"maps"
	"os"
	"path/filepath"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
)

func TestPlanStoreRetiredIndexHasSeparateByteBudget(t *testing.T) {
	files := map[string][]byte{}
	for _, fill := range []byte{'a', 'b'} {
		raw := bytes.Repeat([]byte{fill}, int(maxGeneratedFileBytes))
		files[planStorePath(raw, ".sh")] = raw
	}
	for _, tc := range []struct {
		name      string
		indexSize int64
		extra     bool
		refused   bool
	}{
		{"record limit with small index", 3, false, false},
		{"record and index limits", maxGeneratedFileBytes, false, false},
		{"records above limit", 3, true, true},
		{"index above limit", maxGeneratedFileBytes + 1, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			filename := filepath.Join(root, PlanStoreIndexPath)
			writeGeneratedFixture(t, filename, []byte("{}\n"))
			if err := os.Truncate(filename, tc.indexSize); err != nil {
				t.Fatal(err)
			}
			incoming := maps.Clone(files)
			if tc.extra {
				raw := []byte("c")
				incoming[planStorePath(raw, ".sh")] = raw
			}
			garbage, err := inspectPlanStore(t.Context(), root, &GeneratedBundle{Engine: EngineGitHub, Files: incoming}, true)
			if tc.refused {
				assertFactoryErrorCode(t, err, e.CodePipelineDrift)
			} else {
				if err != nil {
					t.Fatal(err)
				}
				raw, err := os.ReadFile(filename)
				if err != nil {
					t.Fatal(err)
				}
				if len(garbage) != 1 || garbage[0] != (GeneratedMember{Path: PlanStoreIndexPath, SHA256: pipeline.FileDigest(raw), Mode: 0o644}) {
					t.Fatal("retirement lost its exact-byte and mode guard", garbage)
				}
			}
			entries, err := os.ReadDir(filepath.Dir(filename))
			if err != nil || len(entries) != 1 || entries[0].Name() != "index.json" {
				t.Fatal("admission changed the store", err)
			}
			info, err := os.Stat(filename)
			if err != nil || info.Size() != tc.indexSize {
				t.Fatal("admission changed the retired index", err)
			}
		})
	}
}
