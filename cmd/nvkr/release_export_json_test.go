// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

// Exercise the normal command, offline facts, pinned schema, and output commit
// boundary together: a rejected JSON export must preserve an existing file.
func TestReleaseExportJSONPreviewCLI(t *testing.T) {
	for _, tc := range []struct {
		name, format, scalarType string
		code                     e.Code
	}{
		{"JSON", "json", "integer", ""},
		{"schema rejects typed integer", "json", "string", e.CodeInvalidCatalog},
		{"unknown format", "toml", "integer", e.CodeInvalidCatalog},
	} {
		for _, fileOutput := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/file=%t", tc.name, fileOutput), func(t *testing.T) {
				dir := t.TempDir()
				schema := fmt.Sprintf(`{"$schema":"https://json-schema.org/draft/2020-12/schema","type":"object","required":["z","a","digest"],"additionalProperties":false,"properties":{"z":{"type":%q},"a":{"const":"<007>&"},"digest":{"type":"string"}}}`, tc.scalarType)
				spec := fmt.Sprintf("apiVersion: nvkr.dev/release-export/v1\nkind: ReleaseExport\nname: install\nschema: {file: schema.json, sha256: 'sha256:%x'}\noutput: {format: %s}\ntemplate:\n  z: 7 # omitted from JSON\n  a: '<007>&'\n  digest: {$from: /outputs/cli/digest}\n", sha256.Sum256([]byte(schema)), tc.format)
				digest := "sha256:" + strings.Repeat("1", 64)
				description := fmt.Sprintf(`{"schemaVersion":"nvkr.dev/release-description/v1","outputs":[{"name":"cli","digest":%q}]}`, digest)
				for name, raw := range map[string]string{"spec.yaml": spec, "schema.json": schema, "description.json": description, "result.json": "existing"} {
					if err := os.WriteFile(filepath.Join(dir, name), []byte(raw), 0600); err != nil {
						t.Fatal(err)
					}
				}
				var out, stderr bytes.Buffer
				app := newApp()
				app.Writer, app.ErrWriter = &out, &stderr
				args := []string{"nvkr", "release", "export", "--spec", filepath.Join(dir, "spec.yaml"), "--dry-run", "--description", filepath.Join(dir, "description.json")}
				path := filepath.Join(dir, "result.json")
				if fileOutput {
					args = append(args, "--out", path)
				}
				err := app.RunContext(t.Context(), args)
				if tc.code != "" {
					raw, readErr := os.ReadFile(path)
					if cliErrorCode(err) != tc.code || out.Len() != 0 || readErr != nil || string(raw) != "existing" {
						t.Fatalf("error=%v stdout=%q file=%q read=%v", err, out.String(), raw, readErr)
					}
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				got := out.Bytes()
				if fileOutput {
					if out.Len() != 0 {
						t.Fatalf("unexpected stdout %q", out.String())
					}
					got, err = os.ReadFile(path)
					if err != nil {
						t.Fatal(err)
					}
				}
				want := "{\n  \"z\": 7,\n  \"a\": \"<007>&\",\n  \"digest\": \"" + digest + "\"\n}\n"
				if string(got) != want || !strings.Contains(stderr.String(), "unverified") {
					t.Fatalf("output=%q stderr=%q", got, stderr.String())
				}
			})
		}
	}
}
