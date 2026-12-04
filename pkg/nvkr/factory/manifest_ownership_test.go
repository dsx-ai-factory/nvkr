// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
)

func TestPathManifestProviderOwnership(t *testing.T) {
	for _, tc := range []struct {
		engine, workflow, manifest, plan string
	}{
		{EngineGitHub, GitHubWorkflowPath, GeneratedManifestPath, ".github/nvkr-run/plan.json"},
		{EngineTekton, tektonResourcePath, tektonManifestPath, tektonPlanPath},
		{EngineGitLab, GitLabWorkflowPath, GitLabManifestPath, GitLabPlanPath},
	} {
		t.Run(tc.engine, func(t *testing.T) {
			root := t.TempDir()
			bundle := &GeneratedBundle{Engine: tc.engine, WorkflowPath: tc.workflow, ManifestPath: tc.manifest, PlanPath: tc.plan,
				Files:          map[string][]byte{tc.workflow: []byte("{}"), tc.plan: []byte("{}")},
				WorkflowDigest: pipeline.FileDigest([]byte("{}")), PlanDigest: pipeline.FileDigest([]byte("fixture"))}
			legacy, raw, err := ManifestFor(bundle)
			if err != nil || legacy.SchemaVersion != generatedManifestSchema {
				t.Fatal("provider writer changed schema", err)
			}
			for _, member := range legacy.Members {
				if member.SHA256 != pipeline.FileDigest(bundle.Files[member.Path]) {
					t.Fatal("provider writer omitted a member hash")
				}
			}
			for _, manifest := range [][]byte{raw, pathManifestFixture(t, bundle)} {
				writeGeneratedFixture(t, filepath.Join(root, tc.manifest), manifest)
				members, err := priorGeneratedMembers(t.Context(), root, bundle)
				if err != nil || len(members) != 2 {
					t.Fatal("provider cannot read prior ownership", err)
				}
			}
			bundle.Files["../outside"] = []byte("{}")
			writeGeneratedFixture(t, filepath.Join(root, tc.manifest), pathManifestFixture(t, bundle))
			_, err = priorGeneratedMembers(t.Context(), root, bundle)
			assertFactoryErrorCode(t, err, e.CodePipelineDrift)
		})
	}
}

func TestPathManifestSharedOwnership(t *testing.T) {
	plans, bundles := sharedPlanStoreFixtures(t)
	fresh := make([]*GeneratedBundle, len(plans))
	for i, plan := range plans {
		var err error
		fresh[i], err = RenderGitHub(t.Context(), freshGitHubRuntimePins(t, plan))
		if err != nil {
			t.Fatal(err)
		}
	}
	shared := ""
	for name, raw := range bundles[0].Files {
		if isPlanStoreRecord(name) && !strings.Contains(name, "@") && bundles[1].Files[name] != nil &&
			fresh[0].Files[name] != nil && !bytes.Equal(raw, fresh[0].Files[name]) {
			shared = name
			break
		}
	}
	if shared == "" {
		t.Fatal("fixture did not change a shared stable record")
	}
	for _, tc := range []struct {
		name       string
		legacyPeer bool
		damage     string
		selected   []*GeneratedBundle
		refuse     bool
	}{
		{"unchanged", false, "", bundles[:1], false},
		{"changed shared record", false, "", fresh[:1], true},
		{"legacy peer", true, "", fresh[:1], true},
		{"all owners", false, "", fresh, false},
		{"modified disk bytes", false, "modified", bundles[:1], true},
		{"missing disk bytes", false, "missing", bundles[:1], true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			if err := WriteGeneratedBundles(t.Context(), root, bundles); err != nil {
				t.Fatal(err)
			}
			for i, bundle := range bundles {
				writePathBundleFixture(t, root, bundle)
				if tc.legacyPeer && i == 1 {
					_, raw, err := ManifestFor(bundle)
					if err != nil {
						t.Fatal(err)
					}
					writeGeneratedFixture(t, filepath.Join(root, bundle.ManifestPath), raw)
				}
			}
			switch tc.damage {
			case "modified":
				writeGeneratedFixture(t, filepath.Join(root, shared), append(bytes.Clone(bundles[0].Files[shared]), '\n'))
			case "missing":
				if err := os.Rename(filepath.Join(root, shared), filepath.Join(root, "saved-record")); err != nil {
					t.Fatal(err)
				}
			}
			before := mustCanonical(t, githubRuntimeTree(t, root))
			err := WriteGeneratedBundles(t.Context(), root, tc.selected)
			if tc.refuse {
				assertFactoryErrorCode(t, err, e.CodePipelineDrift)
				if !bytes.Equal(before, mustCanonical(t, githubRuntimeTree(t, root))) {
					t.Fatal("refused shared write changed payloads")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			for _, bundle := range tc.selected {
				if err := CheckGeneratedBundle(t.Context(), root, bundle); err != nil {
					t.Fatal("accepted write did not reproduce the old writer's exact bytes", err)
				}
			}
		})
	}
}
