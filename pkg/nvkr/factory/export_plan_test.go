// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	authored "github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/progress"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/releaseexport"
	"sigs.k8s.io/yaml"
)

const exportRepository = "https://unreachable.invalid/export-owner"

func exportSpecBytes(name, schema string) []byte {
	return []byte("apiVersion: nvkr.dev/release-export/v1\nkind: ReleaseExport\nname: " + name + "\nschema: {pin: " + schema + "}\noutput: {format: yaml}\ntemplate:\n  digest: {$from: /outputs/tools/digest}\n")
}

func readExportFixtureLock(t *testing.T, root string) catalog.PinLock {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(root, "catalog", catalog.LockFile))
	if err != nil {
		t.Fatal(err)
	}
	var lock catalog.PinLock
	if err := yaml.UnmarshalStrict(raw, &lock); err != nil {
		t.Fatal(err)
	}
	return lock
}

func writeExportFixtureLock(t *testing.T, root string, lock catalog.PinLock) {
	t.Helper()
	raw, err := yaml.Marshal(lock)
	if err != nil {
		t.Fatal(err)
	}
	writeSnapshotFixtureFile(t, root, "catalog/"+catalog.LockFile, raw)
}

func refreshExportFixtureOverlay(t *testing.T, root string) {
	t.Helper()
	loaded, err := catalog.LoadContext(t.Context(), catalog.Dir(filepath.Join(root, "catalog")))
	if err != nil {
		t.Fatal(err)
	}
	digest, err := loaded.SnapshotDigest()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(root, "config/overlay.json"))
	if err != nil {
		t.Fatal(err)
	}
	var overlay catalog.Overlay
	if err := json.Unmarshal(raw, &overlay); err != nil {
		t.Fatal(err)
	}
	overlay.RequiresCatalogDigest = digest
	writeSnapshotFixtureDocument(t, root, "config/overlay.json", overlay)
}

// The source is declared before the baseline. Only export lock entries change
// between the compared compiles, and no export repository exists to fetch.
func addExportFixtureSource(t *testing.T, root string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(root, "catalog", catalog.RegistryFile))
	if err != nil {
		t.Fatal(err)
	}
	var registry map[string]any
	if err := yaml.UnmarshalStrict(raw, &registry); err != nil {
		t.Fatal(err)
	}
	registry["sources"].(map[string]any)["export-owner"] = catalog.Source{Repo: exportRepository}
	writeSnapshotFixtureDocument(t, root, "catalog/"+catalog.RegistryFile, registry)
	lock := readExportFixtureLock(t, root)
	lock.Pins["export-owner"] = catalog.Pin{Tag: "v1.0.0", Commit: strings.Repeat("a", 40), TreeHash: strings.Repeat("b", 40), SourceDateEpoch: 1}
	writeExportFixtureLock(t, root, lock)
	refreshExportFixtureOverlay(t, root)
}

func addExportFixturePins(t *testing.T, root string, name string) ExportPlan {
	t.Helper()
	lock := readExportFixtureLock(t, root)
	if lock.ExportFiles == nil {
		lock.ExportFiles = map[string]catalog.ExportFilePin{}
	}
	schema := []byte(`{"$schema":"` + releaseexport.SchemaDialect + `","type":"object"}`)
	spec := exportSpecBytes(name, name+"-schema")
	capture := ExportPlan{Name: name}
	for _, row := range []struct {
		suffix string
		data   []byte
		target *ExportFilePlan
	}{
		{"spec", spec, &capture.Spec}, {"schema", schema, &capture.Schema},
	} {
		key := name + "-" + row.suffix
		pin := catalog.ExportFilePin{Type: "export-file/v1", Source: "export-owner", Commit: lock.Pins["export-owner"].Commit, Path: "exports/" + key + ".yaml", SHA256: fmt.Sprintf("sha256:%x", sha256.Sum256(row.data))}
		lock.ExportFiles[key] = pin
		*row.target = ExportFilePlan{Pin: key, Source: pin.Source, Repository: exportRepository, Commit: pin.Commit, Path: pin.Path, SHA256: pin.SHA256, Data: slices.Clone(row.data)}
	}
	raw, err := os.ReadFile(filepath.Join(root, "catalog", catalog.RegistryFile))
	if err != nil {
		t.Fatal(err)
	}
	var registry map[string]any
	if err := yaml.UnmarshalStrict(raw, &registry); err != nil {
		t.Fatal(err)
	}
	declarations, _ := registry["exportFiles"].(map[string]any)
	if declarations == nil {
		declarations = map[string]any{}
	}
	for _, file := range []ExportFilePlan{capture.Spec, capture.Schema} {
		declarations[file.Pin] = catalog.ExportFileDeclaration{Source: file.Source, Path: file.Path}
	}
	registry["exportFiles"] = declarations
	writeSnapshotFixtureDocument(t, root, "catalog/"+catalog.RegistryFile, registry)

	writeExportFixtureLock(t, root, lock)
	return capture
}

