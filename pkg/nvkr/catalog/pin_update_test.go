// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package catalog

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func pinFixtureDigest(value string) string {
	return fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(value)))
}

func sourceUpdateFixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	registry := "apiVersion: nvkr.dev/catalog/v3\nkind: SourceBuildRegistry\nsources:\n  source: {repo: https://example.invalid/source, constraint: 1.x}\n  second: {repo: https://example.invalid/second, constraint: 1.x}\ncomponents:\n  excluded: {platforms: [linux/amd64], fromSource: false, exclusionReason: fixture}\n"
	if err := os.WriteFile(filepath.Join(dir, RegistryFile), []byte(registry), 0o600); err != nil {
		t.Fatal(err)
	}
	lock, err := LoadLockContext(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"source", "second"} {
		lock.Pins[name] = sourceUpdatePin("v1.0.0")
	}
	if err := WriteLockContext(t.Context(), dir, lock); err != nil {
		t.Fatal(err)
	}
	return dir
}

func sourceUpdatePin(tag string) Pin {
	return Pin{Tag: tag, Commit: strings.Repeat("a", 40), TreeHash: strings.Repeat("b", 40), SourceDateEpoch: 1733939955}
}

func readPinFixtureLock(t *testing.T, dir string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, LockFile))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestSourcePinUpdateTransaction(t *testing.T) {
	for _, tc := range []struct {
		name    string
		request SourcePinRequest
		code    e.Code
		changed int
		write   bool
	}{
		{name: "explicit unchanged", request: SourcePinRequest{Sources: []string{"source"}, Tag: "v1.0.0"}},
		{name: "unchanged check", request: SourcePinRequest{Sources: []string{"source"}, Tag: "v1.0.0", Check: true}},
		{name: "explicit changed", request: SourcePinRequest{Sources: []string{"source"}, Tag: "v1.1.0"}, changed: 1, write: true},
		{name: "newest default", request: SourcePinRequest{Sources: []string{"source"}}, changed: 1, write: true},
		{name: "all check", request: SourcePinRequest{Bump: true, All: true, Check: true}, changed: 2, code: e.CodeDiff},
		{name: "selected overrides all", request: SourcePinRequest{Sources: []string{"source"}, Bump: true, All: true}, changed: 1, write: true},
		{name: "missing pin selection", code: e.CodeUnsupported},
		{name: "missing bump selection", request: SourcePinRequest{Bump: true}, code: e.CodeUnsupported},
		{name: "unknown source", request: SourcePinRequest{Sources: []string{"absent"}}, code: e.CodeInvalidCatalog},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := sourceUpdateFixture(t)
			before := readPinFixtureLock(t, dir)
			request := tc.request
			request.Directory = dir
			update, err := updateSourcePins(t.Context(), request,
				func(context.Context, string) ([]string, error) { return []string{"v1.0.0", "v1.1.0"}, nil },
				func(_ context.Context, _ Source, tag string) (Pin, error) { return sourceUpdatePin(tag), nil })
			if tc.code != "" {
				assertCatalogContractCode(t, err, tc.code)
			} else if err != nil {
				t.Fatal(err)
			}
			if update.Changed != tc.changed || bytes.Equal(before, readPinFixtureLock(t, dir)) == tc.write {
				t.Fatalf("update=%+v, lock changed=%v", update, !bytes.Equal(before, readPinFixtureLock(t, dir)))
			}
			if tc.request.All && len(tc.request.Sources) == 0 && len(update.Pins) == 2 && update.Pins[0].Name != "second" {
				t.Fatal("all-source order is not sorted")
			}
		})
	}
}

