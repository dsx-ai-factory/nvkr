// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestReadPlanStoreIndex(t *testing.T) {
	_, bundles := sharedPlanStoreFixtures(t)
	var record string
	for _, name := range sortedKeys(bundles[0].Files) {
		if isPlanStoreRecord(name) {
			record = name
			break
		}
	}
	if record == "" {
		t.Fatal("fixture has no shared record")
	}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	for _, tc := range []struct {
		name   string
		change func(*testing.T, string)
		ctx    context.Context
		code   e.Code
	}{
		{name: "shared owners", ctx: t.Context()},
		{name: "damaged stored index", ctx: t.Context(), change: func(t *testing.T, root string) {
			writeGeneratedFixture(t, filepath.Join(root, PlanStoreIndexPath), []byte("broken"))
		}},
		{name: "damaged workflow", ctx: t.Context(), code: e.CodePipelineDrift, change: func(t *testing.T, root string) {
			writeGeneratedFixture(t, filepath.Join(root, bundles[0].WorkflowPath), []byte("broken"))
		}},
		{name: "legacy workflow comment changes exact bytes", ctx: t.Context(), code: e.CodePipelineDrift, change: func(t *testing.T, root string) {
			writeGeneratedFixture(t, filepath.Join(root, bundles[0].ManifestPath), legacyManifestFixture(t, bundles[0]))
			raw := append(bytes.Clone(bundles[0].Files[bundles[0].WorkflowPath]), []byte("\n# harmless comment\n")...)
			writeGeneratedFixture(t, filepath.Join(root, bundles[0].WorkflowPath), raw)
		}},
		{name: "path-owned workflow comment requires regeneration", ctx: t.Context(), change: func(t *testing.T, root string) {
			raw := append(bytes.Clone(bundles[0].Files[bundles[0].WorkflowPath]), []byte("\n# harmless comment\n")...)
			writeGeneratedFixture(t, filepath.Join(root, bundles[0].WorkflowPath), raw)
			assertFactoryErrorCode(t, CheckGeneratedBundle(t.Context(), root, bundles[0]), e.CodePipelineDrift)
		}},
		{name: "damaged plan", ctx: t.Context(), code: e.CodePipelineDrift, change: func(t *testing.T, root string) {
			writeGeneratedFixture(t, filepath.Join(root, bundles[0].PlanPath), []byte("broken"))
		}},
		{name: "missing plan", ctx: t.Context(), code: e.CodePipelineDrift, change: func(t *testing.T, root string) {
			if err := os.Rename(filepath.Join(root, bundles[0].PlanPath), filepath.Join(root, "saved-plan.json")); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "damaged shared record", ctx: t.Context(), code: e.CodePipelineDrift, change: func(t *testing.T, root string) {
			writeGeneratedFixture(t, filepath.Join(root, record), []byte("broken"))
		}},
		{name: "symlink shared record", ctx: t.Context(), code: e.CodePipelineDrift, change: func(t *testing.T, root string) {
			original := filepath.Join(root, record)
			saved := filepath.Join(root, "saved-record.json")
			if err := os.Rename(original, saved); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(saved, original); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "canceled", ctx: canceled, code: e.CodeTimeout},
		{name: "nil context", code: e.CodeUsage},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			if err := WriteGeneratedBundles(t.Context(), root, bundles); err != nil {
				t.Fatal(err)
			}
			want, err := ReadPlanStoreIndex(t.Context(), root)
			if err != nil {
				t.Fatal(err)
			}
			if tc.change != nil {
				tc.change(t, root)
			}
			before := githubRuntimeTree(t, root)
			got, err := ReadPlanStoreIndex(tc.ctx, root)
			if tc.code != "" {
				assertFactoryErrorCode(t, err, tc.code)
				if len(got) != 0 {
					t.Fatal("refusal returned partial navigation")
				}
			} else if err != nil || !bytes.Equal(got, want) {
				t.Fatalf("navigation changed after inspection-only mutation: %v", err)
			}
			if !reflect.DeepEqual(before, githubRuntimeTree(t, root)) {
				t.Fatal("inspection mutated the repository")
			}
		})
	}
}

func TestReadPlanStoreIndexPresentManifestWithoutSharedMembers(t *testing.T) {
	_, bundles := sharedPlanStoreFixtures(t)
	for _, mode := range []string{"retained plan", "missing plan", "empty members"} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			bundle := bundles[0]
			if err := WriteGeneratedBundle(t.Context(), root, bundle); err != nil {
				t.Fatal(err)
			}
			var manifest pathManifest
			if err := decodeTreeJSON(pathManifestFixture(t, bundle), &manifest); err != nil {
				t.Fatal(err)
			}
			manifest.Members = slices.DeleteFunc(manifest.Members, func(member pathManifestMember) bool {
				return isPlanStorePath(member.Path)
			})
			if mode == "empty members" {
				manifest.Members = nil
			}
			encoded, err := treeJSON(manifest)
			if err != nil {
				t.Fatal(err)
			}
			writeGeneratedFixture(t, filepath.Join(root, bundle.ManifestPath), encoded)
			if mode == "missing plan" {
				if err := os.Rename(filepath.Join(root, bundle.PlanPath), filepath.Join(root, "saved-plan.json")); err != nil {
					t.Fatal(err)
				}
			}
			before := githubRuntimeTree(t, root)
			raw, err := ReadPlanStoreIndex(t.Context(), root)
			assertFactoryErrorCode(t, err, e.CodePipelineDrift)
			if len(raw) != 0 || !reflect.DeepEqual(before, githubRuntimeTree(t, root)) {
				t.Fatal("damaged present manifest produced output or changed files")
			}
		})
	}
}