func exportFactoryFixture(t *testing.T) (string, *Plan, InputSnapshot) {
	t.Helper()
	root, definition, _ := snapshotFixture(t)
	addExportFixtureSource(t, root)
	capture := addExportFixturePins(t, root, "install")
	definition.Exports = []authored.Export{{Name: "install", Spec: authored.ExportFileRef{Pin: "install-spec"}}}
	writeSnapshotFixtureDocument(t, root, snapshotDefinition, definition)
	plan, snapshot, err := CaptureCompileFiles(t.Context(), root, snapshotDefinition, snapshotEnvironment, "export-test", CompileOptions{Exports: []ExportPlan{capture}})
	if err != nil {
		t.Fatal(err)
	}
	return root, plan, snapshot
}

func TestExportPlanOfflineReplayAndDrift(t *testing.T) {
	_, plan, snapshot := exportFactoryFixture(t)
	want, err := plan.Digest()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		mutate func(*InputSnapshot)
		code   e.Code
	}{
		{"offline unchanged lock", func(*InputSnapshot) {}, ""},
		{"captured commit", func(s *InputSnapshot) { s.Exports[0].Spec.Commit = strings.Repeat("d", 40) }, e.CodePipelineDrift},
		{"captured schema pin", func(s *InputSnapshot) { s.Exports[0].Schema.Pin = "another" }, e.CodePipelineDrift},
		{"captured spec bytes", func(s *InputSnapshot) { s.Exports[0].Spec.Data[0] = 'x' }, e.CodePipelineDrift},
		{"captured schema bytes", func(s *InputSnapshot) { s.Exports[0].Schema.Data[0] = 'x' }, e.CodePipelineDrift},
		{"missing capture", func(s *InputSnapshot) { s.Exports = nil }, e.CodePipelineDrift},
		{"extra capture", func(s *InputSnapshot) {
			extra := s.Exports[0]
			extra.Name = "other"
			s.Exports = append(s.Exports, extra)
		}, e.CodePipelineDrift},
		{"lock spec digest", func(s *InputSnapshot) {
			mutateSnapshotExportLock(t, s, func(l *catalog.PinLock) {
				p := l.ExportFiles["install-spec"]
				p.SHA256 = "sha256:" + strings.Repeat("d", 64)
				l.ExportFiles["install-spec"] = p
			})
		}, e.CodePipelineDrift},
		{"lock schema digest", func(s *InputSnapshot) {
			mutateSnapshotExportLock(t, s, func(l *catalog.PinLock) {
				p := l.ExportFiles["install-schema"]
				p.SHA256 = "sha256:" + strings.Repeat("d", 64)
				l.ExportFiles["install-schema"] = p
			})
		}, e.CodePipelineDrift},
	} {
		t.Run(tc.name, func(t *testing.T) {
			copy := cloneSnapshot(t, snapshot)
			tc.mutate(&copy)
			replay, err := CompileSnapshot(t.Context(), copy, "export-test")
			if tc.code != "" {
				assertFactoryErrorCode(t, err, tc.code)
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			got, err := replay.Digest()
			if err != nil || got != want {
				t.Fatalf("offline replay changed Plan: %s / %s: %v", got, want, err)
			}
		})
	}
}

func mutateSnapshotExportLock(t *testing.T, snapshot *InputSnapshot, mutate func(*catalog.PinLock)) {
	t.Helper()
	for i := range snapshot.Files {
		file := &snapshot.Files[i]
		if file.Path != "catalog/"+catalog.LockFile {
			continue
		}
		var lock catalog.PinLock
		if err := yaml.UnmarshalStrict(file.Data, &lock); err != nil {
			t.Fatal(err)
		}
		mutate(&lock)
		raw, err := yaml.Marshal(lock)
		if err != nil {
			t.Fatal(err)
		}
		file.Data = raw
		return
	}
	t.Fatal("root lock not captured")
}

func TestExportPinsPreserveBuildCatalogAndGrants(t *testing.T) {
	root, definition, _ := snapshotFixture(t)
	addExportFixtureSource(t, root)
	before, _, err := CaptureCompileFiles(t.Context(), root, snapshotDefinition, snapshotEnvironment, "export-test")
	if err != nil {
		t.Fatal(err)
	}
	beforeCatalog, err := canonical.Marshal(before.CatalogSnapshot)
	if err != nil {
		t.Fatal(err)
	}
	capture := addExportFixturePins(t, root, "install")
	unchanged, _, err := CaptureCompileFiles(t.Context(), root, snapshotDefinition, snapshotEnvironment, "export-test")
	if err != nil {
		t.Fatal(err)
	}
	oldBytes, err := canonical.Marshal(before)
	if err != nil {
		t.Fatal(err)
	}
	noExportsBytes, err := canonical.Marshal(unchanged)
	if err != nil || !bytes.Equal(oldBytes, noExportsBytes) {
		t.Fatalf("unused export lock changed Plan: %v", err)
	}
	definition.Exports = []authored.Export{{Name: "install", Spec: authored.ExportFileRef{Pin: "install-spec"}}}
	writeSnapshotFixtureDocument(t, root, snapshotDefinition, definition)
	after, snapshot, err := CaptureCompileFiles(t.Context(), root, snapshotDefinition, snapshotEnvironment, "export-test", CompileOptions{Exports: []ExportPlan{capture}})
	if err != nil {
		t.Fatal(err)
	}
	afterCatalog, err := canonical.Marshal(after.CatalogSnapshot)
	if err != nil {
		t.Fatal(err)
	}
	if before.CatalogDigest != after.CatalogDigest || !bytes.Equal(beforeCatalog, afterCatalog) {
		t.Fatal("export pins changed catalog snapshot")
	}
	if !maps.Equal(before.catalogPinSetRepositories(), after.catalogPinSetRepositories()) {
		t.Fatal("export pins expanded repository grants")
	}
	for i := range before.Builds {
		if before.Builds[i].BuildDigest != after.Builds[i].BuildDigest {
			t.Fatal("export pins changed Build identity")
		}
	}
	replay, err := CompileSnapshot(t.Context(), snapshot, "export-test")
	if err != nil {
		t.Fatal(err)
	}
	if !maps.Equal(before.catalogPinSetRepositories(), replay.catalogPinSetRepositories()) {
		t.Fatal("replay expanded repository grants")
	}
}