func TestSourcePinUpdatePreservesSequentialFailureWithoutPartialCommit(t *testing.T) {
	for _, names := range [][]string{{"source", "absent"}, {"absent", "source"}, {"source", "second"}} {
		t.Run(strings.Join(names, "-"), func(t *testing.T) {
			dir := sourceUpdateFixture(t)
			before := readPinFixtureLock(t, dir)
			var calls []string
			update, err := updateSourcePins(t.Context(), SourcePinRequest{Directory: dir, Sources: names, Bump: true},
				func(_ context.Context, repo string) ([]string, error) {
					calls = append(calls, repo)
					if strings.HasSuffix(repo, "second") {
						return nil, e.New(e.CodeFetchFailed, "upstream unavailable")
					}
					return []string{"v1.1.0"}, nil
				},
				func(_ context.Context, _ Source, tag string) (Pin, error) { return sourceUpdatePin(tag), nil })
			code := e.CodeInvalidCatalog
			if names[1] == "second" {
				code = e.CodeFetchFailed
			}
			assertCatalogContractCode(t, err, code)
			wantCalls := []string(nil)
			wantChanges := 0
			if names[0] == "source" {
				wantCalls = []string{"https://example.invalid/source"}
				wantChanges = 1
			}
			if names[1] == "second" {
				wantCalls = append(wantCalls, "https://example.invalid/second")
			}
			if !reflect.DeepEqual(calls, wantCalls) || update.Changed != wantChanges || !bytes.Equal(before, readPinFixtureLock(t, dir)) {
				t.Fatalf("calls=%v update=%+v", calls, update)
			}
		})
	}
}

func TestSourcePinUpdateRetainsSnapshotAcrossResolution(t *testing.T) {
	dir := sourceUpdateFixture(t)
	_, err := updateSourcePins(t.Context(), SourcePinRequest{Directory: dir, Sources: []string{"source"}, Tag: "v1.1.0"}, nil,
		func(_ context.Context, _ Source, tag string) (Pin, error) {
			concurrent, loadErr := LoadLockContext(t.Context(), dir)
			if loadErr != nil {
				t.Fatal(loadErr)
			}
			concurrent.Pins["second"] = sourceUpdatePin("v1.2.0")
			if writeErr := WriteLockContext(t.Context(), dir, concurrent); writeErr != nil {
				t.Fatal(writeErr)
			}
			return sourceUpdatePin(tag), nil
		})
	assertCatalogContractCode(t, err, e.CodeWriteConflict)
	lock, err := LoadLockContext(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if lock.Pins["source"].Tag != "v1.0.0" || lock.Pins["second"].Tag != "v1.2.0" {
		t.Fatalf("lock=%+v", lock.Pins)
	}
}

const sourceExportDeclarations = `exportFiles:
  spec: {source: source, path: config/export.yaml}
  schema: {source: source, path: config/schema.json}
`

func sourceExportRepository(t *testing.T) (string, Pin, func(...string) string) {
	t.Helper()
	repo, pin, run := pinTreeFixture(t, map[string][]byte{
		"config/export.yaml": []byte("spec v1\n"),
		"config/schema.json": []byte("{}\n"),
	})
	run("tag", "v1.0.0")
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "url."+repo+".insteadOf")
	t.Setenv("GIT_CONFIG_VALUE_0", "https://example.invalid/source")
	return repo, pin, run
}

func addSourceExportDeclarations(t *testing.T, dir, declarations string) {
	t.Helper()
	name := filepath.Join(dir, RegistryFile)
	raw, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, append(raw, []byte(declarations)...), 0o600); err != nil {
		t.Fatal(err)
	}
}

func assertSourceExports(t *testing.T, lock *PinLock, commit, spec string) {
	t.Helper()
	if lock.Pins["source"].Commit != commit || len(lock.ExportFiles) != 2 {
		t.Fatalf("source/export pins: %+v / %+v", lock.Pins["source"], lock.ExportFiles)
	}
	for name, content := range map[string]string{"spec": spec, "schema": "{}\n"} {
		path := "config/export.yaml"
		if name == "schema" {
			path = "config/schema.json"
		}
		want := ExportFilePin{Type: "export-file/v1", Source: "source", Commit: commit, Path: path, SHA256: pinFixtureDigest(content)}
		if got := lock.ExportFiles[name]; got != want {
			t.Fatalf("export %s = %+v, want %+v", name, got, want)
		}
	}
}

