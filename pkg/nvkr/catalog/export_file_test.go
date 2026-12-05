// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package catalog

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"sigs.k8s.io/yaml"
)

func exportPinFixture() ExportFilePin {
	return ExportFilePin{Type: "export-file/v1", Source: "s", Commit: strings.Repeat("a", 40), Path: "config/export.yaml", SHA256: "sha256:" + strings.Repeat("a", 64)}
}

func exportLockFixture() *PinLock {
	return &PinLock{APIVersion: lockAPIVersion, Kind: lockKind, Pins: map[string]Pin{"s": lockPin("v1.0.0", "a", 1)}, ExportFiles: map[string]ExportFilePin{"spec": exportPinFixture()}}
}

func TestExportFileLockShape(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*ExportFilePin)
		code   e.Code
	}{
		{"spec", func(*ExportFilePin) {}, ""},
		{"schema dialect", func(p *ExportFilePin) { p.Dialect = "https://example.invalid/future" }, ""},
		{"type", func(p *ExportFilePin) { p.Type = "export-file/v2" }, e.CodeInvalidCatalog},
		{"short commit", func(p *ExportFilePin) { p.Commit = "abcdef" }, e.CodeUnpinnedSource},
		{"nonhex commit", func(p *ExportFilePin) { p.Commit = strings.Repeat("g", 40) }, e.CodeUnpinnedSource},
		{"unsafe path", func(p *ExportFilePin) { p.Path = "../schema.json" }, e.CodeInvalidCatalog},
		{"absolute path", func(p *ExportFilePin) { p.Path = "/schema.json" }, e.CodeInvalidCatalog},
		{"git path", func(p *ExportFilePin) { p.Path = ".git/config" }, e.CodeInvalidCatalog},
		{"bad digest", func(p *ExportFilePin) { p.SHA256 = "sha256:bad" }, e.CodeUnpinnedSource},
		{"empty source", func(p *ExportFilePin) { p.Source = "" }, e.CodeInvalidCatalog},
		{"untrimmed dialect", func(p *ExportFilePin) { p.Dialect = " schema " }, e.CodeInvalidCatalog},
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
	reg, err := decodeRegistry([]byte(lockTestRegistry), "test", bytesProvider{})
	if err != nil {
		t.Fatal(err)
	}
	lock.ExportFiles["spec"] = ExportFilePin{Type: "export-file/v1", Source: "missing", Commit: strings.Repeat("a", 40), Path: "x", SHA256: exportPinFixture().SHA256}
	if got := codeOf(validateLockAgainstRegistry(reg, lock, true)); got != e.CodeInvalidCatalog {
		t.Fatalf("undeclared source: %s", got)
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

func TestUpdateExportFilePinCAS(t *testing.T) {
	for _, tc := range []struct {
		name            string
		check, conflict bool
	}{
		{name: "create"}, {name: "check", check: true}, {name: "concurrent writer", conflict: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, RegistryFile), []byte(lockTestRegistry), 0600); err != nil {
				t.Fatal(err)
			}
			initial := exportLockFixture()
			raw, err := serializePinLock(initial)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, LockFile), raw, 0600); err != nil {
				t.Fatal(err)
			}
			request := ExportFilePinRequest{Directory: dir, Name: "schema", Source: "s", Commit: strings.Repeat("b", 40), Path: "schema.json", Dialect: "https://example.invalid/schema", Check: tc.check}
			_, changed, err := updateExportFilePin(t.Context(), request, func(ctx context.Context, _ Source, _ ExportFilePin) ([]byte, error) {
				if tc.conflict {
					other, err := LoadLockContext(ctx, dir)
					if err != nil {
						return nil, err
					}
					other.ExportFiles["other"] = exportPinFixture()
					if err := WriteLockContext(ctx, dir, other); err != nil {
						return nil, err
					}
				}
				return []byte("schema bytes"), nil
			})
			if tc.conflict {
				if codeOf(err) != e.CodeWriteConflict {
					t.Fatalf("stale writer: %v", err)
				}
				return
			}
			if err != nil || !changed {
				t.Fatalf("update: changed=%t, %v", changed, err)
			}
			after, err := os.ReadFile(filepath.Join(dir, LockFile))
			if err != nil {
				t.Fatal(err)
			}
			if tc.check {
				if !bytes.Equal(raw, after) {
					t.Fatal("check wrote lock")
				}
				return
			}
			got, err := LoadLockContext(t.Context(), dir)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(initial.Pins, got.Pins) || initial.ExportFiles["spec"] != got.ExportFiles["spec"] {
				t.Fatal("update changed unrelated entries")
			}
			if err := WriteLockContext(t.Context(), dir, got); err != nil {
				t.Fatal(err)
			}
			again, err := os.ReadFile(filepath.Join(dir, LockFile))
			if err != nil || !bytes.Equal(after, again) {
				t.Fatalf("strict writer round trip changed bytes: %v", err)
			}
			var wire map[string]any
			if err := yaml.UnmarshalStrict(after, &wire); err != nil {
				t.Fatal(err)
			}
			if wire["exportFiles"] == nil {
				t.Fatal("lowercase wire field missing")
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
