// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package catalog

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func exportPinFixture() ExportFilePin {
	return ExportFilePin{Type: "export-file/v1", Source: "s", Commit: strings.Repeat("a", 40), Path: "config/export.yaml", SHA256: "sha256:" + strings.Repeat("a", 64)}
}

func exportLockFixture() *PinLock {
	return &PinLock{APIVersion: lockAPIVersion, Kind: lockKind, Pins: map[string]Pin{"s": lockPin("v1.0.0", "a", 1)}, ExportFiles: map[string]ExportFilePin{"spec": exportPinFixture()}}
}

func TestExportFileRegistryDeclarations(t *testing.T) {
	for _, tc := range []struct {
		name, declaration string
		code              e.Code
	}{
		{"valid", "spec: {source: s, path: config/export.yaml}", ""},
		{"valid separators", "a.b_c-1: {source: s, path: config/export.yaml}", ""},
		{"unknown source", "spec: {source: missing, path: export.yaml}", e.CodeInvalidCatalog},
		{"unsafe path", "spec: {source: s, path: ../export.yaml}", e.CodeInvalidCatalog},
		{"missing path", "spec: {source: s}", e.CodeInvalidCatalog},
		{"missing source", "spec: {path: export.yaml}", e.CodeInvalidCatalog},
		{"empty name", "'': {source: s, path: export.yaml}", e.CodeInvalidCatalog},
		{"untrimmed name", "' spec ': {source: s, path: export.yaml}", e.CodeInvalidCatalog},
		{"uppercase name", "Spec: {source: s, path: export.yaml}", e.CodeInvalidCatalog},
		{"leading separator", "-spec: {source: s, path: export.yaml}", e.CodeInvalidCatalog},
		{"trailing separator", "spec-: {source: s, path: export.yaml}", e.CodeInvalidCatalog},
		{"slash name", "spec/file: {source: s, path: export.yaml}", e.CodeInvalidCatalog},
		{"unknown field", "spec: {source: s, path: export.yaml, future: true}", e.CodeInvalidCatalog},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := decodeRegistry([]byte(lockTestRegistry+"exportFiles:\n  "+tc.declaration+"\n"), "test")
			if got := codeOf(err); got != tc.code {
				t.Fatalf("declaration: %v, want %s", err, tc.code)
			}
		})
	}
}

func TestExportFileFragmentRejected(t *testing.T) {
	dir, reg, raw, _ := fragmentFixture(t)
	raw = append(raw, []byte("exportFiles: {spec: {source: s, path: export.yaml}}\n")...)
	reg.Imports[0].SHA256 = fmt.Sprintf("%x", sha256.Sum256(raw))
	writeFragmentFixture(t, filepath.Join(dir, "../shared.yaml"), raw)
	writeFragmentRegistry(t, dir, reg)
	_, err := LoadContext(t.Context(), Dir(dir))
	assertCatalogContractCode(t, err, e.CodeInvalidCatalog)
	if !strings.Contains(err.Error(), `unknown field "exportFiles"`) {
		t.Fatalf("expected strict fragment decoding failure: %v", err)
	}
}

func TestExportFileLockContract(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*PinLock)
		code   e.Code
	}{
		{"complete", func(*PinLock) {}, ""},
		{"missing", func(l *PinLock) { delete(l.ExportFiles, "spec") }, e.CodeUnpinnedSource},
		{"orphan", func(l *PinLock) { l.ExportFiles["orphan"] = exportPinFixture() }, e.CodeInvalidCatalog},
		{"source mismatch", func(l *PinLock) { p := l.ExportFiles["spec"]; p.Source = "other"; l.ExportFiles["spec"] = p }, e.CodeInvalidCatalog},
		{"path mismatch", func(l *PinLock) { p := l.ExportFiles["spec"]; p.Path = "other.yaml"; l.ExportFiles["spec"] = p }, e.CodeInvalidCatalog},
		{"commit drift", func(l *PinLock) {
			p := l.ExportFiles["spec"]
			p.Commit = strings.Repeat("b", 40)
			l.ExportFiles["spec"] = p
		}, e.CodeInvalidCatalog},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reg, err := decodeRegistry([]byte(lockTestRegistry+"exportFiles:\n  spec: {source: s, path: config/export.yaml}\n"), "test")
			if err != nil {
				t.Fatal(err)
			}
			reg.Sources["other"] = Source{Repo: "https://example.invalid/other"}
			lock := exportLockFixture()
			lock.Pins["other"] = lockPin("v1.0.0", "a", 1)
			tc.mutate(lock)
			for _, requireArtifacts := range []bool{true, false} {
				err := validateLockAgainstRegistry(reg, lock, requireArtifacts)
				if got := codeOf(err); got != tc.code {
					t.Fatalf("requireArtifacts=%t: %v, want %s", requireArtifacts, err, tc.code)
				}
				if tc.name == "missing" && !strings.Contains(err.Error(), "run catalog pin s") {
					t.Fatalf("missing repin hint: %v", err)
				}
			}
		})
	}
}

