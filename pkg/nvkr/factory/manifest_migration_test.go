// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"bytes"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
)

func pathManifestFixture(t *testing.T, bundle *GeneratedBundle) []byte {
	t.Helper()
	wire := pathManifest{SchemaVersion: pathManifestSchema, Engine: bundle.Engine, WorkflowPath: bundle.WorkflowPath}
	for _, name := range sortedKeys(bundle.Files) {
		wire.Members = append(wire.Members, pathManifestMember{Path: name, Mode: 0o644})
	}
	raw, err := treeJSON(wire)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// Convert the old writer's root independently of the v4 admission renderer.
func pathTreeFixture(t *testing.T, bundle *GeneratedBundle) *GeneratedBundle {
	t.Helper()
	next := *bundle
	next.Files = maps.Clone(bundle.Files)
	var root planFields
	if err := json.Unmarshal(next.Files[next.PlanPath], &root); err != nil {
		t.Fatal(err)
	}
	var snapshots map[string]json.RawMessage
	if err := json.Unmarshal(root["catalogSnapshots"], &snapshots); err != nil {
		t.Fatal(err)
	}
	list := make([]map[string]string, 0, len(snapshots))
	for _, ref := range snapshots {
		var decoded map[string]string
		if err := json.Unmarshal(ref, &decoded); err != nil {
			t.Fatal(err)
		}
		list = append(list, decoded)
	}
	slices.SortFunc(list, func(a, b map[string]string) int { return strings.Compare(a["file"], b["file"]) })
	root["catalogSnapshots"] = mustCanonical(t, list)
	root["storage"] = mustCanonical(t, pathListPlanTreeStorage)
	delete(root, "graphDigest")
	var err error
	next.Files[next.PlanPath], err = treeJSON(root)
	if err != nil {
		t.Fatal(err)
	}
	return &next
}

func writePathBundleFixture(t *testing.T, root string, bundle *GeneratedBundle) {
	t.Helper()
	for name, raw := range bundle.Files {
		writeGeneratedFixture(t, filepath.Join(root, name), raw)
	}
	writeGeneratedFixture(t, filepath.Join(root, bundle.ManifestPath), pathManifestFixture(t, bundle))
}

func TestPathManifestExactDecoding(t *testing.T) {
	bundle := &GeneratedBundle{Engine: EngineGitHub, WorkflowPath: ".github/workflows/nvkr-run.yml",
		Files: map[string][]byte{".github/nvkr-run/plan.json": []byte("{}")}}
	raw := pathManifestFixture(t, bundle)
	emptyDigestV1 := GeneratedManifest{SchemaVersion: generatedManifestSchema, Engine: bundle.Engine,
		WorkflowPath: bundle.WorkflowPath, PlanDigest: pipeline.FileDigest([]byte("plan")),
		WorkflowDigest: pipeline.FileDigest([]byte("workflow")),
		Members:        []GeneratedMember{{Path: ".github/nvkr-run/plan.json", Mode: 0o644, SHA256: ""}}}
	for _, tc := range []struct {
		name string
		raw  []byte
	}{
		{"valid", raw},
		{"v1 empty member digest", append(mustCanonical(t, emptyDigestV1), '\n')},
		{"compact", bytes.ReplaceAll(raw, []byte("\n"), nil)},
		{"whole plan digest", bytes.Replace(raw, []byte("{\n"), []byte("{\n  \"planDigest\": \"\",\n"), 1)},
		{"workflow digest", bytes.Replace(raw, []byte("{\n"), []byte("{\n  \"workflowDigest\": \"\",\n"), 1)},
		{"member digest", bytes.Replace(raw, []byte("\"mode\": 420"), []byte("\"mode\": 420, \"sha256\": \"\""), 1)},
		{"unknown field", bytes.Replace(raw, []byte("{\n"), []byte("{\n  \"ignored\": true,\n"), 1)},
		{"duplicate field", bytes.Replace(raw, []byte("\"engine\": \"github\""), []byte("\"engine\": \"github\", \"engine\": \"github\""), 1)},
		{"unknown version", bytes.ReplaceAll(raw, []byte(pathManifestSchema), []byte("nvkr.dev/generated-run/v9"))},
		{"missing mode", bytes.ReplaceAll(raw, []byte("      \"mode\": 420,\n"), nil)},
		{"trailing value", append(bytes.Clone(raw), []byte("{}")...)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			manifest, err := readGeneratedManifest(tc.raw)
			if tc.name == "valid" {
				if err != nil || len(manifest.Members) != 1 || manifest.Members[0].SHA256 != "" || manifest.PlanDigest != "" {
					t.Fatal("path-only manifest was not decoded", manifest, err)
				}
			} else {
				assertFactoryErrorCode(t, err, e.CodePipelineDrift)
			}
		})
	}
}

