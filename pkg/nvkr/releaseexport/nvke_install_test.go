// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package releaseexport

import (
	"bytes"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/internal/documentpath"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

const nvkeContract = "nvke/v1alpha1/"
const nvkeSchemaDigest = "sha256:77fe13446d2ec623226ab3f2d931743b596a9be639e0e6c016954180cf590803"
const nvkeExampleDigest = "sha256:f3098e17a44179260ff2bff26a5a0a7d601d685420b349d767df7ba8e9b4ad3d"

func TestNVKEVendoredBytes(t *testing.T) {
	for _, tc := range []struct{ name, digest string }{
		{"install-manifest.schema.yaml", nvkeSchemaDigest},
		{"install-manifest.yaml", nvkeExampleDigest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := sumOf(readFile(t, nvkeContract+tc.name)); got != tc.digest {
				t.Fatalf("digest = %s, want %s", got, tc.digest)
			}
		})
	}
}

func TestReleaseExportNVKEInstallManifest(t *testing.T) {
	raw := readFile(t, nvkeContract+"install-manifest.schema.yaml")
	source := SchemaRef{Pin: "nvke-install-schema", SHA256: nvkeSchemaDigest}
	schema, err := CompileSchema(raw, source)
	if err != nil {
		t.Fatal(err)
	}
	example, err := documentpath.Decode(readFile(t, nvkeContract+"install-manifest.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	instance, err := project(example)
	if err != nil {
		t.Fatal(err)
	}
	if err := schema.validate(instance); err != nil {
		t.Fatalf("NVKE's own full example fails its proposed schema: %v", err)
	}

	specRaw := string(readFile(t, nvkeContract+"nvke-install.spec.yaml"))
	seedStart := strings.Index(specRaw, "    seed:\n")
	planeStart := strings.Index(specRaw, "    managementPlane:\n")
	if seedStart < 0 || planeStart <= seedStart {
		t.Fatal("fixture must contain seed followed by managementPlane")
	}
	for _, tc := range []struct {
		name, spec string
		noSeed     bool
		code       e.Code
	}{
		{"full manifest", specRaw, false, ""},
		{"wrong kind", strings.Replace(specRaw, "kind: InstallManifest", "kind: NVKEInstallManifest", 1), false, e.CodeInvalidCatalog},
		{"unknown bootstrapInfraProvider", strings.Replace(specRaw, "bootstrapInfraProvider: provisioned", "bootstrapInfraProvider: unknown", 1), false, e.CodeInvalidCatalog},
		{"digest is not sha256", strings.Replace(specRaw, "{$from: /outputs/nvke-seed-bundle/digest}", "sha512:"+strings.Repeat("a", 128), 1), false, e.CodeInvalidCatalog},
		{"missing seed", specRaw[:seedStart] + specRaw[planeStart:], false, e.CodeInvalidCatalog},
		{"Release missing seed output", specRaw, true, e.CodeReleaseIncomplete},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec, err := DecodeSpec([]byte(tc.spec))
			if err != nil {
				t.Fatal(err)
			}
			desc := description()
			if tc.noSeed {
				desc.Outputs = desc.Outputs[1:]
			}
			got, err := Fill(spec, mustFacts(t, desc), schema)
			if tc.code != "" {
				requireCode(t, err, tc.code)
				if got != nil {
					t.Fatal("failed export returned partial bytes")
				}
				if tc.code == e.CodeInvalidCatalog && !strings.Contains(err.Error(), "fails its schema") {
					t.Fatalf("expected rejection by NVKE's schema: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			want := readFile(t, nvkeContract+"nvke-install.golden.yaml")
			if !bytes.Equal(got, want) {
				t.Fatalf("golden mismatch:\n--- got\n%s\n--- want\n%s", got, want)
			}
			again, err := Fill(spec, mustFacts(t, desc), schema)
			if err != nil || !bytes.Equal(got, again) {
				t.Fatalf("export is not deterministic: %v", err)
			}
		})
	}
	if schema.SHA256() != source.SHA256 || schema.loader.attempts != 0 {
		t.Fatalf("source digest = %q; external loads = %d", schema.SHA256(), schema.loader.attempts)
	}
}

func TestNVKEBootstrapSchema(t *testing.T) {
	raw := readFile(t, nvkeContract+"install-manifest.schema.yaml")
	document, err := decodeSchemaDocument(raw)
	if err != nil {
		t.Fatal(err)
	}
	compiler := jsonschema.NewCompiler()
	compiler.UseLoader(&denyLoader{})
	if err := compiler.AddResource(schemaResourceURL, document); err != nil {
		t.Fatal(err)
	}
	bootstrap, err := compiler.Compile(schemaResourceURL + "#bootstrap")
	if err != nil {
		t.Fatal(err)
	}
	golden := string(readFile(t, nvkeContract+"nvke-install.golden.yaml"))
	for _, tc := range []struct {
		name, document string
		valid          bool
	}{
		{"upstream example", string(readFile(t, nvkeContract+"install-manifest.yaml")), true},
		{"filled golden", golden, true},
		{"null literal", strings.Replace(golden, "value: 250m", "value: null", 1), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			node, err := documentpath.Decode([]byte(tc.document))
			if err != nil {
				t.Fatal(err)
			}
			instance, err := project(node)
			if err != nil {
				t.Fatal(err)
			}
			err = bootstrap.Validate(instance)
			if (err == nil) != tc.valid {
				t.Fatalf("bootstrap validation = %v; valid = %t", err, tc.valid)
			}
		})
	}
}

func TestReleaseExportYAMLSchema(t *testing.T) {
	const head = "$schema: " + testDialect + "\n"
	for _, tc := range []struct {
		name, body string
		code       e.Code
	}{
		{"valid", "type: object\n", ""},
		{"same document reference", "$defs:\n  text: {type: string}\nproperties:\n  name: {$ref: '#/$defs/text'}\n", ""},
		{"JSON projection", "const: {count: 2, fraction: 0.5, enabled: true, optional: null}\n", ""},
		{"octal", "maxLength: 010\n", e.CodeInvalidCatalog},
		{"binary", "const: 0b11\n", e.CodeInvalidCatalog},
		{"underscores", "const: 1_000\n", e.CodeInvalidCatalog},
		{"overflow string", "const: 1e400\n", e.CodeInvalidCatalog},
		{"quoted number string", "const: '1e400'\n", ""},
		{"decimal number", "const: 1.5\n", ""},
		{"malformed", "properties: [\n", e.CodeInvalidCatalog},
		{"duplicate key", "type: object\ntype: string\n", e.CodeInvalidCatalog},
		{"nested duplicate key", "properties:\n  name: {type: string, type: number}\n", e.CodeInvalidCatalog},
		{"anchor", "type: &kind object\n", e.CodeInvalidCatalog},
		{"anchor on key", "&key type: object\n", e.CodeInvalidCatalog},
		{"alias", "title: &name text\ndescription: *name\n", e.CodeInvalidCatalog},
		{"merge key", "<<: {type: object}\n", e.CodeInvalidCatalog},
		{"non-string key", "properties: {1: {type: string}}\n", e.CodeInvalidCatalog},
		{"complex key", "? [a, b]\n: {type: string}\n", e.CodeInvalidCatalog},
		{"custom tag", "title: !custom example\n", e.CodeInvalidCatalog},
		{"second document", "type: object\n---\ntype: string\n", e.CodeInvalidCatalog},
		{"remote ref", "$ref: https://example.com/schema.json\n", e.CodeInvalidCatalog},
		{"unused remote ref", "$defs:\n  unused: {$ref: 'https://example.com/schema.json'}\n", e.CodeInvalidCatalog},
		{"external file ref", "$ref: other.yaml\n", e.CodeInvalidCatalog},
		{"remote dynamic ref", "$dynamicRef: https://example.com/schema.json\n", e.CodeInvalidCatalog},
		{"unsupported nested dialect", "$defs:\n  other: {$schema: 'http://json-schema.org/draft-07/schema#'}\n", e.CodeInvalidCatalog},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := []byte(head + tc.body)
			schema, err := CompileSchema(raw, pinSource(raw))
			if tc.code != "" {
				requireCode(t, err, tc.code)
				if schema != nil {
					t.Fatal("refused schema must be nil")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if schema.SHA256() != sumOf(raw) || schema.loader.attempts != 0 {
				t.Fatalf("source digest = %q; external loads = %d", schema.SHA256(), schema.loader.attempts)
			}
		})
	}
}
