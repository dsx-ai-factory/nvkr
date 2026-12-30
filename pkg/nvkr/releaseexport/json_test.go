// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package releaseexport

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func jsonSpecWith(template string) []byte {
	return bytes.Replace(specWith(template), []byte("format: yaml"), []byte("format: json"), 1)
}

func TestReleaseExportOutputFormat(t *testing.T) {
	for _, test := range []struct {
		format, extension, mediaType string
	}{
		{"yaml", ".yaml", FileMediaType},
		{"json", ".json", JSONFileMediaType},
	} {
		t.Run(test.format, func(t *testing.T) {
			raw := bytes.Replace(specWith("  v: 1\n"), []byte("format: yaml"), []byte("format: "+test.format), 1)
			spec, err := DecodeSpec(raw)
			if err != nil {
				t.Fatal(err)
			}
			if spec.Format() != test.format || spec.FileExtension() != test.extension || spec.MediaType() != test.mediaType {
				t.Fatalf("format metadata = %q, %q, %q", spec.Format(), spec.FileExtension(), spec.MediaType())
			}
		})
	}
}

func TestReleaseExportUnknownFormat(t *testing.T) {
	for _, format := range []string{`""`, "toml", "JSON", "yml", "null", "1"} {
		t.Run(format, func(t *testing.T) {
			raw := bytes.Replace(specWith("  v: 1\n"), []byte("format: yaml"), []byte("format: "+format), 1)
			spec, err := DecodeSpec(raw)
			requireCode(t, err, e.CodeInvalidCatalog)
			if spec != nil {
				t.Fatal("refused format returned a spec")
			}
		})
	}
}

func TestRenderJSON(t *testing.T) {
	tests := []struct {
		name, template, want string
	}{
		{
			name:     "template order and comments",
			template: "  # leading comment\n  zeta: first # inline comment\n  alpha:\n    zebra: 2\n    aardvark: 1\n  $$schema: consumer-schema\n",
			want: "{\n" +
				"  \"zeta\": \"first\",\n" +
				"  \"alpha\": {\n" +
				"    \"zebra\": 2,\n" +
				"    \"aardvark\": 1\n" +
				"  },\n" +
				"  \"$schema\": \"consumer-schema\"\n" +
				"}\n",
		},
		{
			name: "typed scalars",
			template: "  octal: 0755\n  integer: -42\n  unsigned: 18446744073709551615\n" +
				"  large: 9007199254740993\n  float: 1.10\n  exponent: 1.25e+3\n" +
				"  enabled: true\n  disabled: false\n  empty: null\n  tilde: ~\n" +
				"  numberString: \"0755\"\n  floatString: '1.10'\n  onString: on\n" +
				"  dateString: 2001-12-14\n  html: '<tag>&value'\n  escaped: \"quote\\\"\\\\\\nline\"\n",
			want: "{\n" +
				"  \"octal\": 493,\n  \"integer\": -42,\n  \"unsigned\": 18446744073709551615,\n" +
				"  \"large\": 9007199254740993,\n  \"float\": 1.1,\n  \"exponent\": 1250,\n" +
				"  \"enabled\": true,\n  \"disabled\": false,\n  \"empty\": null,\n  \"tilde\": null,\n" +
				"  \"numberString\": \"0755\",\n  \"floatString\": \"1.10\",\n  \"onString\": \"on\",\n" +
				"  \"dateString\": \"2001-12-14\",\n  \"html\": \"<tag>&value\",\n  \"escaped\": \"quote\\\"\\\\\\nline\"\n" +
				"}\n",
		},
		{
			name:     "nested maps lists and empty collections",
			template: "  z: [{b: [1, null, {z: true, a: '2'}], a: []}, {}]\n  a: {}\n",
			want: "{\n" +
				"  \"z\": [\n" +
				"    {\n" +
				"      \"b\": [\n" +
				"        1,\n" +
				"        null,\n" +
				"        {\n" +
				"          \"z\": true,\n" +
				"          \"a\": \"2\"\n" +
				"        }\n" +
				"      ],\n" +
				"      \"a\": []\n" +
				"    },\n" +
				"    {}\n" +
				"  ],\n" +
				"  \"a\": {}\n" +
				"}\n",
		},
		{
			name:     "root list",
			template: "  - {z: 1, a: false}\n  - [null, '3']\n",
			want:     "[\n  {\n    \"z\": 1,\n    \"a\": false\n  },\n  [\n    null,\n    \"3\"\n  ]\n]\n",
		},
		{name: "root string", template: "  '123' # dropped\n", want: "\"123\"\n"},
		{name: "root null", template: "  null\n", want: "null\n"},
		{
			name:     "directives",
			template: "  z: {$from: /outputs/nvke-seed-bundle/digest}\n  a: {$literal: {z: [1, '2'], a: oci://example.com/constant}}\n",
			want: "{\n" +
				"  \"z\": \"" + digestOf("1") + "\",\n" +
				"  \"a\": {\n    \"z\": [\n      1,\n      \"2\"\n    ],\n    \"a\": \"oci://example.com/constant\"\n  }\n}\n",
		},
		{
			name:     "escaped object keys",
			template: "  '<&>': 1\n  'a\"b': 2\n  'a\\b': 3\n",
			want:     "{\n  \"<&>\": 1,\n  \"a\\\"b\": 2,\n  \"a\\\\b\": 3\n}\n",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			spec, err := DecodeSpec(jsonSpecWith(test.template))
			if err != nil {
				t.Fatal(err)
			}
			// This independent constant checks the typed projection before output;
			// validating the decoded bytes below checks the other side of encoding.
			schema := compile(t, `{"$schema":"`+testDialect+`","const":`+test.want+`}`)
			facts := mustFacts(t, description())
			for attempt := range 2 {
				got, err := Fill(spec, facts, schema)
				if err != nil {
					t.Fatal(err)
				}
				if string(got) != test.want {
					t.Fatalf("attempt %d:\ngot:\n%swant:\n%s", attempt, got, test.want)
				}
				decoder := json.NewDecoder(bytes.NewReader(got))
				decoder.UseNumber()
				var instance any
				if err := decoder.Decode(&instance); err != nil {
					t.Fatal(err)
				}
				if err := schema.validate(instance); err != nil {
					t.Fatalf("encoded JSON disagrees with schema validation: %v", err)
				}
			}
		})
	}
}