func TestPathManifestPlanAdmission(t *testing.T) {
	plan := namedGitHubTestPlan(t, "path-reader")
	bundle, err := RenderGitHub(t.Context(), plan)
	if err != nil {
		t.Fatal(err)
	}
	// Freeze the unchanged writer contract as well as the reader round trip.
	manifest, before, err := ManifestFor(bundle)
	if err != nil || manifest.SchemaVersion != "nvkr.dev/generated-run/v1" || manifest.PlanDigest == "" ||
		manifest.WorkflowDigest == "" {
		t.Fatal("writer switched formats", err)
	}
	var root struct {
		Storage string `json:"storage"`
	}
	if err := json.Unmarshal(bundle.Files[bundle.PlanPath], &root); err != nil || root.Storage != "nvkr-plan-tree-v3" {
		t.Fatal("writer switched Plan storage", err)
	}
	next := pathTreeFixture(t, bundle)
	for _, trailingNewline := range []bool{true, false} {
		name := "v1 with trailing newline"
		raw := before
		if !trailingNewline {
			name = "v1 without trailing newline"
			raw = bytes.TrimSuffix(before, []byte{'\n'})
		}
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			writePathBundleFixture(t, root, bundle)
			writeGeneratedFixture(t, filepath.Join(root, bundle.ManifestPath), raw)
			loaded, err := LoadPlanContext(t.Context(), filepath.Join(root, bundle.PlanPath))
			if !trailingNewline {
				assertFactoryErrorCode(t, err, e.CodePipelineDrift)
			} else if err != nil || !bytes.Equal(mustCanonical(t, loaded), mustCanonical(t, plan)) {
				t.Fatal("v1 manifest with its trailing newline was not admitted", err)
			}
		})
	}
	for _, storage := range []string{"v3", "v4"} {
		t.Run(storage, func(t *testing.T) {
			selected := next
			if storage == "v3" {
				selected = bundle
			}
			root := t.TempDir()
			if err := WriteGeneratedBundle(t.Context(), root, bundle); err != nil {
				t.Fatal(err)
			}
			if err := CheckGeneratedBundle(t.Context(), root, bundle); err != nil {
				t.Fatal("unchanged writer baseline must pass", err)
			}
			if storage == "v3" {
				// Change only the manifest, retaining a complete passing writer output.
				writeGeneratedFixture(t, filepath.Join(root, bundle.ManifestPath), pathManifestFixture(t, bundle))
			} else {
				writePathBundleFixture(t, root, selected)
			}
			loaded, err := LoadPlanContext(t.Context(), filepath.Join(root, selected.PlanPath))
			if err != nil || !bytes.Equal(mustCanonical(t, loaded), mustCanonical(t, plan)) {
				t.Fatal("path manifest changed canonical Plan", err)
			}
			index, err := ReadPlanStoreIndex(t.Context(), root)
			if err != nil {
				t.Fatal(err)
			}
			var navigation planStoreIndexDocument
			if err := json.Unmarshal(index, &navigation); err != nil {
				t.Fatal(err)
			}
			step := treeStepPath(t, selected.PlanPath, selected.Files, 0)
			relative := strings.TrimPrefix(step, PlanStoreDirectory+"/")
			wantOwners := []string{filepath.Base(filepath.Dir(selected.ManifestPath))}
			matches := 0
			for _, variants := range navigation.Objects {
				for _, variant := range variants {
					if variant.File != relative {
						continue
					}
					matches++
					if variant.SHA256 != pipeline.FileDigest(selected.Files[step]) || !slices.Equal(variant.Bundles, wantOwners) {
						t.Fatalf("wrong identity or owner for step %s: %+v", step, variant)
					}
				}
			}
			if matches != 1 {
				t.Fatalf("navigation has %d variants for exact step %s, want one", matches, step)
			}
			// A v2 manifest is not the old writer's expected output.
			err = CheckGeneratedBundle(t.Context(), root, bundle)
			assertFactoryErrorCode(t, err, e.CodePipelineDrift)
			want := "generated Run root manifest differs"
			if storage == "v4" {
				want = "generated Run member " + bundle.PlanPath + " differs"
			}
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("wrong writer refusal: %v, want %q", err, want)
			}
		})
	}
	_, after, err := ManifestFor(bundle)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("reader altered writer bytes", err)
	}
}