func TestExportFileLockIdentityConsistency(t *testing.T) {
	for _, tc := range []struct {
		name, source, path, digest string
		code                       e.Code
	}{
		{"same blob same digest", "s", "config/export.yaml", "a", ""},
		{"same blob different digest", "s", "config/export.yaml", "b", e.CodeInvalidCatalog},
		{"different path", "s", "config/other.yaml", "b", ""},
		{"different source", "other", "config/export.yaml", "b", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reg, err := decodeRegistry([]byte(lockTestRegistry+"exportFiles:\n  spec: {source: s, path: config/export.yaml}\n"), "test")
			if err != nil {
				t.Fatal(err)
			}
			reg.Sources["other"] = Source{Repo: "https://example.invalid/other"}
			reg.ExportFiles["alias"] = ExportFileDeclaration{Source: tc.source, Path: tc.path}
			lock := exportLockFixture()
			lock.Pins["other"] = lockPin("v1.0.0", "a", 1)
			alias := exportPinFixture()
			alias.Source, alias.Path, alias.SHA256 = tc.source, tc.path, "sha256:"+strings.Repeat(tc.digest, 64)
			lock.ExportFiles["alias"] = alias
			for _, requireArtifacts := range []bool{false, true} {
				if err := validateLockAgainstRegistry(reg, lock, requireArtifacts); codeOf(err) != tc.code {
					t.Fatalf("requireArtifacts=%t: %v, want %s", requireArtifacts, err, tc.code)
				}
			}
		})
	}
}

func TestExportFileLoadIsStructuralAndExcludedFromCatalogIdentity(t *testing.T) {
	var baseline string
	var baselineJSON []byte
	for _, withExports := range []bool{false, true} {
		registry := lockTestRegistry
		lock := exportLockFixture()
		if withExports {
			registry += "exportFiles:\n  spec: {source: s, path: config/export.yaml}\n"
		} else {
			lock.ExportFiles = nil
		}
		raw, err := serializePinLock(lock)
		if err != nil {
			t.Fatal(err)
		}
		// No repository exists here: Load must validate structure without fetching.
		registry = strings.ReplaceAll(registry, "https://github.com/example/source", "https://example.invalid/source")
		cat, err := LoadContext(t.Context(), bytesProvider{RegistryFile: []byte(registry), LockFile: raw})
		if err != nil {
			t.Fatal(err)
		}
		digest, err := cat.SnapshotDigest()
		if err != nil {
			t.Fatal(err)
		}
		wire, err := json.Marshal(cat)
		if err != nil {
			t.Fatal(err)
		}
		if !withExports {
			baseline, baselineJSON = digest, wire
			continue
		}
		if digest != baseline || !bytes.Equal(wire, baselineJSON) {
			t.Fatal("export files changed catalog snapshot or JSON")
		}
		pin, src, err := cat.ExportFile("spec")
		if err != nil || pin != exportPinFixture() || src.Repo != "https://example.invalid/source" {
			t.Fatalf("selected export pin=%+v source=%+v err=%v", pin, src, err)
		}
	}
}

func TestExportFileLockShape(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*ExportFilePin)
		code   e.Code
	}{
		{"spec", func(*ExportFilePin) {}, ""},
		{"type", func(p *ExportFilePin) { p.Type = "export-file/v2" }, e.CodeInvalidCatalog},
		{"short commit", func(p *ExportFilePin) { p.Commit = "abcdef" }, e.CodeUnpinnedSource},
		{"nonhex commit", func(p *ExportFilePin) { p.Commit = strings.Repeat("g", 40) }, e.CodeUnpinnedSource},
		{"unsafe path", func(p *ExportFilePin) { p.Path = "../schema.json" }, e.CodeInvalidCatalog},
		{"absolute path", func(p *ExportFilePin) { p.Path = "/schema.json" }, e.CodeInvalidCatalog},
		{"git path", func(p *ExportFilePin) { p.Path = ".git/config" }, e.CodeInvalidCatalog},
		{"bad digest", func(p *ExportFilePin) { p.SHA256 = "sha256:bad" }, e.CodeUnpinnedSource},
		{"empty source", func(p *ExportFilePin) { p.Source = "" }, e.CodeInvalidCatalog},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pin := exportPinFixture()
			tc.mutate(&pin)
			if got := codeOf(pin.Validate()); got != tc.code {
				t.Fatalf("code %s, want %s", got, tc.code)
			}
		})
	}
}

