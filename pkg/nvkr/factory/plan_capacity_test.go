// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestMaintainedDomainCatalogPlansFitReadBound(t *testing.T) {
	for _, bundle := range []string{"nvkr-dev", "nvkr-run-nvke", "nvkr-run-nvke-nightly"} {
		t.Run(bundle, func(t *testing.T) {
			path := filepath.Join("../../..", ".github", bundle, "plan.json")
			info, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			if info.Size() > MaxPlanBytes {
				t.Fatalf("maintained Plan is %d bytes, limit %d", info.Size(), MaxPlanBytes)
			}
			plan, err := LoadPlanContext(t.Context(), path)
			if err != nil {
				t.Fatal(err)
			}
			raw, err := canonical.Marshal(plan)
			if err != nil {
				t.Fatal(err)
			}
			if int64(len(raw)) > MaxPlanBytes {
				t.Fatalf("joined maintained Plan is %d bytes, limit %d", len(raw), MaxPlanBytes)
			}
		})
	}
}

func TestPlanReadRejectsOversizedDocumentBeforeDecode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "plan.json")
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(path, MaxPlanBytes+1); err != nil {
		t.Fatal(err)
	}
	plan, err := LoadPlanContext(t.Context(), path)
	assertFactoryErrorCode(t, err, e.CodePipelineDrift)
	if plan != nil {
		t.Fatal("oversized Plan admitted")
	}
}

func TestPlanReadSizeBoundary(t *testing.T) {
	if MaxPlanBytes != 16<<20 {
		t.Fatalf("decoded Plan bound = %d, want 16 MiB (ADR-21)", MaxPlanBytes)
	}
	for _, tc := range []struct {
		name  string
		extra int64
	}{
		{"exactly at bound", 0},
		{"one byte over", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan := githubRuntimePlanFixture(t)
			raw, err := canonical.Marshal(plan)
			if err != nil {
				t.Fatal(err)
			}
			plan.GeneratorVersion += strings.Repeat("x", int(MaxPlanBytes+tc.extra)-len(raw))
			raw, err = canonical.Marshal(plan)
			if err != nil {
				t.Fatal(err)
			}
			if int64(len(raw)) != MaxPlanBytes+tc.extra {
				t.Fatalf("fixture is %d bytes, want %d", len(raw), MaxPlanBytes+tc.extra)
			}
			t.Run("tree", func(t *testing.T) {
				planPath := githubLayoutFor(plan).planPath
				files, err := renderPlanTree(t.Context(), plan, planPath)
				if tc.extra != 0 {
					assertFactoryErrorCode(t, err, e.CodePipelineDrift)
					if files != nil {
						t.Fatal("oversized Plan emitted a tree")
					}
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				var root planFields
				if err := decodeTreeJSON(files[planPath], &root); err != nil {
					t.Fatal(err)
				}
				for _, joinCase := range []struct {
					name  string
					extra string
				}{
					{"join at bound", ""},
					{"join one byte over", "x"},
				} {
					t.Run(joinCase.name, func(t *testing.T) {
						root["generatorVersion"] = mustCanonical(t, plan.GeneratorVersion+joinCase.extra)
						files[planPath], err = treeJSON(root)
						if err != nil {
							t.Fatal(err)
						}
						decoded, joined, err := joinPlanTree(t.Context(), planPath, files)
						if joinCase.extra != "" {
							assertFactoryErrorCode(t, err, e.CodePipelineDrift)
							if !strings.Contains(err.Error(), "reconstructed Plan exceeds its size bound") {
								t.Fatalf("want reconstruction size refusal before re-render, got %v", err)
							}
							if decoded != nil || joined != nil {
								t.Fatal("oversized tree returned a Plan")
							}
							return
						}
						if err != nil {
							t.Fatal(err)
						}
						if !bytes.Equal(joined, raw) {
							t.Fatal("tree changed canonical Plan bytes at bound")
						}
					})
				}
			})
			path := filepath.Join(t.TempDir(), "plan.json")
			if err := os.WriteFile(path, raw, 0o600); err != nil {
				t.Fatal(err)
			}
			loaded, err := LoadPlanContext(t.Context(), path)
			if tc.extra != 0 {
				assertFactoryErrorCode(t, err, e.CodePipelineDrift)
				if loaded != nil {
					t.Fatal("oversized Plan admitted")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if loaded == nil || loaded.GeneratorVersion != plan.GeneratorVersion {
				t.Fatal("Plan at bound was not preserved")
			}
		})
	}
}
