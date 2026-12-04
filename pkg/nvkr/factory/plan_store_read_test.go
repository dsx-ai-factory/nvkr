// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestReadPlanStoreIndexMaintained(t *testing.T) {
	const root = "../../.."
	want, err := os.ReadFile(filepath.Join(root, PlanStoreIndexPath))
	if err != nil {
		t.Fatal(err)
	}
	got, err := ReadPlanStoreIndex(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatal("on-demand navigation differs from the committed index")
	}
}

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
		{name: "missing stored index", ctx: t.Context(), change: func(t *testing.T, root string) {
			if err := os.Rename(filepath.Join(root, PlanStoreIndexPath), filepath.Join(root, "saved-index.json")); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "damaged stored index", ctx: t.Context(), change: func(t *testing.T, root string) {
			writeGeneratedFixture(t, filepath.Join(root, PlanStoreIndexPath), []byte("broken"))
		}},
		{name: "damaged workflow", ctx: t.Context(), code: e.CodePipelineDrift, change: func(t *testing.T, root string) {
			writeGeneratedFixture(t, filepath.Join(root, bundles[0].WorkflowPath), []byte("broken"))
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
			want, err := os.ReadFile(filepath.Join(root, PlanStoreIndexPath))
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
				t.Fatalf("navigation differs from generated index: %v", err)
			}
			if !reflect.DeepEqual(before, githubRuntimeTree(t, root)) {
				t.Fatal("inspection mutated the repository")
			}
		})
	}
}
