// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package catalog

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestPreparationRefusesSourceAcquisitionBeforeEffects(t *testing.T) {
	const repository = "https://source.example.invalid/project"
	commit := strings.Repeat("a", 40)
	for _, tc := range []struct {
		name string
		run  func(context.Context) error
	}{
		{"pinned tree", func(ctx context.Context) error {
			_, err := openPinnedTree(ctx, Source{Repo: repository}, Pin{Commit: commit, TreeHash: commit, SourceDateEpoch: 1})
			return err
		}},
		{"exact revision", func(ctx context.Context) error {
			_, err := ResolveSourceRevision(ctx, repository, commit)
			return err
		}},
		{"source freeze", func(ctx context.Context) error {
			_, err := FreezeSourceHead(ctx, repository, "refs/heads/main")
			return err
		}},
		{"ref membership", func(ctx context.Context) error {
			_, err := ResolveSourceRevisionAtRef(ctx, repository, "refs/heads/main", commit)
			return err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			// An attempted MkdirTemp would fail with a different code. A Git
			// invocation is also observable even if a later cleanup hides it.
			t.Setenv("TMPDIR", filepath.Join(root, "absent"))
			t.Setenv("PATH", root)
			marker := filepath.Join(root, "git-called")
			t.Setenv("NVKR_TEST_GIT_MARKER", marker)
			if err := os.WriteFile(filepath.Join(root, "git"), []byte("#!/bin/sh\n: > \"$NVKR_TEST_GIT_MARKER\"\nexit 99\n"), 0o700); err != nil {
				t.Fatal(err)
			}
			err := tc.run(WithoutSourceAcquisition(t.Context()))
			assertCatalogContractCode(t, err, e.CodeEngineCapability)
			if !strings.Contains(err.Error(), "dry-run preparation") {
				t.Fatalf("missing refusal reason: %v", err)
			}
			if _, err := os.Stat(marker); !os.IsNotExist(err) {
				t.Fatalf("preparation invoked Git: %v", err)
			}
		})
	}
}

func TestPreparationPreservesLiveSourceAuthentication(t *testing.T) {
	fixture := newPinSetIntegrationFixture(t, "")
	fixture.pin(t, "1.0.0")
	_, err := LoadContext(WithoutSourceAcquisition(t.Context()), Dir(fixture.dir))
	assertCatalogContractCode(t, err, e.CodeEngineCapability)
	if _, err := LoadContext(t.Context(), Dir(fixture.dir)); err != nil {
		t.Fatalf("live source authentication changed: %v", err)
	}
}