func TestSourcePinUpdateExportFilesIntegration(t *testing.T) {
	repo, first, run := sourceExportRepository(t)
	if err := os.WriteFile(filepath.Join(repo, "config/export.yaml"), []byte("spec v2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run("add", "config/export.yaml")
	run("-c", "commit.gpgsign=false", "commit", "-q", "-m", "change export fixture")
	second := run("rev-parse", "HEAD")
	run("tag", "v1.1.0")
	dir := sourceUpdateFixture(t)
	addSourceExportDeclarations(t, dir, sourceExportDeclarations)
	for _, tc := range []struct {
		name, tag, commit, spec string
		bump, check, prepare    bool
		changed                 int
		code                    e.Code
	}{
		{name: "pin both files", tag: "v1.0.0", commit: first.Commit, spec: "spec v1\n", changed: 3},
		{name: "unchanged pin", tag: "v1.0.0", commit: first.Commit, spec: "spec v1\n"},
		{name: "changed check", tag: "v1.1.0", commit: second, spec: "spec v2\n", check: true, changed: 3, code: e.CodeDiff},
		{name: "pin advances both commits", tag: "v1.1.0", commit: second, spec: "spec v2\n", changed: 3},
		{name: "unchanged bump", bump: true, commit: second, spec: "spec v2\n"},
		{name: "select earlier tag", tag: "v1.0.0", commit: first.Commit, spec: "spec v1\n", changed: 3},
		{name: "bump advances both commits", bump: true, commit: second, spec: "spec v2\n", changed: 3},
		{name: "prepare retains exports", tag: "v1.0.0", commit: first.Commit, spec: "spec v1\n", prepare: true, changed: 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := readPinFixtureLock(t, dir)
			beforeLock, err := decodePinLock(before, "before")
			if err != nil {
				t.Fatal(err)
			}
			request := SourcePinRequest{Directory: dir, Sources: []string{"source"}, Tag: tc.tag, Bump: tc.bump, Check: tc.check}
			var update SourcePinUpdate
			var candidate *PinLock
			if tc.prepare {
				var prepared *PreparedSourcePins
				prepared, update, err = PrepareSourcePins(t.Context(), request)
				if err != nil {
					t.Fatal(err)
				}
				candidate, err = decodePinLock(prepared.CandidateBytes(), "prepared")
			} else {
				update, err = UpdateSourcePins(t.Context(), request)
			}
			if codeOf(err) != tc.code {
				t.Fatalf("update: %v, want %s", err, tc.code)
			}
			if update.Changed != tc.changed || len(update.Exports) != 2 || update.Exports[0].Name != "schema" || update.Exports[1].Name != "spec" {
				t.Fatalf("changes: %+v", update)
			}
			for _, change := range update.Exports {
				if change.Before != beforeLock.ExportFiles[change.Name] || change.Changed != (tc.changed != 0) {
					t.Fatalf("export change: %+v", change)
				}
			}
			after := readPinFixtureLock(t, dir)
			withheld := tc.check || tc.prepare || tc.changed == 0
			if bytes.Equal(before, after) != withheld {
				t.Fatal("lock bytes disagree with check, prepare or no-op handling")
			}
			if tc.check {
				// Check-mode descriptions still contain the complete candidate.
				for _, change := range update.Exports {
					beforeLock.ExportFiles[change.Name] = change.After
				}
				beforeLock.Pins["source"] = update.Pins[0].After
				candidate = beforeLock
			} else if !tc.prepare {
				candidate, err = LoadLockContext(t.Context(), dir)
				if err != nil {
					t.Fatal(err)
				}
			}
			assertSourceExports(t, candidate, tc.commit, tc.spec)
		})
	}
}

func TestSourcePinUpdateAdoptsExportDeclarations(t *testing.T) {
	_, pin, _ := sourceExportRepository(t)
	for _, bump := range []bool{false, true} {
		t.Run(fmt.Sprintf("bump=%t", bump), func(t *testing.T) {
			dir := sourceUpdateFixture(t)
			request := SourcePinRequest{Directory: dir, Sources: []string{"source"}, Commit: pin.Commit}
			if bump {
				request.Commit, request.Tag = "", "v1.0.0"
			}
			initial, err := UpdateSourcePins(t.Context(), request)
			if err != nil {
				t.Fatal(err)
			}
			wire, err := json.Marshal(initial)
			if err != nil || bytes.Contains(wire, []byte(`"Exports"`)) || bytes.Contains(readPinFixtureLock(t, dir), []byte("exportFiles:")) {
				t.Fatalf("empty exports changed legacy JSON or lock shape: %s, %v", wire, err)
			}
			addSourceExportDeclarations(t, dir, sourceExportDeclarations)
			request.Bump = bump
			if bump {
				request.Tag = ""
			}
			update, err := UpdateSourcePins(t.Context(), request)
			if err != nil {
				t.Fatal(err)
			}
			if update.Changed != 2 || update.Pins[0].Changed || len(update.Exports) != 2 {
				t.Fatalf("declaration adoption: %+v", update)
			}
			lock, err := LoadLockContext(t.Context(), dir)
			if err != nil {
				t.Fatal(err)
			}
			assertSourceExports(t, lock, pin.Commit, "spec v1\n")
			// Only a file pin differs: --check must count it without a source change.
			wrong := lock.ExportFiles["spec"]
			wrong.SHA256 = pinFixtureDigest("stale bytes")
			lock.ExportFiles["spec"] = wrong
			if err := WriteLockContext(t.Context(), dir, lock); err != nil {
				t.Fatal(err)
			}
			before := readPinFixtureLock(t, dir)
			request.Check = true
			update, err = UpdateSourcePins(t.Context(), request)
			assertCatalogContractCode(t, err, e.CodeDiff)
			if update.Changed != 1 || update.Pins[0].Changed || len(update.Exports) != 2 || update.Exports[0].Changed || !update.Exports[1].Changed || !bytes.Equal(before, readPinFixtureLock(t, dir)) {
				t.Fatalf("export-only check: %+v", update)
			}
		})
	}
}

func TestSourcePinUpdateMissingExportWritesNothing(t *testing.T) {
	_, pin, _ := sourceExportRepository(t)
	for _, existing := range []bool{false, true} {
		t.Run(fmt.Sprintf("existing-lock=%t", existing), func(t *testing.T) {
			dir := t.TempDir()
			registry := strings.ReplaceAll(lockTestRegistry, "s: {repo: https://github.com/example/source}", "source: {repo: https://example.invalid/source}")
			if err := os.WriteFile(filepath.Join(dir, RegistryFile), []byte(registry), 0o600); err != nil {
				t.Fatal(err)
			}
			request := SourcePinRequest{Directory: dir, Sources: []string{"source"}, Commit: pin.Commit}
			var before []byte
			if existing {
				if _, err := UpdateSourcePins(t.Context(), request); err != nil {
					t.Fatal(err)
				}
				before = readPinFixtureLock(t, dir)
			}
			addSourceExportDeclarations(t, dir, sourceExportDeclarations+"  z-missing: {source: source, path: absent.yaml}\n")
			_, err := UpdateSourcePins(t.Context(), request)
			assertCatalogContractCode(t, err, e.CodeInvalidCatalog)
			if !strings.Contains(err.Error(), `export file "z-missing"`) {
				t.Fatalf("missing export context: %v", err)
			}
			after, err := os.ReadFile(filepath.Join(dir, LockFile))
			if existing {
				if err != nil || !bytes.Equal(before, after) {
					t.Fatalf("failed update changed lock: %v", err)
				}
			} else if !os.IsNotExist(err) {
				t.Fatalf("failed update created a lock: %v", err)
			}
		})
	}
}

func TestSourcePinUpdateReconcilesExportDeclarations(t *testing.T) {
	sourceExportRepository(t)
	for _, tc := range []struct {
		name, initial, declarations string
		removed, added              []string
	}{
		{"rename", sourceExportDeclarations, strings.ReplaceAll(sourceExportDeclarations, "  spec:", "  renamed:"), []string{"spec"}, []string{"renamed"}},
		{"remove last", "exportFiles:\n  spec: {source: source, path: config/export.yaml}\n", "", []string{"spec"}, nil},
		{"remove all", sourceExportDeclarations, "", []string{"schema", "spec"}, nil},
	} {
		for _, check := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/check=%t", tc.name, check), func(t *testing.T) {
				dir := sourceUpdateFixture(t)
				request := SourcePinRequest{Directory: dir, Sources: []string{"source"}, Tag: "v1.0.0"}
				if _, err := UpdateSourcePins(t.Context(), request); err != nil {
					t.Fatal(err)
				}
				legacy := readPinFixtureLock(t, dir)
				registryPath := filepath.Join(dir, RegistryFile)
				registry, err := os.ReadFile(registryPath)
				if err != nil {
					t.Fatal(err)
				}
				addSourceExportDeclarations(t, dir, tc.initial)
				if _, err := UpdateSourcePins(t.Context(), request); err != nil {
					t.Fatal(err)
				}
				before := readPinFixtureLock(t, dir)
				beforeLock, err := LoadLockContext(t.Context(), dir)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(registryPath, append(registry, []byte(tc.declarations)...), 0o600); err != nil {
					t.Fatal(err)
				}
				request.Check = check
				update, err := UpdateSourcePins(t.Context(), request)
				if check {
					assertCatalogContractCode(t, err, e.CodeDiff)
				} else if err != nil {
					t.Fatal(err)
				}
				if update.Changed != len(tc.removed)+len(tc.added) || len(update.Pins) != 1 || update.Pins[0].Changed {
					t.Fatalf("reconciliation changes: %+v", update)
				}
				changes := make(map[string]ExportFilePinChange)
				for _, change := range update.Exports {
					if _, duplicate := changes[change.Name]; duplicate {
						t.Fatalf("duplicate change: %+v", change)
					}
					changes[change.Name] = change
				}
				for _, name := range tc.removed {
					want := ExportFilePinChange{Name: name, Before: beforeLock.ExportFiles[name], Changed: true}
					if got := changes[name]; got != want {
						t.Fatalf("removal = %+v, want %+v", got, want)
					}
				}
				for _, name := range tc.added {
					want := ExportFilePinChange{Name: name, After: beforeLock.ExportFiles["spec"], Changed: true}
					if got := changes[name]; got != want {
						t.Fatalf("addition = %+v, want %+v", got, want)
					}
				}
				after := readPinFixtureLock(t, dir)
				if check {
					if !bytes.Equal(before, after) {
						t.Fatal("check changed lock bytes")
					}
					return
				}
				lock, err := LoadLockContext(t.Context(), dir)
				if err != nil {
					t.Fatal(err)
				}
				for _, name := range tc.removed {
					if _, exists := lock.ExportFiles[name]; exists {
						t.Fatalf("orphan %s survived", name)
					}
				}
				for _, name := range tc.added {
					if lock.ExportFiles[name] != beforeLock.ExportFiles["spec"] {
						t.Fatalf("new declaration %s missing from atomic update", name)
					}
				}
				if tc.declarations == "" && (lock.ExportFiles != nil || bytes.Contains(after, []byte("exportFiles:")) || !bytes.Equal(legacy, after)) {
					t.Fatal("removing all declarations did not restore legacy lock bytes")
				}
			})
		}
	}
}