func TestExportPlanStandaloneValidation(t *testing.T) {
	_, plan, _ := exportFactoryFixture(t)
	for _, tc := range []struct {
		name   string
		mutate func(*Plan)
		code   e.Code
	}{
		{"self consistent capture", func(p *Plan) { p.Exports[0].Spec.Commit = strings.Repeat("d", 40) }, ""},
		{"data corruption", func(p *Plan) { p.Exports[0].Spec.Data[0] = 'x' }, e.CodePipelineDrift},
		{"schema data corruption", func(p *Plan) { p.Exports[0].Schema.Data[0] = 'x' }, e.CodePipelineDrift},
		{"schema pin mismatch", func(p *Plan) { p.Exports[0].Schema.Pin = "other" }, e.CodePipelineDrift},
		{"missing", func(p *Plan) { p.Exports = nil }, e.CodePipelineDrift},
		{"undeclared capture with empty spec pin", func(p *Plan) {
			capture := &p.Exports[0]
			capture.Name = "other"
			capture.Spec.Pin = ""
			capture.Spec.Data = exportSpecBytes("other", capture.Schema.Pin)
			capture.Spec.SHA256 = fmt.Sprintf("sha256:%x", sha256.Sum256(capture.Spec.Data))
		}, e.CodePipelineDrift},
		{"empty spec pin", func(p *Plan) { p.Exports[0].Spec.Pin = "" }, e.CodePipelineDrift},
		{"duplicate", func(p *Plan) { p.Exports = append(p.Exports, p.Exports[0]) }, e.CodePipelineDrift},
		{"bad commit", func(p *Plan) { p.Exports[0].Spec.Commit = "bad" }, e.CodeUnpinnedSource},
		{"bad digest", func(p *Plan) { p.Exports[0].Spec.SHA256 = "bad" }, e.CodeUnpinnedSource},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := canonical.Marshal(plan)
			if err != nil {
				t.Fatal(err)
			}
			var copy Plan
			if err := json.Unmarshal(raw, &copy); err != nil {
				t.Fatal(err)
			}
			tc.mutate(&copy)
			raw, err = canonical.Marshal(copy)
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(t.TempDir(), "plan.json")
			if err := os.WriteFile(path, raw, 0600); err != nil {
				t.Fatal(err)
			}
			_, err = LoadPlanContext(t.Context(), path)
			if tc.code != "" {
				assertFactoryErrorCode(t, err, tc.code)
			} else if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestGitLabNodeExportReplay(t *testing.T) {
	for _, tc := range []struct {
		name    string
		changed bool
	}{
		{name: "unchanged export with unreachable repository"},
		{name: "changed export lock", changed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, initial := gitlabFixture(t, 2)
			addExportFixtureSource(t, root)
			capture := addExportFixturePins(t, root, "install")
			initial.Definition.Exports = []authored.Export{{Name: "install", Spec: authored.ExportFileRef{Pin: "install-spec"}}}
			writeSnapshotFixtureDocument(t, root, snapshotDefinition, initial.Definition)
			plan, _, err := CaptureCompileFiles(t.Context(), root, snapshotDefinition, snapshotEnvironment, initial.GeneratorVersion, CompileOptions{Exports: []ExportPlan{capture}})
			if err != nil {
				t.Fatal(err)
			}
			writeSnapshotFixtureFile(t, root, authored.GitLabDefaultCIConfigPath, []byte(gitlabTestSingleRoot))
			if err := AdmitGitLabRoot(t.Context(), plan, root); err != nil {
				t.Fatal(err)
			}
			// Replay remains a data contract; GitLab export workflow generation is refused.
			writeSnapshotFixtureDocument(t, root, GitLabPlanPath, plan)
			plan, err = LoadPlanContext(t.Context(), filepath.Join(root, GitLabPlanPath))
			if err != nil {
				t.Fatal(err)
			}
			if err := ValidateGitLabPlan(t.Context(), plan); err != nil {
				t.Fatal(err)
			}
			if tc.changed {
				lock := readExportFixtureLock(t, root)
				pin := lock.ExportFiles["install-schema"]
				pin.SHA256 = "sha256:" + strings.Repeat("d", 64)
				lock.ExportFiles["install-schema"] = pin
				writeExportFixtureLock(t, root, lock)
			}
			lockPath := filepath.Join(root, "catalog", catalog.LockFile)
			before, err := os.ReadFile(lockPath)
			if err != nil {
				t.Fatal(err)
			}
			t.Chdir(root)
			replay, snapshot, err := captureGitLabNodeInputs(t.Context(), plan)
			if tc.changed {
				assertFactoryErrorCode(t, err, e.CodePipelineDrift)
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			want, err := plan.Digest()
			if err != nil {
				t.Fatal(err)
			}
			got, err := replay.Digest()
			if err != nil || got != want || !bytes.Equal(snapshot.Exports[0].Schema.Data, capture.Schema.Data) {
				t.Fatalf("GitLab replay changed captured Plan: %s / %s: %v", got, want, err)
			}
			after, err := os.ReadFile(lockPath)
			if err != nil || !bytes.Equal(before, after) {
				t.Fatalf("GitLab replay changed lock: %v", err)
			}
		})
	}
}

func TestExportPlanSemanticAdmission(t *testing.T) {
	for _, tc := range []struct {
		name   string
		spec   func([]byte) []byte
		schema []byte
		code   e.Code
	}{
		{name: "valid"},
		{name: "spec name", spec: func(raw []byte) []byte { return bytes.Replace(raw, []byte("name: install"), []byte("name: other"), 1) }, code: e.CodeInvalidCatalog},
		{name: "non-output from", spec: func(raw []byte) []byte {
			return bytes.ReplaceAll(raw, []byte("/outputs/tools/"), []byte("/outputs/missing/"))
		}, code: e.CodeInvalidCatalog},
		{name: "local schema", spec: func(raw []byte) []byte {
			return bytes.Replace(raw, []byte("{pin: install-schema}"), []byte("{file: schema.json, sha256: sha256:"+strings.Repeat("a", 64)+"}"), 1)
		}, code: e.CodeInvalidCatalog},
		{name: "missing schema pin", spec: func(raw []byte) []byte {
			return bytes.Replace(raw, []byte("pin: install-schema"), []byte("pin: other-schema"), 1)
		}, code: e.CodeInvalidCatalog},
		{name: "invalid schema body", schema: []byte(`{"$schema":"` + releaseexport.SchemaDialect + `","type":42}`), code: e.CodeInvalidCatalog},
		{name: "schema without dialect", schema: []byte(`{"type":"object"}`), code: e.CodeInvalidCatalog},
		{name: "unsupported dialect", schema: []byte(`{"$schema":"https://example.invalid/future","type":"object"}`), code: e.CodeInvalidCatalog},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, plan, _ := exportFactoryFixture(t)
			captures := cloneExports(plan.Exports)
			lock := readExportFixtureLock(t, root)
			if tc.spec != nil {
				captures[0].Spec.Data = tc.spec(captures[0].Spec.Data)
				sum := fmt.Sprintf("sha256:%x", sha256.Sum256(captures[0].Spec.Data))
				captures[0].Spec.SHA256 = sum
				p := lock.ExportFiles["install-spec"]
				p.SHA256 = sum
				lock.ExportFiles["install-spec"] = p
			}
			if tc.schema != nil {
				captures[0].Schema.Data = tc.schema
				captures[0].Schema.SHA256 = fmt.Sprintf("sha256:%x", sha256.Sum256(tc.schema))
				p := lock.ExportFiles["install-schema"]
				p.SHA256 = captures[0].Schema.SHA256
				lock.ExportFiles["install-schema"] = p
			}

			writeExportFixtureLock(t, root, lock)
			stack, err := loadFactoryCatalogStack(t.Context(), filepath.Join(root, snapshotDefinition), plan.Definition.Catalog)
			if err != nil {
				t.Fatal(err)
			}
			_, err = compileExportsWithFetcher(t.Context(), plan.Definition, stack.Catalog, CompileOptions{Exports: captures}, func(context.Context, catalog.Source, catalog.ExportFilePin) ([]byte, error) {
				t.Fatal("reuse fetched an export")
				return nil, e.New(e.CodeFetchFailed, "unexpected fetch")
			})
			if tc.code != "" {
				assertFactoryErrorCode(t, err, tc.code)
			} else if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestExportPlanTreeRoundTripAndBounds(t *testing.T) {
	_, with, _ := exportFactoryFixture(t)
	_, without, _ := captureSnapshotFixture(t)
	for _, tc := range []struct {
		name string
		plan *Plan
	}{{"with exports", with}, {"without exports", without}} {
		t.Run(tc.name, func(t *testing.T) {
			files, err := renderPlanTree(t.Context(), tc.plan, FactoryPlanPath)
			if err != nil {
				t.Fatal(err)
			}
			joined, _, err := joinPlanTree(t.Context(), FactoryPlanPath, files)
			if err != nil {
				t.Fatal(err)
			}
			want, err := canonical.Marshal(tc.plan)
			if err != nil {
				t.Fatal(err)
			}
			got, err := canonical.Marshal(joined)
			if err != nil || !bytes.Equal(want, got) {
				t.Fatalf("tree changed Plan: %v", err)
			}
		})
	}
	for _, extra := range []int{-1, 1} {
		t.Run(fmt.Sprintf("bound%+d", extra), func(t *testing.T) {
			copy := *with
			copy.Exports = cloneExports(with.Exports)
			// The storage gate applies to the complete encoded Plan before slicing.
			copy.Exports[0].Spec.Data = nil
			raw, err := canonical.Marshal(copy)
			if err != nil {
				t.Fatal(err)
			}
			n := int(MaxPlanBytes) - len(raw) + extra
			// Base64 expands in groups of four. A large metadata string gives an exact
			// size boundary without pretending these bytes are an admitted spec.
			copy.Exports[0].Spec.Repository = strings.Repeat("x", n+len(copy.Exports[0].Spec.Repository))
			_, err = renderPlanTree(t.Context(), &copy, FactoryPlanPath)
			if extra > 0 {
				assertFactoryErrorCode(t, err, e.CodePipelineDrift)
			} else if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestExportPlanSortedDeclarations(t *testing.T) {
	root, definition, _ := snapshotFixture(t)
	addExportFixtureSource(t, root)
	z := addExportFixturePins(t, root, "z")
	a := addExportFixturePins(t, root, "a")
	definition.Exports = []authored.Export{{Name: "z", Spec: authored.ExportFileRef{Pin: "z-spec"}}, {Name: "a", Spec: authored.ExportFileRef{Pin: "a-spec"}}}
	writeSnapshotFixtureDocument(t, root, snapshotDefinition, definition)
	plan, snapshot, err := CaptureCompileFiles(t.Context(), root, snapshotDefinition, snapshotEnvironment, "export-test", CompileOptions{Exports: []ExportPlan{z, a}})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Exports) != 2 || plan.Exports[0].Name != "a" || snapshot.Exports[0].Name != "a" {
		t.Fatal("export captures are not sorted")
	}
}

func TestExportPlanCompositeOfflineReplay(t *testing.T) {
	root, composite := compositeFactoryFixture(t, nil)
	addExportFixtureSource(t, root)
	capture := addExportFixturePins(t, root, "install")
	composite.Exports = []authored.Export{{Name: "install", Spec: authored.ExportFileRef{Pin: "install-spec"}}}
	writeSnapshotFixtureDocument(t, root, compositeFixturePath, composite)
	plan, snapshot, err := CaptureCompileFiles(t.Context(), root, compositeFixturePath, snapshotEnvironment, "export-test", CompileOptions{Exports: []ExportPlan{capture}})
	if err != nil {
		t.Fatal(err)
	}
	replay, err := CompileSnapshot(t.Context(), snapshot, "export-test")
	if err != nil {
		t.Fatal(err)
	}
	want, err := plan.Digest()
	if err != nil {
		t.Fatal(err)
	}
	got, err := replay.Digest()
	if err != nil || got != want {
		t.Fatalf("composite replay changed Plan: %v", err)
	}
}

func TestExportPlanRootLockOwnershipAndRepositories(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*testing.T, string, *Plan)
		fetch  bool
	}{
		{"candidate only", func(t *testing.T, root string, _ *Plan) {
			lock := readExportFixtureLock(t, root)
			raw, err := yaml.Marshal(lock)
			if err != nil {
				t.Fatal(err)
			}
			writeSnapshotFixtureFile(t, root, "override/"+catalog.LockFile, raw)
			delete(lock.ExportFiles, "install-spec")
			writeExportFixtureLock(t, root, lock)
		}, false},
		{"different repository", func(t *testing.T, root string, _ *Plan) {
			lock := readExportFixtureLock(t, root)
			pin := lock.ExportFiles["install-schema"]
			pin.Source = "containerd"
			pin.Commit = lock.Pins["containerd"].Commit
			lock.ExportFiles["install-schema"] = pin
			writeExportFixtureLock(t, root, lock)
		}, false},
		{"fetch different repository", func(t *testing.T, root string, _ *Plan) {
			lock := readExportFixtureLock(t, root)
			pin := lock.ExportFiles["install-schema"]
			pin.Source = "containerd"
			pin.Commit = lock.Pins["containerd"].Commit
			lock.ExportFiles["install-schema"] = pin
			writeExportFixtureLock(t, root, lock)
		}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, plan, _ := exportFactoryFixture(t)
			tc.mutate(t, root, plan)
			var registry map[string]any
			raw, err := os.ReadFile(filepath.Join(root, "catalog", catalog.RegistryFile))
			if err != nil {
				t.Fatal(err)
			}
			if err := yaml.UnmarshalStrict(raw, &registry); err != nil {
				t.Fatal(err)
			}
			declarations := registry["exportFiles"].(map[string]any)
			if tc.name == "candidate only" {
				delete(declarations, "install-spec")
			} else {
				declarations["install-schema"].(map[string]any)["source"] = "containerd"
			}
			writeSnapshotFixtureDocument(t, root, "catalog/"+catalog.RegistryFile, registry)
			if tc.fetch {
				stack, err := loadFactoryCatalogStack(t.Context(), filepath.Join(root, snapshotDefinition), plan.Definition.Catalog)
				if err != nil {
					t.Fatal(err)
				}
				var fetched []string
				_, err = compileExportsWithFetcher(t.Context(), plan.Definition, stack.Catalog, CompileOptions{FetchExports: true}, func(_ context.Context, _ catalog.Source, pin catalog.ExportFilePin) ([]byte, error) {
					fetched = append(fetched, pin.Path)
					if pin.Path != plan.Exports[0].Spec.Path {
						t.Fatal("schema fetched before repository admission")
					}
					return plan.Exports[0].Spec.Data, nil
				})
				assertFactoryErrorCode(t, err, e.CodeInvalidCatalog)
				if !slices.Equal(fetched, []string{plan.Exports[0].Spec.Path}) {
					t.Fatalf("unexpected export fetches: %v", fetched)
				}
				return
			}
			captures := cloneExports(plan.Exports)
			if tc.name == "different repository" {
				captures[0].Schema.Source = "containerd"
				captures[0].Schema.Commit = readExportFixtureLock(t, root).Pins["containerd"].Commit
				captures[0].Schema.Repository = plan.CatalogSnapshot.Sources["containerd"].Repo
			}
			_, _, err = CaptureCompileFiles(t.Context(), root, snapshotDefinition, snapshotEnvironment, "export-test", CompileOptions{Exports: captures})
			assertFactoryErrorCode(t, err, e.CodeInvalidCatalog)
		})
	}
}

func TestExportPlanToolchainRecompileUsesSelectedLock(t *testing.T) {
	root, plan, _ := exportFactoryFixture(t)
	// Recompile through the exact internal toolchain substitution entry point.
	// No image substitution is needed to exercise export lock and Data handling.
	preparation := &LocalToolchainPreparation{baseline: plan, exportCatalog: plan.exportCatalog}
	candidate, _, err := preparation.substitute(t.Context(), localPreparationProbe)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(candidate.Exports[0].Spec.Data, plan.Exports[0].Spec.Data) {
		t.Fatal("toolchain recompile changed spec bytes")
	}
	lock := readExportFixtureLock(t, root)
	pin := lock.ExportFiles["install-spec"]
	pin.SHA256 = "sha256:" + strings.Repeat("d", 64)
	lock.ExportFiles["install-spec"] = pin
	writeExportFixtureLock(t, root, lock)
	selected, err := loadFactoryCatalogStack(t.Context(), filepath.Join(root, snapshotDefinition), plan.Definition.Catalog)
	if err != nil {
		t.Fatal(err)
	}
	preparation.exportCatalog = selected.Catalog
	_, _, err = preparation.substitute(t.Context(), localPreparationProbe)
	assertFactoryErrorCode(t, err, e.CodePipelineDrift)
}

func TestExportRT6MaintainedPlanBytes(t *testing.T) {
	raw, err := os.ReadFile("../../../inputs/policies/maintained-generation.json")
	if err != nil {
		t.Fatal(err)
	}
	var inventory []struct {
		Bundle string `json:"bundle"`
	}
	if err := json.Unmarshal(raw, &inventory); err != nil {
		t.Fatal(err)
	}
	for _, row := range inventory {
		t.Run(row.Bundle, func(t *testing.T) {
			path := "../../../.github/" + row.Bundle + "/plan.json"
			before, err := LoadPlanContext(t.Context(), path)
			if err != nil {
				t.Fatal(err)
			}
			if before.Exports != nil || before.Definition.Exports != nil {
				t.Fatal("RT6 fixture has exports")
			}
			base := &catalog.Stack{Catalog: before.CatalogSnapshot, Digest: before.CatalogDigest, Applied: before.AppliedOverlays}
			stacks := map[string]*catalog.Stack{}
			for _, build := range before.Builds {
				stacks[build.Name] = &catalog.Stack{Catalog: build.CatalogSnapshot, Digest: build.CatalogDigest, Applied: build.AppliedOverlays}
			}
			for _, output := range before.Definition.Outputs {
				if output.Derived != nil {
					continue
				}
				selections := nativeOutputSelections(output)
				stacks[output.Name] = stacks[selections[0].Name]
			}
			after, err := compileWithTargetStacksForExports(t.Context(), before.Definition, before.Environment, base, stacks, before.GeneratorVersion, CompileOptions{FetchExports: false}, before.DefinitionPath, before.EnvironmentPath, before.Composition, before.CatalogCandidates, before.RuntimeSourceCommit)
			if err != nil {
				t.Fatal(err)
			}
			after.RuntimeInputs = before.RuntimeInputs
			want, err := canonical.Marshal(before)
			if err != nil {
				t.Fatal(err)
			}
			got, err := canonical.Marshal(after)
			if err != nil || !bytes.Equal(want, got) {
				t.Fatalf("maintained no-export Plan bytes changed: %v", err)
			}
			oldDigest, err := before.Digest()
			if err != nil {
				t.Fatal(err)
			}
			newDigest, err := after.Digest()
			if err != nil || oldDigest != newDigest {
				t.Fatalf("maintained no-export Plan digest changed: %v", err)
			}
			if err := CheckGenerated(t.Context(), after, EngineGitHub, "../../.."); err != nil {
				t.Fatalf("maintained no-export workflow or Plan bytes changed: %v", err)
			}
		})
	}
}

func TestExportToolchainPreparationFromDisk(t *testing.T) {
	root, plan, _ := exportFactoryFixture(t)
	t.Chdir(root)
	raw, err := canonical.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("plan.json", raw, 0600); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadPlanContext(t.Context(), "plan.json")
	if err != nil {
		t.Fatal(err)
	}
	preparation, err := CompileLocalToolchainPreparation(t.Context(), loaded, nil, "amd64")
	if err != nil {
		t.Fatal(err)
	}
	candidate, _, err := preparation.substitute(t.Context(), localPreparationProbe)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(candidate.Exports[0].Spec.Data, plan.Exports[0].Spec.Data) {
		t.Fatal("disk toolchain replay changed export bytes")
	}
}

func TestExportCompileDefaultsToReuse(t *testing.T) {
	for _, tc := range []struct {
		name    string
		exports bool
		freeze  bool
		code    e.Code
	}{
		{"declared exports", true, false, e.CodePipelineDrift},
		{"no exports", false, false, ""},
		{"freeze exports without bundle", true, true, e.CodePipelineDrift},
		{"freeze no exports without bundle", false, true, e.CodeEngineCapability},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, plan, _ := exportFactoryFixture(t)
			if !tc.exports {
				plan.Definition.Exports = nil
				writeSnapshotFixtureDocument(t, root, snapshotDefinition, plan.Definition)
			}
			var err error
			if tc.freeze {
				_, err = FreezeRuntimeSources(t.Context(), root, snapshotDefinition, snapshotEnvironment, "export-test")
			} else {
				t.Chdir(root)
				_, err = CompileDocuments(t.Context(), snapshotDefinition, plan.Definition, snapshotEnvironment, plan.Environment, "export-test")
			}
			if tc.code != "" {
				assertFactoryErrorCode(t, err, tc.code)
			} else if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestExportDirectCompileReplay(t *testing.T) {
	root, baseline, _ := exportFactoryFixture(t)
	t.Chdir(root)
	stack, err := loadFactoryCatalogStack(t.Context(), snapshotDefinition, baseline.Definition.Catalog)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name    string
		compile func() (*Plan, error)
	}{
		{"documents", func() (*Plan, error) {
			return CompileDocuments(t.Context(), snapshotDefinition, baseline.Definition, snapshotEnvironment, baseline.Environment, "export-test", CompileOptions{Exports: baseline.Exports})
		}},
		{"resolved catalog", func() (*Plan, error) {
			selected := baseline.Definition.Clone()
			selected.Outputs = selected.Outputs[1:]
			return Compile(t.Context(), selected, baseline.Environment, stack, "export-test", CompileOptions{Exports: baseline.Exports})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			replay, err := tc.compile()
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(replay.Exports[0].Spec.Data, baseline.Exports[0].Spec.Data) {
				t.Fatal("direct replay changed export bytes")
			}
			if tc.name == "documents" {
				want, err := baseline.Digest()
				if err != nil {
					t.Fatal(err)
				}
				got, err := replay.Digest()
				if err != nil || got != want {
					t.Fatalf("document replay changed Plan identity: %v", err)
				}
			}
		})
	}
}

func TestExportToolchainPreparationVerifyCaptures(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*Plan)
	}{
		{"unchanged", func(*Plan) {}},
		{"different spec lock", func(plan *Plan) { plan.Exports[0].Spec.Commit = strings.Repeat("d", 40) }},
		{"different schema lock", func(plan *Plan) { plan.Exports[0].Schema.Commit = strings.Repeat("d", 40) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, plan, _ := exportFactoryFixture(t)
			preparation := &LocalToolchainPreparation{baseline: plan, exportCatalog: plan.exportCatalog}
			selected, _, err := preparation.substitute(t.Context(), localPreparationProbe)
			if err != nil {
				t.Fatal(err)
			}
			tc.mutate(selected)
			if err := selected.Validate(); err != nil {
				t.Fatalf("fixture must otherwise validate: %v", err)
			}
			err = preparation.Verify(t.Context(), selected, localPreparationProbe)
			if tc.name == "unchanged" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			assertFactoryErrorCode(t, err, e.CodeVerifyFailed)
			if !strings.Contains(err.Error(), "local toolchain preparation changed export captures") {
				t.Fatalf("wrong verification boundary: %v", err)
			}
		})
	}
}

func TestExportProgressReusesCommittedCaptures(t *testing.T) {
	for _, captured := range []bool{false, true} {
		for _, state := range []string{"unchanged", "changed lock", "missing Plan", "no exports"} {
			t.Run(fmt.Sprintf("captured=%t/%s", captured, state), func(t *testing.T) {
				root, plan := publishingExportFixture(t)
				plan.GeneratorVersion = "test (deadbeef)"
				if state == "no exports" {
					plan.Definition.Exports, plan.Exports = nil, nil
					writeSnapshotFixtureDocument(t, root, snapshotDefinition, plan.Definition)
					var err error
					plan, _, err = CaptureCompileFiles(t.Context(), root, snapshotDefinition, snapshotEnvironment, plan.GeneratorVersion)
					if err != nil {
						t.Fatal(err)
					}
				}
				if _, err := Generate(t.Context(), plan, EngineGitHub, root, false); err != nil {
					t.Fatal(err)
				}
				t.Chdir(root)
				if state == "changed lock" {
					lock := readExportFixtureLock(t, root)
					pin := lock.ExportFiles["install-spec"]
					pin.SHA256 = "sha256:" + strings.Repeat("d", 64)
					lock.ExportFiles["install-spec"] = pin
					writeExportFixtureLock(t, root, lock)
				}
				if state == "missing Plan" || state == "no exports" {
					if err := os.Rename(FactoryPlanPath, "saved-plan.json"); err != nil {
						t.Fatal(err)
					}
				}
				var monitor *progress.Monitor
				var err error
				if captured {
					t.Chdir(t.TempDir())
					monitor, err = CaptureCompileFilesProgress(t.Context(), root, snapshotDefinition, snapshotEnvironment, plan.GeneratorVersion)
				} else {
					monitor, err = CompileDocumentsProgress(t.Context(), snapshotDefinition, plan.Definition, snapshotEnvironment, plan.Environment, plan.GeneratorVersion)
				}
				if state == "changed lock" || state == "missing Plan" {
					assertFactoryErrorCode(t, err, e.CodePipelineDrift)
					if monitor != nil {
						t.Fatal("changed export lock returned progress")
					}
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				want, err := plan.Digest()
				if err != nil || monitor.Snapshot().PlanDigest != want {
					t.Fatalf("progress changed export Plan identity: %v", err)
				}
			})
		}
	}
}

func TestExportProgressReusesEngineBundle(t *testing.T) {
	for _, engine := range []string{EngineGitLab, EngineTekton} {
		for _, captured := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/captured=%t", engine, captured), func(t *testing.T) {
				if engine == EngineTekton {
					t.Skip("snapshot fixture lacks the pinned cosign tool required by Tekton signed publication")
				}
				root, definition, environment := snapshotFixture(t)
				addExportFixtureSource(t, root)
				capture := addExportFixturePins(t, root, "install")
				definition.Exports = []authored.Export{{Name: "install", Spec: authored.ExportFileRef{Pin: "install-spec"}}}
				environment.RunsOn = ""
				environment.GitLab = &authored.GitLab{APIURL: "https://gitlab.example.com/api/v4", ProjectID: 123, APIReadCredentialRef: "gitlab:NVKR_API_READ", APIReadCredentialKind: "private-token", Runners: map[string]authored.GitLabRunner{"linux/amd64": {Tags: []string{"runner: native"}, BootstrapImage: "registry.example.com/go@sha256:" + strings.Repeat("a", 64)}}}
				writeSnapshotFixtureDocument(t, root, snapshotDefinition, definition)
				writeSnapshotFixtureDocument(t, root, snapshotEnvironment, environment)
				plan, _, err := CaptureCompileFiles(t.Context(), root, snapshotDefinition, snapshotEnvironment, "test (deadbeef)", CompileOptions{Exports: []ExportPlan{capture}})
				if err != nil {
					t.Fatal(err)
				}
				writeSnapshotFixtureFile(t, root, authored.GitLabDefaultCIConfigPath, []byte(gitlabTestSingleRoot))
				if err := AdmitGitLabRoot(t.Context(), plan, root); err != nil {
					t.Fatal(err)
				}
				// Persist only captures for this compiler/progress replay contract.
				writeSnapshotFixtureDocument(t, root, GitLabPlanPath, plan)
				var monitor *progress.Monitor
				if captured {
					t.Chdir(t.TempDir())
					monitor, err = CaptureCompileFilesProgress(t.Context(), root, snapshotDefinition, snapshotEnvironment, plan.GeneratorVersion)
				} else {
					t.Chdir(root)
					monitor, err = CompileDocumentsProgress(t.Context(), snapshotDefinition, definition, snapshotEnvironment, environment, plan.GeneratorVersion)
				}
				if err != nil {
					t.Fatal(err)
				}
				want, err := plan.Digest()
				if err != nil || monitor.Snapshot().PlanDigest != want {
					t.Fatalf("progress changed export Plan identity: %v", err)
				}
			})
		}
	}
}

func TestReleaseExportLoopbackPushRoute(t *testing.T) {
	for _, tc := range []struct {
		name, host      string
		anonymous, want bool
	}{
		{"localhost", "localhost:5000", true, true},
		{"IPv4 loopback", net.JoinHostPort(net.IPv4(127, 0, 0, 1).String(), "5000"), true, true},
		{"IPv6 loopback", net.JoinHostPort(net.IPv6loopback.String(), "5000"), true, true},
		{"authenticated localhost", "localhost:5000", false, false},
		{"authenticated loopback", net.JoinHostPort(net.IPv4(127, 0, 0, 1).String(), "5000"), false, false},
		{"non-loopback address", net.JoinHostPort(net.IPv4(192, 0, 2, 1).String(), "5000"), true, false},
		{"non-loopback name", "registry.example:5000", true, false},
		{"localhost suffix", "localhost.example:5000", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := authored.Environment{Signing: cosignSigningProfile(), Publication: &authored.Publication{
				RepositoryPrefix: tc.host + "/project", PlainHTTP: true, Anonymous: tc.anonymous,
			}}
			if got := releaseExportPushRoute(env); got != tc.want {
				t.Fatalf("route=%t want=%t", got, tc.want)
			}
			push := true
			got, err := effectiveExportPush([]authored.Export{{Name: "install", Push: &push}}, env)
			if !tc.want {
				assertFactoryErrorCode(t, err, e.CodeEngineCapability)
				return
			}
			if err != nil || !got["install"] {
				t.Fatalf("push=%v error=%v", got, err)
			}
		})
	}
}
