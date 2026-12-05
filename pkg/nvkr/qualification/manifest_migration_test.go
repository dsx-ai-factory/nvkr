// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package qualification

import (
	"bytes"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestQualificationManifestV2Reader(t *testing.T) {
	bundle, policy := generationBundle(t)
	original, err := bundle.manifestBytes()
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(original, &fields); err != nil {
		t.Fatal(err)
	}
	fields["schemaVersion"] = json.RawMessage(`"nvkr.dev/generated-qualification/v2"`)
	delete(fields, "planDigest")
	compact, err := canonical.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	var buffer bytes.Buffer
	if err := json.Indent(&buffer, compact, "", "  "); err != nil {
		t.Fatal(err)
	}
	buffer.WriteByte('\n')
	v2 := buffer.Bytes()
	wrongDigest := "sha256:" + strings.Repeat("0", 64)
	if wrongDigest == bundle.manifest.PolicyDigest || wrongDigest == bundle.manifest.Members[0].SHA256 {
		t.Fatal("wrong-digest fixture must differ from the committed identities")
	}
	for _, mutation := range []string{"valid", "retained plan digest", "empty plan digest", "missing final newline", "v1 without plan digest", "policy", "workflow bytes", "member digest", "unknown field", "compact"} {
		t.Run(mutation, func(t *testing.T) {
			root := t.TempDir()
			mustWriteQualification(t, root, bundle)
			raw := bytes.Clone(v2)
			switch mutation {
			case "retained plan digest":
				raw = bytes.Replace(raw, []byte("  \"policyDigest\":"), []byte("  \"planDigest\": \""+bundle.manifest.PlanDigest+"\",\n  \"policyDigest\":"), 1)
			case "empty plan digest":
				raw = bytes.Replace(raw, []byte("  \"policyDigest\":"), []byte("  \"planDigest\": \"\",\n  \"policyDigest\":"), 1)
			case "missing final newline":
				raw = bytes.TrimSuffix(raw, []byte{'\n'})
			case "v1 without plan digest":
				legacy := maps.Clone(fields)
				legacy["schemaVersion"] = json.RawMessage(`"nvkr.dev/generated-qualification/v1"`)
				raw, err = canonical.Marshal(legacy)
				if err != nil {
					t.Fatal(err)
				}
				raw = append(raw, '\n')
			case "policy":
				raw = bytes.ReplaceAll(raw, []byte(bundle.manifest.PolicyDigest), []byte(wrongDigest))
			case "workflow bytes":
				writeQualificationTestFile(t, root, bundle.manifest.SmokeWorkflow, []byte(qualificationGeneratedHeader+"changed"))
			case "member digest":
				raw = bytes.ReplaceAll(raw, []byte(bundle.manifest.Members[0].SHA256), []byte(wrongDigest))
			case "unknown field":
				raw = bytes.Replace(raw, []byte("{\n"), []byte("{\n  \"ignored\": true,\n"), 1)
			case "compact":
				raw = append(bytes.Clone(compact), '\n')
			}
			writeQualificationTestFile(t, root, bundle.manifest.manifestPath(), raw)
			err := CheckGeneratedPolicy(t.Context(), root, policy)
			if mutation != "valid" {
				requireCode(t, err, e.CodePipelineDrift)
				want := map[string]string{
					"policy": "qualification policy differs", "member digest": "differs from its committed manifest",
					"empty plan digest":     "qualification manifest is not its exact representation",
					"missing final newline": "qualification manifest is not its exact representation",
				}[mutation]
				if want != "" && !strings.Contains(err.Error(), want) {
					t.Fatalf("wrong refusal: %v, want %q", err, want)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			// Reading v2 does not switch the renderer or weaken byte admission.
			requireCode(t, CheckWorkflows(t.Context(), root, bundle), e.CodePipelineDrift)
			if err := WriteWorkflows(t.Context(), root, bundle); err != nil {
				t.Fatal("writer could not read previous v2 ownership", err)
			}
			actual, err := os.ReadFile(filepath.Join(root, bundle.manifest.manifestPath()))
			if err != nil || !bytes.Equal(original, actual) {
				t.Fatal("writer did not preserve v1 bytes", err)
			}
		})
	}
}