func TestPathTreeRejectsAmbiguity(t *testing.T) {
	plan := namedGitHubTestPlan(t, "path-refusal")
	bundle, err := RenderGitHub(t.Context(), plan)
	if err != nil {
		t.Fatal(err)
	}
	for _, mutation := range []string{"unknown storage", "graph", "graph digest", "snapshot map", "duplicate snapshot", "unsafe snapshot", "missing snapshot", "unknown reference field", "unknown root", "altered step", "missing member", "mode", "symlink"} {
		t.Run(mutation, func(t *testing.T) {
			next := pathTreeFixture(t, bundle)
			var document planFields
			if err := json.Unmarshal(next.Files[next.PlanPath], &document); err != nil {
				t.Fatal(err)
			}
			var refs []map[string]string
			if err := json.Unmarshal(document["catalogSnapshots"], &refs); err != nil || len(refs) == 0 {
				t.Fatal("fixture has no snapshots", err)
			}
			step := treeStepPath(t, next.PlanPath, next.Files, 0)
			switch mutation {
			case "unknown storage":
				document["storage"] = mustCanonical(t, "nvkr-plan-tree-v5")
			case "graph":
				document["graph"] = mustCanonical(t, plan.Graph)
			case "graph digest":
				document["graphDigest"] = mustCanonical(t, "sha256:"+strings.Repeat("a", 64))
			case "snapshot map":
				document["catalogSnapshots"] = mustCanonical(t, map[string]any{})
			case "duplicate snapshot":
				document["catalogSnapshots"] = mustCanonical(t, append(refs, refs[0]))
			case "unsafe snapshot":
				refs[0]["file"] = "../outside.json"
				document["catalogSnapshots"] = mustCanonical(t, refs)
			case "missing snapshot":
				delete(next.Files, refs[0]["file"])
			case "unknown reference field":
				refs[0]["ignored"] = "value"
				document["catalogSnapshots"] = mustCanonical(t, refs)
			case "unknown root":
				document["ignored"] = mustCanonical(t, true)
			case "altered step":
				next.Files[step] = append(bytes.Clone(next.Files[step]), '\n')
			case "missing member":
				delete(next.Files, step)
			}
			next.Files[next.PlanPath], err = treeJSON(document)
			if err != nil {
				t.Fatal(err)
			}
			root := t.TempDir()
			writePathBundleFixture(t, root, next)
			switch mutation {
			case "mode":
				if err := os.Chmod(filepath.Join(root, step), 0o600); err != nil {
					t.Fatal(err)
				}
			case "symlink":
				saved := filepath.Join(root, "saved-step")
				if err := os.Rename(filepath.Join(root, step), saved); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(saved, filepath.Join(root, step)); err != nil {
					t.Fatal(err)
				}
			}
			_, err := LoadPlanContext(t.Context(), filepath.Join(root, next.PlanPath))
			assertFactoryErrorCode(t, err, e.CodePipelineDrift)
			want := map[string]string{"unknown storage": "unknown Plan storage format", "graph digest": "Plan tree v4 cannot store graphDigest"}[mutation]
			if want != "" && !strings.Contains(err.Error(), want) {
				t.Fatalf("wrong refusal: %v, want %q", err, want)
			}
		})
	}
}

