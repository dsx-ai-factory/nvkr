// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"bytes"
	"context"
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
			current, raw, err := ManifestFor(bundle)
			if err != nil || current.SchemaVersion != "nvkr.dev/generated-run/v2" || !bytes.Equal(raw, pathManifestFixture(t, bundle)) {
				t.Fatal("provider writer did not emit v2", err)
			}
			if current.String() != tc.workflow+" (2 members)" {
				t.Fatal("path-owned manifest description omitted its workflow")
			}
			for _, member := range current.Members {
				if member.SHA256 != "" {
					t.Fatal("provider writer retained a member hash")
				}
			}
			for _, manifest := range [][]byte{legacyManifestFixture(t, bundle), raw} {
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
					raw := legacyManifestFixture(t, bundle)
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

func TestPathManifestMixedSelectedOwnership(t *testing.T) {
	const shared = PlanStoreDirectory + "/plan/mixed-selected.json"
	original, modified, replacement := []byte(`{"value":"original"}`), []byte(`{"value":"hand edited"}`), []byte(`{"value":"replacement"}`)
	for _, mode := range []string{"replacement", "retirement"} {
		for _, mixed := range []bool{false, true} {
			for _, reverse := range []bool{false, true} {
				name := mode + "/" + map[bool]string{false: "legacy only", true: "mixed"}[mixed] + "/" + map[bool]string{false: "forward", true: "reverse"}[reverse]
				t.Run(name, func(t *testing.T) {
					root := t.TempDir()
					var incoming []*GeneratedBundle
					for i, owner := range []string{"first", "second"} {
						layout := githubBundleLayout(owner)
						prior := &GeneratedBundle{Engine: EngineGitHub, WorkflowPath: layout.workflowPath, ManifestPath: layout.manifestPath, PlanPath: layout.planPath,
							Files:      map[string][]byte{layout.workflowPath: []byte("{}"), layout.planPath: []byte("{}"), shared: original},
							PlanDigest: pipeline.FileDigest([]byte("fixture plan")), WorkflowDigest: pipeline.FileDigest([]byte("{}"))}
						raw := legacyManifestFixture(t, prior)
						if mixed && i == 1 {
							raw = pathManifestFixture(t, prior)
						}
						writeGeneratedFixture(t, filepath.Join(root, prior.ManifestPath), raw)
						next := *prior
						next.Files = map[string][]byte{}
						if mode == "replacement" {
							next.Files[shared] = replacement
						}
						incoming = append(incoming, &next)
					}
					writeGeneratedFixture(t, filepath.Join(root, shared), modified)
					if reverse {
						incoming[0], incoming[1] = incoming[1], incoming[0]
					}
					// Exercise ownership preflight directly: no executable Plan or
					// workflow authority is inferred from these tiny descriptions.
					garbage, err := inspectPlanStoreSet(t.Context(), root, incoming, true)
					if !mixed {
						assertFactoryErrorCode(t, err, e.CodePipelineDrift)
						return
					}
					if err != nil {
						t.Fatal("all selected mixed owners did not admit path ownership", err)
					}
					if mode == "retirement" {
						if len(garbage) != 1 || garbage[0].Path != shared || garbage[0].SHA256 != pipeline.FileDigest(modified) {
							t.Fatal("retirement did not bind the observed obsolete file", garbage)
						}
					} else if len(garbage) != 0 {
						t.Fatal("replacement was incorrectly marked for retirement")
					}
				})
			}
		}
	}
}

func TestReadPathOwnedStoreMemberCancellation(t *testing.T) {
	root := t.TempDir()
	const name = PlanStoreDirectory + "/plan/cancellation.json"
	raw := []byte("{}\n")
	writeGeneratedFixture(t, filepath.Join(root, name), raw)
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	for _, tc := range []struct {
		name string
		ctx  context.Context
		code e.Code
	}{
		{"read", t.Context(), ""},
		{"canceled read", canceled, e.CodeTimeout},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := readPathOwnedStoreMember(tc.ctx, root, name, maxPlanTreeBytes)
			if tc.code != "" {
				assertFactoryErrorCode(t, err, tc.code)
				if len(got) != 0 {
					t.Fatal("canceled read returned bytes")
				}
			} else if err != nil || !bytes.Equal(got, raw) {
				t.Fatal("valid path-owned read failed", err)
			}
		})
	}
}