func TestSourcePinUpdateExportPinSetSourceOwnership(t *testing.T) {
	// Three independent local repositories exercise the normal apply recursion,
	// including a member that is a declared source rather than an artifact.
	type revision struct{ commit, content string }
	revisions := make(map[string]map[string]revision)
	runs := make(map[string]func(...string) string)
	repos := make(map[string]string)
	for _, source := range []string{"parent", "member", "unrelated"} {
		files := map[string][]byte{"export.yaml": []byte(source + " v1\n")}
		if source == "parent" {
			files["versions.yaml"] = []byte("member: 1.0.0\n")
		}
		repo, pin, run := pinTreeFixture(t, files)
		tag := "v1.0.0"
		if source == "member" {
			tag = "1.0.0" // pin-set members use the version declared by the parent
		}
		run("tag", tag)
		repos[source], runs[source] = repo, run
		revisions[source] = map[string]revision{"v1.0.0": {pin.Commit, source + " v1\n"}}
	}
	t.Setenv("GIT_CONFIG_COUNT", "3")
	for i, source := range []string{"parent", "member", "unrelated"} {
		t.Setenv(fmt.Sprintf("GIT_CONFIG_KEY_%d", i), "url."+repos[source]+".insteadOf")
		t.Setenv(fmt.Sprintf("GIT_CONFIG_VALUE_%d", i), "https://example.invalid/"+source)
	}
	dir := t.TempDir()
	registry := `apiVersion: nvkr.dev/catalog/v3
kind: SourceBuildRegistry
sources:
  parent:
    repo: https://example.invalid/parent
    constraint: 1.x
    pinSet:
      file: versions.yaml
      members:
        member: {source: member, path: member}
  member: {repo: https://example.invalid/member, pinnedBy: parent}
  unrelated: {repo: https://example.invalid/unrelated, constraint: 1.x}
components:
  excluded: {platforms: [linux/amd64], fromSource: false, exclusionReason: fixture}
exportFiles:
  parent-export: {source: parent, path: export.yaml}
  member-export: {source: member, path: export.yaml}
  unrelated-export: {source: unrelated, path: export.yaml}
`
	if err := os.WriteFile(filepath.Join(dir, RegistryFile), []byte(registry), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := UpdateSourcePins(t.Context(), SourcePinRequest{Directory: dir, Bump: true, All: true}); err != nil {
		t.Fatal(err)
	}
	for _, source := range []string{"parent", "member", "unrelated"} {
		content := source + " v2\n"
		if err := os.WriteFile(filepath.Join(repos[source], "export.yaml"), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if source == "parent" {
			if err := os.WriteFile(filepath.Join(repos[source], "versions.yaml"), []byte("member: 1.1.0\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		run := runs[source]
		run("add", ".")
		run("-c", "commit.gpgsign=false", "commit", "-q", "-m", "advance local export fixture")
		tag := "v1.1.0"
		if source == "member" {
			tag = "1.1.0"
		}
		run("tag", tag)
		revisions[source]["v1.1.0"] = revision{run("rev-parse", "HEAD"), content}
	}
	for _, tc := range []struct {
		name, source, tag, parentVersion, unrelatedVersion string
		bump                                               bool
	}{
		{"pin parent", "parent", "v1.1.0", "v1.1.0", "v1.0.0", false},
		{"reset parent", "parent", "v1.0.0", "v1.0.0", "v1.0.0", false},
		{"bump parent", "parent", "", "v1.1.0", "v1.0.0", true},
		{"bump unrelated", "unrelated", "", "v1.1.0", "v1.1.0", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before, err := LoadLockContext(t.Context(), dir)
			if err != nil {
				t.Fatal(err)
			}
			update, err := UpdateSourcePins(t.Context(), SourcePinRequest{Directory: dir, Sources: []string{tc.source}, Tag: tc.tag, Bump: tc.bump})
			if err != nil {
				t.Fatal(err)
			}
			lock, err := LoadLockContext(t.Context(), dir)
			if err != nil {
				t.Fatal(err)
			}
			selected := map[string]bool{tc.source: true}
			if tc.source == "parent" {
				selected["member"] = true
			}
			if len(update.Exports) != len(selected) || len(update.Pins) != len(selected) || update.Changed != 2*len(selected) {
				t.Fatalf("wrong update scope: %+v", update)
			}
			for source, version := range map[string]string{"parent": tc.parentVersion, "member": tc.parentVersion, "unrelated": tc.unrelatedVersion} {
				rev := revisions[source][version]
				want := ExportFilePin{Type: "export-file/v1", Source: source, Commit: rev.commit, Path: "export.yaml", SHA256: pinFixtureDigest(rev.content)}
				wantTag := version
				if source == "member" {
					wantTag = strings.TrimPrefix(version, "v")
				}
				if lock.Pins[source].Commit != rev.commit || lock.Pins[source].Tag != wantTag || lock.ExportFiles[source+"-export"] != want {
					t.Fatalf("%s source/export = %+v / %+v, want %s / %+v", source, lock.Pins[source], lock.ExportFiles[source+"-export"], version, want)
				}
				if !selected[source] {
					oldBytes, err := json.Marshal(before.ExportFiles[source+"-export"])
					if err != nil {
						t.Fatal(err)
					}
					newBytes, err := json.Marshal(lock.ExportFiles[source+"-export"])
					if err != nil || !bytes.Equal(oldBytes, newBytes) {
						t.Fatalf("unselected %s export changed: %s -> %s (%v)", source, oldBytes, newBytes, err)
					}
				}
			}
			if got, want := lock.Pins["member"].DerivedFrom, "parent@"+lock.Pins["parent"].Commit; got != want {
				t.Fatalf("member provenance = %s, want %s", got, want)
			}
		})
	}
}

func artifactUpdateFixture(t *testing.T, url, digest string, platforms ...string) string {
	t.Helper()
	dir := t.TempDir()
	if len(platforms) == 0 {
		platforms = []string{"linux/amd64", "linux/arm64"}
	}
	registry := fmt.Sprintf("apiVersion: nvkr.dev/catalog/v3\nkind: SourceBuildRegistry\nsources:\n  source: {repo: https://example.invalid/source}\ncomponents:\n  tool:\n    platforms: [%s]\n    source: source\n    outputType: raw\n    prebuilt:\n      url: %s\n      evidence: {none: true}\n", strings.Join(platforms, ", "), url)
	lock := fmt.Sprintf("apiVersion: nvkr.dev/lock/v1\nkind: PinLock\npins:\n  source: {tag: v1.2.3, commit: %s, treeHash: %s, sourceDateEpoch: 1733939955}\nartifacts:\n  tool: {tag: v1.2.3, digests: {amd64: %s, arm64: %s}}\n", strings.Repeat("a", 40), strings.Repeat("b", 40), digest, digest)
	for name, raw := range map[string]string{RegistryFile: registry, LockFile: lock} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestArtifactPinUpdatePreservesNoOpBytes(t *testing.T) {
	want := pinFixtureDigest("artifact payload")
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(strings.TrimPrefix(want, "sha256:")))
	}))
	defer server.Close()
	original := http.DefaultTransport
	http.DefaultTransport = server.Client().Transport
	t.Cleanup(func() { http.DefaultTransport = original })
	dir := artifactUpdateFixture(t, server.URL+"/tool-{{.Arch}}", "sha256:"+strings.Repeat("a", 64))
	for _, tc := range []struct {
		name    string
		request ArtifactPinRequest
		changed int
	}{{"all", ArtifactPinRequest{All: true}, 1}, {"selected no-op", ArtifactPinRequest{Components: []string{"tool"}}, 0}} {
		t.Run(tc.name, func(t *testing.T) {
			before := readPinFixtureLock(t, dir)
			request := tc.request
			request.Directory = dir
			update, err := UpdateArtifactPins(t.Context(), request)
			if err != nil {
				t.Fatal(err)
			}
			if update.Changed != tc.changed || len(update.Pins) != 1 || update.Pins[0].After.Digests["amd64"] != want || update.Pins[0].After.Digests["arm64"] != want {
				t.Fatalf("update=%+v", update)
			}
			if tc.changed == 0 && !bytes.Equal(before, readPinFixtureLock(t, dir)) {
				t.Fatal("no-op changed lock bytes")
			}
		})
	}
}

func TestArtifactPinUpdateAdmitsSelectionBeforeNetwork(t *testing.T) {
	for _, tc := range []struct {
		name    string
		request ArtifactPinRequest
		code    e.Code
	}{
		{"architecture subset", ArtifactPinRequest{Components: []string{"tool"}, Architectures: []string{"amd64"}}, e.CodeUsage},
		{"duplicate architecture", ArtifactPinRequest{Components: []string{"tool"}, Architectures: []string{"amd64", "arm64", "arm64"}}, e.CodeUsage},
		{"unsupported architecture", ArtifactPinRequest{Components: []string{"tool"}, Architectures: []string{"amd64", "s390x"}}, e.CodeUsage},
		{"unknown component", ArtifactPinRequest{Components: []string{"tool", "absent"}}, e.CodeInvalidCatalog},
		{"unknown with all", ArtifactPinRequest{All: true, Components: []string{"absent"}}, e.CodeInvalidCatalog},
		{"duplicate component", ArtifactPinRequest{Components: []string{"tool", "tool"}}, e.CodeUsage},
		{"no selection", ArtifactPinRequest{}, e.CodeUnsupported},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			server := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls++ }))
			defer server.Close()
			original := http.DefaultTransport
			http.DefaultTransport = server.Client().Transport
			t.Cleanup(func() { http.DefaultTransport = original })
			dir := artifactUpdateFixture(t, server.URL+"/tool-{{.Arch}}", "sha256:"+strings.Repeat("a", 64))
			before := readPinFixtureLock(t, dir)
			request := tc.request
			request.Directory = dir
			update, err := UpdateArtifactPins(t.Context(), request)
			assertCatalogContractCode(t, err, tc.code)
			if calls != 0 || len(update.Pins) != 0 || !bytes.Equal(before, readPinFixtureLock(t, dir)) {
				t.Fatal("invalid request caused work")
			}
		})
	}
}