func TestFillJSONSchemaRefusals(t *testing.T) {
	for _, test := range []struct {
		name, value, property string
	}{
		{"integer is not string", "0755", `{"type":"string"}`},
		{"string is not number", `'1.10'`, `{"type":"number"}`},
		{"boolean is not string", "false", `{"type":"string"}`},
		{"null is not string", "null", `{"type":"string"}`},
		{"nonfinite number", ".inf", `{}`},
		{"precision loss", "1.00000000000000001", `{}`},
		{"underflow", "1e-400", `{}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			spec, err := DecodeSpec(jsonSpecWith("  v: " + test.value + "\n"))
			if err != nil {
				t.Fatal(err)
			}
			schema := compile(t, `{"$schema":"`+testDialect+`","properties":{"v":`+test.property+`}}`)
			got, err := Fill(spec, mustFacts(t, description()), schema)
			requireCode(t, err, e.CodeInvalidCatalog)
			if got != nil {
				t.Fatal("refused JSON returned bytes")
			}
		})
	}
}

func TestFillJSONNVKESchema(t *testing.T) {
	raw := bytes.Replace(readFile(t, "nvke-install.spec.yaml"), []byte("format: yaml"), []byte("format: json"), 1)
	spec, err := DecodeSpec(raw)
	if err != nil {
		t.Fatal(err)
	}
	schemaBytes := readFile(t, "nvke-install.schema.json")
	schema, err := CompileSchema(schemaBytes, SchemaRef{Pin: "nvke-install-schema", SHA256: sumOf(schemaBytes)})
	if err != nil {
		t.Fatal(err)
	}
	got, err := Fill(spec, mustFacts(t, description()), schema)
	if err != nil {
		t.Fatal(err)
	}
	if !json.Valid(got) || !strings.Contains(string(got), digestOf("1")) {
		t.Fatalf("expected a JSON NVKE manifest, got %s", got)
	}
	var instance any
	if err := json.Unmarshal(got, &instance); err != nil {
		t.Fatal(err)
	}
	if err := schema.validate(instance); err != nil {
		t.Fatal(err)
	}
}