func TestPathManifestNavigationContentAddress(t *testing.T) {
	raw := []byte("printf navigation\n")
	name := testNamedStorePath(t, "scripts/navigation/run", raw, ".sh")
	for _, changed := range []bool{false, true} {
		label := "matching bytes"
		data := raw
		if changed {
			label = "changed bytes"
			data = []byte("printf altered\n")
		}
		t.Run(label, func(t *testing.T) {
			root := t.TempDir()
			bundle := &GeneratedBundle{Engine: EngineGitHub, WorkflowPath: GitHubWorkflowPath,
				PlanPath: FactoryPlanPath, ManifestPath: GeneratedManifestPath,
				Files: map[string][]byte{name: data}}
			writePathBundleFixture(t, root, bundle)
			files, err := readPlanStoreNavigation(t.Context(), root, bundle, nil)
			if changed {
				assertFactoryErrorCode(t, err, e.CodePipelineDrift)
			} else if err != nil || !bytes.Equal(files[name], raw) {
				t.Fatal("matching navigation content address was not admitted", err)
			}
		})
	}
}

func TestPathManifestRetirement(t *testing.T) {
	for _, schema := range []string{generatedManifestSchema, pathManifestSchema} {
		t.Run(schema, func(t *testing.T) {
			root := t.TempDir()
			member := GeneratedMember{Path: ".github/nvkr-run/obsolete.json", Mode: 0o644}
			if schema == generatedManifestSchema {
				member.SHA256 = pipeline.FileDigest([]byte("original"))
			}
			writeGeneratedFixture(t, filepath.Join(root, member.Path), []byte("changed"))
			err := checkRetiredGeneratedMembers(t.Context(), root, []GeneratedMember{member})
			if schema == generatedManifestSchema {
				assertFactoryErrorCode(t, err, e.CodePipelineDrift)
			} else if err != nil {
				t.Fatal("path-owned retirement still requires old bytes", err)
			}
			if err := os.Chmod(filepath.Join(root, member.Path), 0o600); err != nil {
				t.Fatal(err)
			}
			assertFactoryErrorCode(t, checkRetiredGeneratedMembers(t.Context(), root, []GeneratedMember{member}), e.CodePipelineDrift)
		})
	}
}

func TestPathManifestRetirementDoesNotReadUnhashedPayload(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		t.Run(map[bool]string{false: "path ownership", true: "legacy digest"}[legacy], func(t *testing.T) {
			root := t.TempDir()
			member := GeneratedMember{Path: ".github/nvkr-run/obsolete.json", Mode: 0o644}
			if legacy {
				member.SHA256 = pipeline.FileDigest([]byte("original"))
			}
			filename := filepath.Join(root, member.Path)
			writeGeneratedFixture(t, filename, nil)
			if err := os.Truncate(filename, maxGeneratedFileBytes+1); err != nil {
				t.Fatal(err)
			}
			err := checkRetiredGeneratedMembers(t.Context(), root, []GeneratedMember{member})
			if legacy {
				assertFactoryErrorCode(t, err, e.CodePipelineDrift)
			} else if err != nil {
				t.Fatal("path-owned retirement unnecessarily read oversized obsolete bytes", err)
			}
		})
	}
}