func TestPinUpdateCanceledBeforeCatalogIO(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := UpdateSourcePins(ctx, SourcePinRequest{Directory: "does-not-exist", Sources: []string{"source"}})
	assertCatalogContractCode(t, err, e.CodeTimeout)
	_, err = UpdateArtifactPins(ctx, ArtifactPinRequest{Directory: "does-not-exist", All: true})
	assertCatalogContractCode(t, err, e.CodeTimeout)
}

func TestArtifactPinUpdateArchitectureOrder(t *testing.T) {
	var calls atomic.Int32
	want := pinFixtureDigest("artifact payload")
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		_, _ = w.Write([]byte(strings.TrimPrefix(want, "sha256:")))
	}))
	defer server.Close()
	original := http.DefaultTransport
	http.DefaultTransport = server.Client().Transport
	t.Cleanup(func() { http.DefaultTransport = original })
	for _, platforms := range [][]string{{"linux/amd64", "linux/arm64"}, {"linux/arm64", "linux/amd64"}} {
		for _, arches := range [][]string{{"amd64", "arm64"}, {"arm64", "amd64"}} {
			t.Run(strings.Join(platforms, "-")+"/"+strings.Join(arches, "-"), func(t *testing.T) {
				dir := artifactUpdateFixture(t, server.URL+"/tool-{{.Arch}}", "sha256:"+strings.Repeat("a", 64), platforms...)
				lockBefore := readPinFixtureLock(t, dir)
				calls.Store(0)
				before := append([]string(nil), arches...)
				update, err := UpdateArtifactPins(t.Context(), ArtifactPinRequest{Directory: dir, Components: []string{"tool"}, Architectures: arches})
				if platforms[0] == "linux/arm64" {
					assertCatalogContractCode(t, err, e.CodeInvalidCatalog)
					if calls.Load() != 0 || len(update.Pins) != 0 || !bytes.Equal(lockBefore, readPinFixtureLock(t, dir)) {
						t.Fatal("unsorted catalog caused network or lock mutation")
					}
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				lock, err := LoadLockContext(t.Context(), dir)
				if err != nil {
					t.Fatal(err)
				}
				if update.Changed != 1 || !reflect.DeepEqual(lock.Artifacts["tool"].Digests, map[string]string{"amd64": want, "arm64": want}) {
					t.Fatalf("update=%+v, persisted pins=%+v", update, lock.Artifacts)
				}
				if !reflect.DeepEqual(arches, before) {
					t.Fatal("request architecture order mutated")
				}
			})
		}
	}
}