func TestExportFileStrictWireShape(t *testing.T) {
	lock := exportLockFixture()
	raw, err := serializePinLock(lock)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		raw  []byte
		code e.Code
	}{
		{"round trip", raw, ""},
		{"capitalized key", bytes.Replace(raw, []byte("exportFiles:"), []byte("ExportFiles:"), 1), e.CodeInvalidCatalog},
		{"unknown field", bytes.Replace(raw, []byte("type: export-file/v1"), []byte("type: export-file/v1\n    future: true"), 1), e.CodeInvalidCatalog},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := decodePinLock(tc.raw, "test")
			if codeOf(err) != tc.code {
				t.Fatalf("decode: %v, want %s", err, tc.code)
			}
			if err != nil {
				return
			}
			again, err := serializePinLock(got)
			if err != nil || !bytes.Equal(raw, again) {
				t.Fatalf("wire changed: %v", err)
			}
		})
	}

}

func TestExportFileLockCloneAndLegacyBytes(t *testing.T) {
	lock := exportLockFixture()
	copy := clonePinLock(lock)
	delete(copy.ExportFiles, "spec")
	if len(lock.ExportFiles) != 1 {
		t.Fatal("clone aliases export map")
	}
	lock.ExportFiles = nil
	before, err := serializePinLock(lock)
	if err != nil {
		t.Fatal(err)
	}
	lock.ExportFiles = map[string]ExportFilePin{}
	after, err := serializePinLock(lock)
	if err != nil || !bytes.Equal(before, after) || clonePinLock(lock).ExportFiles != nil {
		t.Fatalf("empty exports changed legacy bytes: %v", err)
	}
}

func TestFetchExportFileIntegrity(t *testing.T) {
	data := []byte("spec bytes")
	for _, tc := range []struct {
		name string
		pin  ExportFilePin
		code e.Code
	}{
		{"match", func() ExportFilePin {
			p := exportPinFixture()
			p.SHA256 = fmt.Sprintf("sha256:%x", sha256.Sum256(data))
			return p
		}(), ""},
		{"mismatch", exportPinFixture(), e.CodeFetchFailed},
		{"malformed digest", func() ExportFilePin { p := exportPinFixture(); p.SHA256 = "bad"; return p }(), e.CodeUnpinnedSource},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := fetchExportFile(t.Context(), Source{Repo: "https://unreachable.invalid/repo"}, tc.pin, func(context.Context, Source, ExportFilePin) ([]byte, error) { return data, nil })
			if codeOf(err) != tc.code {
				t.Fatalf("fetch: %v, want %s", err, tc.code)
			}
			if err == nil && !bytes.Equal(got, data) {
				t.Fatal("fetch changed bytes")
			}
			if err != nil && got != nil {
				t.Fatal("failed fetch returned bytes")
			}
		})
	}
}

func TestExportFileAcquisitionIntegration(t *testing.T) {
	data := []byte("pinned export bytes\n")
	repo, revision, _ := pinTreeFixture(t, map[string][]byte{"config/export.yaml": data})
	const repository = "https://example.invalid/export-fixture"
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "url."+repo+".insteadOf")
	t.Setenv("GIT_CONFIG_VALUE_0", repository)
	pin := exportPinFixture()
	pin.Commit = revision.Commit
	pin.SHA256 = fmt.Sprintf("sha256:%x", sha256.Sum256(data))
	for _, tc := range []struct {
		name   string
		change func(*ExportFilePin)
		code   e.Code
	}{
		{"pinned bytes", func(*ExportFilePin) {}, ""},
		{"wrong bytes", func(p *ExportFilePin) { p.SHA256 = "sha256:" + strings.Repeat("0", 64) }, e.CodeFetchFailed},
		{"missing path", func(p *ExportFilePin) { p.Path = "absent" }, e.CodeInvalidCatalog},
	} {
		t.Run(tc.name, func(t *testing.T) {
			selected := pin
			tc.change(&selected)
			got, err := FetchExportFile(t.Context(), Source{Repo: repository}, selected)
			if codeOf(err) != tc.code {
				t.Fatalf("fetch: %v, want %s", err, tc.code)
			}
			if err == nil && !bytes.Equal(got, data) {
				t.Fatal("changed file bytes")
			}
		})
	}
}

func TestExportFileSourceAdmission(t *testing.T) {
	for _, repository := range []string{"ext::must-not-run", "file:///must-not-read", "/must-not-read", ""} {
		t.Run(repository, func(t *testing.T) {
			_, err := fetchExportFile(t.Context(), Source{Repo: repository}, exportPinFixture(), func(context.Context, Source, ExportFilePin) ([]byte, error) {
				t.Fatal("unadmitted repository reached acquisition")
				return nil, nil
			})
			if codeOf(err) != e.CodeInvalidCatalog {
				t.Fatalf("repository admission: %v", err)
			}
		})
	}
}