func TestReadPlanStoreIndexEmptyDirectory(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".github"), 0o755); err != nil {
		t.Fatal(err)
	}
	raw, err := ReadPlanStoreIndex(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	var index planStoreIndexDocument
	if err := decodeTreeJSON(raw, &index); err != nil || index.Objects == nil || index.Jobs == nil || len(index.Objects) != 0 || len(index.Jobs) != 0 {
		t.Fatal("existing empty directory must produce an empty index", err)
	}
}

func TestReadPlanStoreIndexOmitsAbsentManifest(t *testing.T) {
	_, bundles := sharedPlanStoreFixtures(t)
	root := t.TempDir()
	if err := WriteGeneratedBundles(t.Context(), root, bundles); err != nil {
		t.Fatal(err)
	}
	raw, err := ReadPlanStoreIndex(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	var before planStoreIndexDocument
	if err := decodeTreeJSON(raw, &before); err != nil {
		t.Fatal(err)
	}
	omitted := filepath.Base(filepath.Dir(bundles[0].ManifestPath))
	survivor := filepath.Base(filepath.Dir(bundles[1].ManifestPath))
	if err := os.Rename(filepath.Join(root, bundles[0].ManifestPath), filepath.Join(root, "saved-manifest.json")); err != nil {
		t.Fatal(err)
	}
	files := githubRuntimeTree(t, root)
	raw, err = ReadPlanStoreIndex(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	var after planStoreIndexDocument
	if err := decodeTreeJSON(raw, &after); err != nil || len(after.Jobs) == 0 || len(after.Objects) == 0 {
		t.Fatal("surviving bundle lost navigation", err)
	}
	shared := false
	for name, variants := range before.Objects {
		for _, variant := range variants {
			if !slices.Contains(variant.Bundles, omitted) || !slices.Contains(variant.Bundles, survivor) {
				continue
			}
			found := false
			for _, remaining := range after.Objects[name] {
				if remaining.File == variant.File && slices.Equal(remaining.Bundles, []string{survivor}) {
					found, shared = true, true
				}
			}
			if !found {
				t.Fatalf("shared record lost surviving owner: %s", variant.File)
			}
		}
	}
	for _, variants := range after.Objects {
		for _, variant := range variants {
			if !slices.Equal(variant.Bundles, []string{survivor}) {
				t.Fatal("omitted bundle retained object ownership")
			}
		}
	}
	for _, variants := range after.Jobs {
		for _, variant := range variants {
			for _, workflow := range variant.Workflows {
				if workflow.Bundle != survivor {
					t.Fatal("omitted bundle retained job navigation")
				}
			}
		}
	}
	if !shared || !reflect.DeepEqual(files, githubRuntimeTree(t, root)) {
		t.Fatal("fixture lacks shared ownership or inspection changed files")
	}
	onlySurvivor := t.TempDir()
	if err := WriteGeneratedBundle(t.Context(), onlySurvivor, bundles[1]); err != nil {
		t.Fatal(err)
	}
	want, err := ReadPlanStoreIndex(t.Context(), onlySurvivor)
	if err != nil || !bytes.Equal(raw, want) {
		t.Fatal("omission changed the surviving bundle's complete index", err)
	}
}

func TestReadPlanStoreIndexBundleDirectorySafety(t *testing.T) {
	for _, tc := range []struct {
		name    string
		symlink bool
	}{
		{"empty real bundle", false},
		{"dangling bundle link", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			if err := os.Mkdir(filepath.Join(root, ".github"), 0o755); err != nil {
				t.Fatal(err)
			}
			bundle := filepath.Join(root, ".github/nvkr-dev")
			var err error
			if tc.symlink {
				err = os.Symlink(filepath.Join(root, "absent"), bundle)
			} else {
				err = os.Mkdir(bundle, 0o755)
			}
			if err != nil {
				t.Fatal(err)
			}
			raw, err := ReadPlanStoreIndex(t.Context(), root)
			if tc.symlink {
				assertFactoryErrorCode(t, err, e.CodePipelineDrift)
				if len(raw) != 0 {
					t.Fatal("unsafe bundle directory returned navigation")
				}
			} else if err != nil {
				t.Fatal("empty real bundle directory must be omitted", err)
			}
		})
	}
}
