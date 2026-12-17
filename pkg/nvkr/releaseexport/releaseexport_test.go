// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package releaseexport

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/releaseview"
)

const testDialect = "https://json-schema.org/draft/2020-12/schema"

func digestOf(fill string) string { return "sha256:" + strings.Repeat(fill, 64) }

func sumOf(raw []byte) string {
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func readFile(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// description returns a Release with distinct manifest, build and payload digests.
func description() releaseview.Description {
	return releaseview.Description{
		SchemaVersion: releaseview.DescriptionSchemaVersion,
		Outputs: []releaseview.Output{
			{
				Name: "nvke-seed-bundle", Kind: "chart", Digest: digestOf("1"),
				Reference:   "registry.example.com:5000/nvke/seed-bundle@" + digestOf("1"),
				BuildDigest: digestOf("2"),
				Helm:        &releaseview.Helm{DefaultDigest: "seed " + digestOf("3")},
				Disk:        &releaseview.Disk{PayloadDigest: digestOf("4")},
			},
			{
				Name: "nvke-site-bundle", Kind: "chart", Digest: digestOf("5"),
				Reference: "registry.example.com/nvke/site-bundle@" + digestOf("5"),
			},
			{Name: "nvke-cli", Kind: "binary", Digest: digestOf("6")},
		},
	}
}

func mustFacts(t *testing.T, description releaseview.Description) Facts {
	t.Helper()
	facts, err := FactsFromDescription(description)
	if err != nil {
		t.Fatal(err)
	}
	return facts
}

// specWith wraps a template body (already indented by two spaces) in a valid spec.
func specWith(template string) []byte {
	return []byte("apiVersion: nvkr.dev/release-export/v1\nkind: ReleaseExport\nname: t\nschema: {pin: s}\noutput: {format: yaml}\ntemplate:\n" + template)
}

func requireCode(t *testing.T, err error, code e.Code) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected %s, got nil", code)
	}
	var coded *e.Error
	if !errors.As(err, &coded) || coded.Code != code {
		t.Fatalf("error = %v, want code %s", err, code)
	}
}

func TestDecodeSpecRefusals(t *testing.T) {
	header := "apiVersion: nvkr.dev/release-export/v1\nkind: ReleaseExport\nname: t\nschema: {pin: s}\noutput: {format: yaml}\n"
	tests := []struct{ name, raw string }{
		{"empty", ""},
		{"second document", header + "template: {a: b}\n---\nx: y\n"},
		{"anchor", header + "template:\n  a: &x b\n"},
		{"alias", header + "template:\n  a: &x b\n  c: *x\n"},
		{"merge key", header + "template:\n  base: &b {a: 1}\n  <<: *b\n"},
		{"merge key without anchor", header + "template:\n  <<: {a: 1}\n"},
		{"custom tag", header + "template:\n  a: !custom b\n"},
		{"binary tag", header + "template:\n  a: !!binary AAAA\n"},
		{"duplicate key", header + "template:\n  a: b\n  a: c\n"},
		{"duplicate header key", header + "name: u\ntemplate: {a: b}\n"},
		{"unknown header field", header + "extra: 1\ntemplate: {a: b}\n"},
		{"missing template", header},
		{"wrong apiVersion", strings.Replace(header, "release-export/v1", "release-export/v2", 1) + "template: {a: b}\n"},
		{"wrong kind", strings.Replace(header, "ReleaseExport", "Other", 1) + "template: {a: b}\n"},
		{"unknown format", strings.Replace(header, "format: yaml", "format: toml", 1) + "template: {a: b}\n"},
		{"output extra key", strings.Replace(header, "{format: yaml}", "{format: yaml, indent: 2}", 1) + "template: {a: b}\n"},
		{"bad name", strings.Replace(header, "name: t", "name: Not_Valid", 1) + "template: {a: b}\n"},
		{"numeric name", strings.Replace(header, "name: t", "name: 5", 1) + "template: {a: b}\n"},
		{"schema both forms", strings.Replace(header, "{pin: s}", "{pin: s, file: f.json, sha256: "+digestOf("a")+"}", 1) + "template: {a: b}\n"},
		{"schema empty", strings.Replace(header, "{pin: s}", "{}", 1) + "template: {a: b}\n"},
		{"schema file without sha", strings.Replace(header, "{pin: s}", "{file: f.json}", 1) + "template: {a: b}\n"},
		{"schema bad sha", strings.Replace(header, "{pin: s}", "{file: f.json, sha256: abc}", 1) + "template: {a: b}\n"},
		{"schema file with slash", strings.Replace(header, "{pin: s}", "{file: ../f.json, sha256: "+digestOf("a")+"}", 1) + "template: {a: b}\n"},
		{"schema pin with slash", strings.Replace(header, "{pin: s}", "{pin: a/b}", 1) + "template: {a: b}\n"},
		{"dollar key", header + "template:\n  $foo: 1\n"},
		{"nested dollar key", header + "template:\n  a:\n    - $foo: 1\n"},
		{"from with sibling", header + "template:\n  a: {$from: /outputs/x/digest, b: 1}\n"},
		{"literal with sibling", header + "template:\n  a: {$literal: 1, b: 1}\n"},
		{"from and literal", header + "template:\n  a: {$from: /outputs/x/digest, $literal: 1}\n"},
		{"from size", header + "template:\n  a: {$from: /outputs/x/size}\n"},
		{"from reference", header + "template:\n  a: {$from: /outputs/x/reference}\n"},
		{"from bad prefix", header + "template:\n  a: {$from: outputs/x/digest}\n"},
		{"from extra segment", header + "template:\n  a: {$from: /outputs/x/digest/y}\n"},
		{"from bad name", header + "template:\n  a: {$from: /outputs/X_Y/digest}\n"},
		{"from non-string", header + "template:\n  a: {$from: 5}\n"},
		{"from mapping", header + "template:\n  a: {$from: {b: c}}\n"},
		{"unescaped dollar key inside literal", header + "template:\n  a: {$literal: {$from: x}}\n"},
		{"single dollar key inside literal", header + "template:\n  a: {$literal: {$foo: x}}\n"},
		{"nested literal directive key", header + "template:\n  a: {$literal: {$literal: x}}\n"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			spec, err := DecodeSpec([]byte(test.raw))
			requireCode(t, err, e.CodeInvalidCatalog)
			if spec != nil {
				t.Fatal("refused spec must be nil")
			}
		})
	}
}

func TestDecodeSpecHeaderAndOutputs(t *testing.T) {
	spec, err := DecodeSpec(readFile(t, "nvke-install.spec.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if spec.Name != "nvke-install" || spec.Schema != (SchemaRef{Pin: "nvke-install-schema"}) {
		t.Fatalf("spec = %+v", spec)
	}
	if got := strings.Join(spec.Outputs(), ","); got != "nvke-seed-bundle" {
		t.Fatalf("outputs = %q", got)
	}
	multi, err := DecodeSpec(specWith("  b: {$from: /outputs/zeta/digest}\n  a: {$from: /outputs/alpha/ociURL}\n  c: {$from: /outputs/zeta/ociURL}\n  d: {$literal: {$$from: /outputs/hidden/digest}}\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(multi.Outputs(), ","); got != "alpha,zeta" {
		t.Fatalf("outputs = %q", got)
	}
	if got := strings.Join(multi.OCIOutputs(), ","); got != "alpha,zeta" {
		t.Fatalf("OCI outputs = %q", got)
	}
	selected := multi.OCIOutputs()
	selected[0] = "mutated"
	if multi.OCIOutputs()[0] != "alpha" {
		t.Fatal("OCI output projection aliases private state")
	}
	file, err := DecodeSpec([]byte("apiVersion: nvkr.dev/release-export/v1\nkind: ReleaseExport\nname: t\nschema: {file: s.json, sha256: " + digestOf("a") + "}\noutput: {format: yaml}\ntemplate: {a: b}\n"))
	if err != nil || file.Schema != (SchemaRef{File: "s.json", SHA256: digestOf("a")}) {
		t.Fatalf("file form: %+v %v", file, err)
	}
}

func TestRenderGolden(t *testing.T) {
	spec, err := DecodeSpec(readFile(t, "nvke-install.spec.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	node, err := render(spec, mustFacts(t, description()))
	if err != nil {
		t.Fatal(err)
	}
	got, err := encode(node)
	if err != nil {
		t.Fatal(err)
	}
	if want := readFile(t, "nvke-install.golden.yaml"); string(got) != string(want) {
		t.Fatalf("golden mismatch:\n--- got\n%s\n--- want\n%s", got, want)
	}
	// The manifest digest and location come from the description's digest and
	// reference only, never from build, chart or disk payload digests.
	for _, other := range []string{digestOf("2"), digestOf("3"), digestOf("4")} {
		if strings.Contains(string(got), other) {
			t.Fatalf("output used a non-manifest digest %s", other)
		}
	}
}

func TestRenderDeterminism(t *testing.T) {
	spec, err := DecodeSpec(readFile(t, "nvke-install.spec.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	forward := description()
	reversed := description()
	for left, right := 0, len(reversed.Outputs)-1; left < right; left, right = left+1, right-1 {
		reversed.Outputs[left], reversed.Outputs[right] = reversed.Outputs[right], reversed.Outputs[left]
	}
	var first []byte
	for round, desc := range []releaseview.Description{forward, forward, reversed} {
		node, err := render(spec, mustFacts(t, desc))
		if err != nil {
			t.Fatal(err)
		}
		got, err := encode(node)
		if err != nil {
			t.Fatal(err)
		}
		if round == 0 {
			first = got
		} else if string(got) != string(first) {
			t.Fatalf("round %d differs:\n%s\n%s", round, got, first)
		}
	}
}

func TestRenderScalarFidelity(t *testing.T) {
	template := "" +
		"  # leading comment\n" +
		"  zeta: 0755\n" +
		"  alpha: 1.10\n" +
		"  mode: on\n" +
		"  quoted: \"0755\"\n" +
		"  single: 'it''s'\n" +
		"  version: 1.0\n" +
		"  empty: null\n" +
		"  flag: true # trailing comment\n" +
		"  $$schema: https://example.com/s\n" +
		"  $$$deep: x\n" +
		"  list: [b, a]\n" +
		"  loc: {$from: /outputs/nvke-seed-bundle/digest} # fact comment\n" +
		"  block:\n    $from: /outputs/nvke-seed-bundle/digest # path comment\n"
	spec, err := DecodeSpec(specWith(template))
	if err != nil {
		t.Fatal(err)
	}
	got, err := Fill(spec, mustFacts(t, description()), compile(t, `{"$schema":"`+testDialect+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	want := "" +
		"# leading comment\n" +
		"zeta: 0755\n" +
		"alpha: 1.10\n" +
		"mode: on\n" +
		"quoted: \"0755\"\n" +
		"single: 'it''s'\n" +
		"version: 1.0\n" +
		"empty: null\n" +
		"flag: true # trailing comment\n" +
		"$schema: https://example.com/s\n" +
		"$$deep: x\n" +
		"list: [b, a]\n" +
		"loc: " + digestOf("1") + " # fact comment\n" +
		"block: " + digestOf("1") + " # path comment\n"
	if string(got) != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestDirectiveComments(t *testing.T) {
	template := "  from:\n    $from: # key comment\n      /outputs/nvke-seed-bundle/digest\n" +
		"  literal:\n    $literal: # literal key comment\n      value # child comment\n"
	spec, err := DecodeSpec(specWith(template))
	if err != nil {
		t.Fatal(err)
	}
	spec.template.Content[3].LineComment = "# wrapper comment"
	got, err := Fill(spec, mustFacts(t, description()), compile(t, `{"$schema":"`+testDialect+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	text := string(got)
	for _, comment := range []string{"# key comment", "# wrapper comment", "# literal key comment", "# child comment"} {
		if !strings.Contains(text, comment) {
			t.Fatalf("missing %q in:\n%s", comment, text)
		}
	}
	if !(strings.Index(text, "# wrapper comment") < strings.Index(text, "# literal key comment") && strings.Index(text, "# literal key comment") < strings.Index(text, "# child comment")) {
		t.Fatalf("comments out of order:\n%s", text)
	}
}

func TestRenderLocationCheck(t *testing.T) {
	facts := mustFacts(t, description())
	realLocation := "oci://registry.example.com:5000/nvke/seed-bundle"
	other := "oci://registry.example.com/other"
	otherDigest := digestOf("9")
	tests := []struct {
		name     string
		template string
		code     e.Code
	}{
		{"plain location", "  a: " + other + "\n", e.CodeInvalidCatalog},
		{"single-quoted location", "  a: '" + other + "'\n", e.CodeInvalidCatalog},
		{"double-quoted location", "  a: \"" + other + "\"\n", e.CodeInvalidCatalog},
		{"sequence location", "  a:\n    - " + other + "\n", e.CodeInvalidCatalog},
		{"nested sequence quoted", "  a:\n    - b:\n        - \"" + other + "\"\n", e.CodeInvalidCatalog},
		{"plain digest", "  a: " + otherDigest + "\n", e.CodeInvalidCatalog},
		{"single-quoted digest", "  a: '" + otherDigest + "'\n", e.CodeInvalidCatalog},
		{"double-quoted digest", "  a: \"" + otherDigest + "\"\n", e.CodeInvalidCatalog},
		{"sequence digest", "  a: [" + otherDigest + "]\n", e.CodeInvalidCatalog},
		{"block scalar location", "  a: |\n    " + realLocation + "\n", e.CodeInvalidCatalog},
		{"substring of real location", "  a: " + realLocation + "/extra\n", e.CodeInvalidCatalog},
		{"prefix only", "  a: oci://\n", e.CodeInvalidCatalog},
		{"build digest is not a fact", "  a: " + digestOf("2") + "\n", e.CodeInvalidCatalog},
		{"literal location", "  a: {$literal: " + other + "}\n", ""},
		{"literal digest quoted", "  a: {$literal: \"" + otherDigest + "\"}\n", ""},
		{"literal sequence", "  a: {$literal: [" + other + ", " + otherDigest + "]}\n", ""},
		{"literal equal to real location", "  a: {$literal: " + realLocation + "}\n", ""},
		{"plain equal to real location", "  a: " + realLocation + "\n", ""},
		{"plain equal to real digest", "  a: " + digestOf("5") + "\n", ""},
		{"sequence equal to real digest", "  a: [" + digestOf("1") + "]\n", ""},
		{"key is not a value", "  " + other + ": x\n", ""},
		{"non-prefixed text", "  a: see oci://registry.example.com/other\n", ""},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			spec, err := DecodeSpec(specWith(test.template))
			if err != nil {
				t.Fatal(err)
			}
			node, err := render(spec, facts)
			if test.code == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			requireCode(t, err, test.code)
			if node != nil {
				t.Fatal("refused render must return a nil node")
			}
		})
	}
}

func TestRenderLiteralSubtree(t *testing.T) {
	template := "" +
		"  a:\n" +
		"    $literal:\n" +
		"      $$from: kept as a key\n" +
		"      $$$literal: x\n" +
		"      loc: oci://registry.example.com/other\n" +
		"      path: {$$from: /outputs/missing/digest}\n" +
		"  b: {$from: /outputs/nvke-site-bundle/ociURL}\n"
	spec, err := DecodeSpec(specWith(template))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(spec.Outputs(), ","); got != "nvke-site-bundle" {
		t.Fatalf("outputs = %q (directives must not apply inside $literal)", got)
	}
	node, err := render(spec, mustFacts(t, description()))
	if err != nil {
		t.Fatal(err)
	}
	got, err := encode(node)
	if err != nil {
		t.Fatal(err)
	}
	want := "" +
		"a:\n" +
		"  $from: kept as a key\n" +
		"  $$literal: x\n" +
		"  loc: oci://registry.example.com/other\n" +
		"  path: {$from: /outputs/missing/digest}\n" +
		"b: oci://registry.example.com/nvke/site-bundle\n"
	if string(got) != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestRenderIncomplete(t *testing.T) {
	facts := mustFacts(t, description())
	tests := []struct{ name, template string }{
		{"missing output digest", "  a: {$from: /outputs/nvke-absent/digest}\n"},
		{"missing output location", "  a: {$from: /outputs/nvke-absent/ociURL}\n"},
		{"output without reference", "  a: {$from: /outputs/nvke-cli/ociURL}\n"},
		{"later directive missing", "  a: {$from: /outputs/nvke-seed-bundle/digest}\n  b: {$from: /outputs/nvke-absent/digest}\n"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			spec, err := DecodeSpec(specWith(test.template))
			if err != nil {
				t.Fatal(err)
			}
			node, err := render(spec, facts)
			requireCode(t, err, e.CodeReleaseIncomplete)
			if node != nil {
				t.Fatal("refused render must return a nil node")
			}
		})
	}
	// An output without a reference still gives its digest.
	spec, err := DecodeSpec(specWith("  a: {$from: /outputs/nvke-cli/digest}\n"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := render(spec, facts); err != nil {
		t.Fatal(err)
	}
}

func TestFactsFromDescription(t *testing.T) {
	mutate := func(change func(*releaseview.Description)) releaseview.Description {
		desc := description()
		change(&desc)
		return desc
	}
	tests := []struct {
		name string
		desc releaseview.Description
		code e.Code
	}{
		{"valid", description(), ""},
		{"filtered selection still holds requested output", mutate(func(d *releaseview.Description) {
			d.InspectionDetails.OutputSelection = "filtered"
			d.Outputs = d.Outputs[:1]
		}), ""},
		{"no outputs", releaseview.Description{}, ""},
		{"duplicate name", mutate(func(d *releaseview.Description) { d.Outputs[1].Name = d.Outputs[0].Name }), e.CodeInvalidCatalog},
		{"bad name", mutate(func(d *releaseview.Description) { d.Outputs[0].Name = "Bad_Name" }), e.CodeInvalidCatalog},
		{"non-canonical digest", mutate(func(d *releaseview.Description) { d.Outputs[0].Digest = "sha256:ABC" }), e.CodeInvalidCatalog},
		{"empty digest", mutate(func(d *releaseview.Description) { d.Outputs[2].Digest = "" }), e.CodeInvalidCatalog},
		{"tag reference", mutate(func(d *releaseview.Description) {
			d.Outputs[0].Reference = "registry.example.com/nvke/seed-bundle:latest"
		}), e.CodeInvalidCatalog},
		{"scheme reference", mutate(func(d *releaseview.Description) {
			d.Outputs[0].Reference = "oci://registry.example.com/nvke/seed-bundle@" + digestOf("1")
		}), e.CodeInvalidCatalog},
		{"reference digest differs", mutate(func(d *releaseview.Description) {
			d.Outputs[0].Reference = "registry.example.com:5000/nvke/seed-bundle@" + digestOf("7")
		}), e.CodeInvalidCatalog},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			facts, err := FactsFromDescription(test.desc)
			if test.code != "" {
				requireCode(t, err, test.code)
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			for _, output := range test.desc.Outputs {
				held := facts.outputs[output.Name]
				if held.digest != output.Digest {
					t.Fatalf("digest of %s = %q", output.Name, held.digest)
				}
				if output.Reference == "" && held.ociURL != "" {
					t.Fatalf("synthesized ociURL %q for %s", held.ociURL, output.Name)
				}
			}
			if got := facts.outputs["nvke-seed-bundle"].ociURL; len(test.desc.Outputs) > 0 && got != "oci://registry.example.com:5000/nvke/seed-bundle" {
				t.Fatalf("ociURL = %q", got)
			}
		})
	}
}

func TestDecodeDescription(t *testing.T) {
	good, err := json.Marshal(description())
	if err != nil {
		t.Fatal(err)
	}
	wrongVersion := description()
	wrongVersion.SchemaVersion = "nvkr.dev/release-description/v0"
	wrongBytes, _ := json.Marshal(wrongVersion)
	tests := []struct {
		name string
		raw  string
		code e.Code
	}{
		{"valid", string(good), ""},
		{"empty", "", e.CodeInvalidCatalog},
		{"unknown field", strings.Replace(string(good), "{", `{"surprise":1,`, 1), e.CodeInvalidCatalog},
		{"duplicate member", strings.Replace(string(good), "{", `{"inspection":"a","inspection":"b",`, 1), e.CodeInvalidCatalog},
		{"trailing value", string(good) + " {}", e.CodeInvalidCatalog},
		{"case-folded duplicate", strings.Replace(string(good), "{", `{"inspection":"a","INSPECTION":"b",`, 1), e.CodeInvalidCatalog},
		{"folded-only member", strings.Replace(string(good), `"schemaVersion"`, `"SCHEMAVERSION"`, 1), e.CodeInvalidCatalog},
		{"folded output digest alias", strings.Replace(string(good), `"digest"`, `"digest":"`+digestOf("7")+`","DIGEST"`, 1), e.CodeInvalidCatalog},
		{"folded-only output digest", strings.Replace(string(good), `"digest"`, `"DIGEST"`, 1), e.CodeInvalidCatalog},
		{"wrong schema version", string(wrongBytes), e.CodeInvalidCatalog},
		{"not json", "outputs: []", e.CodeInvalidCatalog},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			desc, err := DecodeDescription([]byte(test.raw))
			if test.code != "" {
				requireCode(t, err, test.code)
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(desc.Outputs) != 3 || desc.Outputs[0].Digest != digestOf("1") {
				t.Fatalf("decoded = %+v", desc)
			}
		})
	}
}

func pinSource(raw []byte) SchemaRef { return SchemaRef{Pin: "s", SHA256: sumOf(raw)} }

func compile(t *testing.T, schema string) *Schema {
	t.Helper()
	compiled, err := CompileSchema([]byte(schema), pinSource([]byte(schema)))
	if err != nil {
		t.Fatal(err)
	}
	return compiled
}

func TestCompileSchema(t *testing.T) {
	const head = `{"$schema":"` + testDialect + `",`
	tests := []struct {
		name   string
		schema string
		want   string // digest override; empty means the real digest
		code   e.Code
	}{
		{"valid", head + `"type":"object"}`, "", ""},
		{"large integer", head + `"maximum":18446744073709551616}`, "", ""},
		{"precise decimal", head + `"const":0.10000000000000000001}`, "", ""},
		{"large exponent", head + `"const":1e400}`, "", ""},
		{"trailing comma", head + `"type":"object",}`, "", e.CodeInvalidCatalog},
		{"comment", head + `"type":"object" # comment` + "\n}", "", e.CodeInvalidCatalog},
		{"octal spelling", head + `"maxLength":017}`, "", e.CodeInvalidCatalog},
		{"BOM", "\xef\xbb\xbf" + head + `"type":"object"}`, "", e.CodeInvalidCatalog},
		{"internal ref", head + `"$defs":{"d":{"type":"string"}},"properties":{"a":{"$ref":"#/$defs/d"}}}`, "", ""},
		{"property named ref", head + `"properties":{"$ref":{"type":"string"}}}`, "", ""},
		{"const instance ref", head + `"const":{"$ref":"release"}}`, "", ""},
		{"examples instance ref", head + `"examples":[{"$ref":"https://example.com/x.json"}]}`, "", ""},
		{"instance keywords", head + `"enum":[{"$schema":"other"}],"default":{"$dynamicRef":"remote"}}`, "", ""},
		{"property named const with ref", head + `"properties":{"const":{"$ref":"https://example.com/s.json"}}}`, "", e.CodeInvalidCatalog},
		{"hash mismatch", head + `"type":"object"}`, digestOf("0"), e.CodeFetchFailed},
		{"malformed pin digest", head + `"type":"object"}`, "sha256:abc", e.CodeInvalidCatalog},
		{"missing dialect", `{"type":"object"}`, "", e.CodeInvalidCatalog},
		{"other dialect", `{"$schema":"http://json-schema.org/draft-07/schema#","type":"object"}`, "", e.CodeInvalidCatalog},
		{"embedded resource other dialect", head + `"$defs":{"embedded":{"$id":"embedded","$schema":"http://json-schema.org/draft-07/schema#","type":"string"}}}`, "", e.CodeInvalidCatalog},
		{"not json", `type: object`, "", e.CodeInvalidCatalog},
		{"not an object", `[]`, "", e.CodeInvalidCatalog},
		{"duplicate member", head + `"type":"object","type":"string"}`, "", e.CodeInvalidCatalog},
		{"https ref", head + `"properties":{"a":{"$ref":"https://example.com/s.json"}}}`, "", e.CodeInvalidCatalog},
		{"file ref", head + `"properties":{"a":{"$ref":"other.json"}}}`, "", e.CodeInvalidCatalog},
		{"file ref with fragment", head + `"properties":{"a":{"$ref":"other.json#/x"}}}`, "", e.CodeInvalidCatalog},
		{"ref in unused anyOf branch", head + `"anyOf":[{"type":"string"},{"$ref":"https://example.com/s.json"}]}`, "", e.CodeInvalidCatalog},
		{"ref inside defs", head + `"$defs":{"d":{"$ref":"https://example.com/s.json"}}}`, "", e.CodeInvalidCatalog},
		{"dynamic ref", head + `"$dynamicRef":"https://example.com/s.json"}`, "", e.CodeInvalidCatalog},
		{"nested metaschema", head + `"properties":{"a":{"$schema":"https://example.com/meta","type":"string"}}}`, "", e.CodeInvalidCatalog},
		{"bad keyword value", head + `"type":5}`, "", e.CodeInvalidCatalog},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			want := test.want
			if want == "" {
				want = sumOf([]byte(test.schema))
			}
			schema, err := CompileSchema([]byte(test.schema), SchemaRef{Pin: "s", SHA256: want})
			if test.code != "" {
				requireCode(t, err, test.code)
				if schema != nil {
					t.Fatal("refused schema must be nil")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if schema.SHA256() != sumOf([]byte(test.schema)) {
				t.Fatalf("SHA256 = %q", schema.SHA256())
			}
			if schema.loader.attempts != 0 {
				t.Fatalf("external reads = %d", schema.loader.attempts)
			}
		})
	}
}

func TestCompileSchemaSource(t *testing.T) {
	raw := []byte(`{"$schema":"` + testDialect + `"}`)
	sum := sumOf(raw)
	tests := []struct {
		name   string
		source SchemaRef
		code   e.Code
	}{
		{"pin", SchemaRef{Pin: "s", SHA256: sum}, ""},
		{"file", SchemaRef{File: "s.json", SHA256: sum}, ""},
		{"neither", SchemaRef{SHA256: sum}, e.CodeInvalidCatalog},
		{"both", SchemaRef{Pin: "s", File: "s.json", SHA256: sum}, e.CodeInvalidCatalog},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			schema, err := CompileSchema(raw, test.source)
			if test.code != "" {
				requireCode(t, err, test.code)
				if schema != nil {
					t.Fatal("refused schema must be nil")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestCompileSchemaHashBeforeParse(t *testing.T) {
	// Unparseable bytes with the wrong hash report the hash, not a parse error.
	_, err := CompileSchema([]byte("not json"), SchemaRef{Pin: "s", SHA256: digestOf("0")})
	requireCode(t, err, e.CodeFetchFailed)
	_, err = CompileSchema(make([]byte, MaxSchemaBytes+1), SchemaRef{Pin: "s", SHA256: digestOf("0")})
	requireCode(t, err, e.CodeInvalidCatalog)
}

func TestFillGoldenAndRoundTrip(t *testing.T) {
	spec, err := DecodeSpec(readFile(t, "nvke-install.spec.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	raw := readFile(t, "nvke-install.schema.json")
	schema, err := CompileSchema(raw, SchemaRef{Pin: "nvke-install-schema", SHA256: sumOf(raw)})
	if err != nil {
		t.Fatal(err)
	}
	facts := mustFacts(t, description())
	got, err := Fill(spec, facts, schema)
	if err != nil {
		t.Fatal(err)
	}
	if want := readFile(t, "nvke-install.golden.yaml"); string(got) != string(want) {
		t.Fatalf("golden mismatch:\n%s", got)
	}
	again, err := Fill(spec, facts, schema)
	if err != nil || string(again) != string(got) {
		t.Fatalf("Fill is not deterministic: %v", err)
	}
	if schema.loader.attempts != 0 {
		t.Fatalf("external reads = %d", schema.loader.attempts)
	}
}

func TestFillSchemaFailures(t *testing.T) {
	raw := readFile(t, "nvke-install.schema.json")
	schema, err := CompileSchema(raw, SchemaRef{Pin: "s", SHA256: sumOf(raw)})
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name     string
		template string
		desc     func(*releaseview.Description)
		code     e.Code
	}{
		{"wrong type for seed.digest", "  apiVersion: nvke.nvidia.com/v1alpha1\n  kind: NVKEInstallManifest\n  metadata: {name: nvke}\n  siteNodeProvider: provisioned\n  seed: {deploymentTool: helmfile, location: {$from: /outputs/nvke-seed-bundle/ociURL}, digest: 5}\n", nil, e.CodeInvalidCatalog},
		{"missing required field", "  apiVersion: nvke.nvidia.com/v1alpha1\n  kind: NVKEInstallManifest\n  metadata: {name: nvke}\n  siteNodeProvider: provisioned\n", nil, e.CodeInvalidCatalog},
		{"extra field", "  apiVersion: nvke.nvidia.com/v1alpha1\n  kind: NVKEInstallManifest\n  metadata: {name: nvke}\n  siteNodeProvider: provisioned\n  other: 1\n  seed: {deploymentTool: helmfile, location: {$from: /outputs/nvke-seed-bundle/ociURL}, digest: {$from: /outputs/nvke-seed-bundle/digest}}\n", nil, e.CodeInvalidCatalog},
		{"stray location refused before schema", "  apiVersion: nvke.nvidia.com/v1alpha1\n  kind: NVKEInstallManifest\n  metadata: {name: nvke}\n  siteNodeProvider: provisioned\n  seed: {deploymentTool: helmfile, location: oci://registry.example.com/other, digest: {$from: /outputs/nvke-seed-bundle/digest}}\n", nil, e.CodeInvalidCatalog},
		{"missing output", "  apiVersion: nvke.nvidia.com/v1alpha1\n  kind: NVKEInstallManifest\n  metadata: {name: nvke}\n  siteNodeProvider: provisioned\n  seed: {deploymentTool: helmfile, location: {$from: /outputs/nvke-seed-bundle/ociURL}, digest: {$from: /outputs/nvke-seed-bundle/digest}}\n",
			func(d *releaseview.Description) { d.Outputs = d.Outputs[1:] }, e.CodeReleaseIncomplete},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			spec, err := DecodeSpec(specWith(test.template))
			if err != nil {
				t.Fatal(err)
			}
			desc := description()
			if test.desc != nil {
				test.desc(&desc)
			}
			got, err := Fill(spec, mustFacts(t, desc), schema)
			requireCode(t, err, test.code)
			if test.name == "stray location refused before schema" && !strings.Contains(err.Error(), "is a location or digest that is not an output of the Release") {
				t.Fatalf("expected location error, got %v", err)
			}
			if test.name == "stray location refused before schema" {
				control := strings.Replace(test.template, "location: oci://registry.example.com/other", "location: {$literal: oci://registry.example.com/other}", 1)
				validSpec, decodeErr := DecodeSpec(specWith(control))
				if decodeErr != nil {
					t.Fatal(decodeErr)
				}
				if _, fillErr := Fill(validSpec, mustFacts(t, desc), schema); fillErr != nil {
					t.Fatalf("literal location control failed schema validation: %v", fillErr)
				}
			}
			if got != nil {
				t.Fatal("a failed Fill must return no bytes")
			}
		})
	}
}

func TestFillInstanceProjection(t *testing.T) {
	// Each row checks the schema's view of one scalar: the schema constrains
	// field v, and Fill succeeds exactly when the projected value satisfies it.
	tests := []struct {
		name     string
		value    string
		property string
		code     e.Code
	}{
		{"0755 is integer 493", "0755", `{"type":"integer","const":493}`, ""},
		{"0755 is not 755", "0755", `{"const":755}`, e.CodeInvalidCatalog},
		{"0755 is not a string", "0755", `{"type":"string"}`, e.CodeInvalidCatalog},
		{"quoted 0755 is a string", `"0755"`, `{"type":"string","const":"0755"}`, ""},
		{"1.10 is number 1.1", "1.10", `{"type":"number","const":1.1}`, ""},
		{"1.10 is not a string", "1.10", `{"type":"string"}`, e.CodeInvalidCatalog},
		{"hex integer", "0x1F", `{"type":"integer","const":31}`, ""},
		{"on is a string", "on", `{"type":"string","const":"on"}`, ""},
		{"true is a boolean", "true", `{"type":"boolean"}`, ""},
		{"null", "null", `{"type":"null"}`, ""},
		{"explicit null", "!!null ~", `{"type":"null"}`, ""},
		{"invalid explicit null", "!!null bogus", `{}`, e.CodeInvalidCatalog},
		{"invalid explicit null representation", "!!null invalid", `{"type":"null"}`, e.CodeInvalidCatalog},
		{"explicit timestamp", "!!timestamp 2001-12-14", `{"type":"string","const":"2001-12-14"}`, ""},
		{"invalid explicit timestamp", "!!timestamp bogus", `{}`, e.CodeInvalidCatalog},
		{"invalid explicit timestamp location", "!!timestamp oci://registry.example.com/other", `{}`, e.CodeInvalidCatalog},
		{"timestamp is a string", "2001-12-14", `{"type":"string","const":"2001-12-14"}`, ""},
		{"large uint64 is exact", "18446744073709551615", `{"type":"integer","const":18446744073709551615}`, ""},
		{"infinity refused", ".inf", `{}`, e.CodeInvalidCatalog},
		{"negative infinity refused", "-.inf", `{}`, e.CodeInvalidCatalog},
		{"nan refused", ".nan", `{}`, e.CodeInvalidCatalog},
		{"precision loss refused", "1.00000000000000001", `{}`, e.CodeInvalidCatalog},
		{"hex float precision loss refused", "!!float 0x20000000000001", `{}`, e.CodeInvalidCatalog},
		{"exact hex float accepted", "!!float 0x20000000000000", `{"const":9007199254740992}`, ""},
		{"large exact hex float accepted", "!!float 0x1000000000000000", `{"const":1152921504606846976}`, ""},
		{"large exact hex float rejects rounded const", "!!float 0x1000000000000000", `{"const":1152921504606847000}`, e.CodeInvalidCatalog},
		{"octal float precision loss refused", "!!float 0400000000000000001", `{}`, e.CodeInvalidCatalog},
		{"underflow refused", "1e-400", `{}`, e.CodeInvalidCatalog},
		{"subnormal refused", "1e-320", `{}`, e.CodeInvalidCatalog},
		{"zero float accepted", "0.0", `{"const":0}`, ""},
		{"zero exponent accepted", "0e5", `{"const":0}`, ""},
		{"quoted long float is a string", `"1.00000000000000001"`, `{"type":"string"}`, ""},
		{"overflowing float resolves as a string", "1e400", `{"type":"string"}`, ""},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			raw := `{"$schema":"` + testDialect + `","properties":{"v":` + test.property + `},"required":["v"]}`
			schema := compile(t, raw)
			spec, err := DecodeSpec(specWith("  v: " + test.value + "\n"))
			if err != nil {
				t.Fatal(err)
			}
			got, err := Fill(spec, mustFacts(t, description()), schema)
			if test.code != "" {
				requireCode(t, err, test.code)
				if got != nil {
					t.Fatal("a failed Fill must return no bytes")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if want := "v: " + test.value + "\n"; string(got) != want {
				t.Fatalf("got %q, want %q", got, want)
			}
		})
	}
}

func TestFillRefusesNilAndMismatchedSchema(t *testing.T) {
	schema := compile(t, `{"$schema":"`+testDialect+`"}`)
	spec, err := DecodeSpec(specWith("  a: b\n"))
	if err != nil {
		t.Fatal(err)
	}
	facts := mustFacts(t, description())
	for name, call := range map[string]func() ([]byte, error){
		"nil spec":   func() ([]byte, error) { return Fill(nil, facts, schema) },
		"nil schema": func() ([]byte, error) { return Fill(spec, facts, nil) },
	} {
		got, err := call()
		requireCode(t, err, e.CodeInternal)
		if got != nil {
			t.Fatalf("%s: returned bytes", name)
		}
	}
	fileSpec, err := DecodeSpec([]byte("apiVersion: nvkr.dev/release-export/v1\nkind: ReleaseExport\nname: t\nschema: {file: s.json, sha256: " + digestOf("a") + "}\noutput: {format: yaml}\ntemplate: {a: b}\n"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := Fill(fileSpec, facts, schema)
	requireCode(t, err, e.CodeInvalidCatalog)
	if got != nil {
		t.Fatal("returned bytes for a schema that is not the spec's file")
	}
}

func TestFillBindsSpecToSchema(t *testing.T) {
	raw := []byte(`{"$schema":"` + testDialect + `"}`)
	sum := sumOf(raw)
	compileFrom := func(source SchemaRef) *Schema {
		schema, err := CompileSchema(raw, source)
		if err != nil {
			t.Fatal(err)
		}
		return schema
	}
	specText := func(schema string) *Spec {
		spec, err := DecodeSpec([]byte("apiVersion: nvkr.dev/release-export/v1\nkind: ReleaseExport\nname: t\nschema: " + schema + "\noutput: {format: yaml}\ntemplate: {a: b}\n"))
		if err != nil {
			t.Fatal(err)
		}
		return spec
	}
	mutated := func(decoded, replacement string) *Spec {
		spec := specText(decoded)
		spec.Schema = SchemaRef{Pin: replacement}
		return spec
	}
	tests := []struct {
		name   string
		spec   *Spec
		schema *Schema
		code   e.Code
	}{
		{"pin matches", specText("{pin: s}"), compileFrom(SchemaRef{Pin: "s", SHA256: sum}), ""},
		{"mutated pin retains decoded match", mutated("{pin: s}", "other"), compileFrom(SchemaRef{Pin: "s", SHA256: sum}), ""},
		{"mutated pin cannot authorize mismatch", mutated("{pin: s}", "other"), compileFrom(SchemaRef{Pin: "other", SHA256: sum}), e.CodeInvalidCatalog},
		{"file matches", specText("{file: s.json, sha256: " + sum + "}"), compileFrom(SchemaRef{File: "s.json", SHA256: sum}), ""},
		{"pin spec, other pin", specText("{pin: s}"), compileFrom(SchemaRef{Pin: "other", SHA256: sum}), e.CodeInvalidCatalog},
		{"pin spec, file schema", specText("{pin: s}"), compileFrom(SchemaRef{File: "s.json", SHA256: sum}), e.CodeInvalidCatalog},
		{"pin spec, unbound schema", specText("{pin: s}"), &Schema{compiled: compileFrom(SchemaRef{Pin: "s", SHA256: sum}).compiled, sha256: sum}, e.CodeInvalidCatalog},
		{"file spec, pin schema", specText("{file: s.json, sha256: " + sum + "}"), compileFrom(SchemaRef{Pin: "s", SHA256: sum}), e.CodeInvalidCatalog},
		{"file spec, other file", specText("{file: s.json, sha256: " + sum + "}"), compileFrom(SchemaRef{File: "t.json", SHA256: sum}), e.CodeInvalidCatalog},
		{"file spec, other sha256", specText("{file: s.json, sha256: " + digestOf("a") + "}"), compileFrom(SchemaRef{File: "s.json", SHA256: sum}), e.CodeFetchFailed},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := Fill(test.spec, mustFacts(t, description()), test.schema)
			if test.code != "" {
				requireCode(t, err, test.code)
				if got != nil {
					t.Fatal("a refused Fill must return no bytes")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestLocalSchema(t *testing.T) {
	raw := readFile(t, "nvke-install.schema.json")
	specFor := func(file, sum string) *Spec {
		spec, err := DecodeSpec([]byte("apiVersion: nvkr.dev/release-export/v1\nkind: ReleaseExport\nname: t\nschema: {file: " + file + ", sha256: " + sum + "}\noutput: {format: yaml}\ntemplate: {a: b}\n"))
		if err != nil {
			t.Fatal(err)
		}
		return spec
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "s.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "big.json"), make([]byte, MaxSchemaBytes+1), 0o600); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "real.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "real.json"), filepath.Join(dir, "link.json")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "sub.json"), 0o700); err != nil {
		t.Fatal(err)
	}
	specPath := filepath.Join(dir, "spec.yaml")
	mutated := specFor("s.json", sumOf(raw))
	mutated.Schema = SchemaRef{File: "none.json", SHA256: digestOf("0")}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()

	tests := []struct {
		name string
		ctx  context.Context
		spec *Spec
		code e.Code
	}{
		{"ok", context.Background(), specFor("s.json", sumOf(raw)), ""},
		{"mutated schema uses decoded file", context.Background(), mutated, ""},
		{"hash mismatch", context.Background(), specFor("s.json", digestOf("0")), e.CodeFetchFailed},
		{"symlink", context.Background(), specFor("link.json", sumOf(raw)), e.CodeInvalidCatalog},
		{"directory", context.Background(), specFor("sub.json", sumOf(raw)), e.CodeInvalidCatalog},
		{"missing", context.Background(), specFor("none.json", sumOf(raw)), e.CodeInvalidCatalog},
		{"too large", context.Background(), specFor("big.json", sumOf(raw)), e.CodeInvalidCatalog},
		{"canceled", canceled, specFor("s.json", sumOf(raw)), e.CodeTimeout},
		{"pinned spec", context.Background(), mustSpec(t, "  a: b\n"), e.CodeInvalidCatalog},
		{"nil spec", context.Background(), nil, e.CodeInvalidCatalog},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			schema, err := LocalSchema(test.ctx, specPath, test.spec)
			if test.code != "" {
				requireCode(t, err, test.code)
				if schema != nil {
					t.Fatal("refused schema must be nil")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if schema.SHA256() != sumOf(raw) {
				t.Fatalf("SHA256 = %q", schema.SHA256())
			}
		})
	}
}

func mustSpec(t *testing.T, template string) *Spec {
	t.Helper()
	spec, err := DecodeSpec(specWith(template))
	if err != nil {
		t.Fatal(err)
	}
	return spec
}

func TestRequirePinnedSchema(t *testing.T) {
	local, err := DecodeSpec([]byte("apiVersion: nvkr.dev/release-export/v1\nkind: ReleaseExport\nname: t\nschema: {file: s.json, sha256: " + digestOf("a") + "}\noutput: {format: yaml}\ntemplate: {a: b}\n"))
	if err != nil {
		t.Fatal(err)
	}
	requireCode(t, RequirePinnedSchema(local), e.CodeInvalidCatalog)
	local.Schema = SchemaRef{Pin: "s"}
	requireCode(t, RequirePinnedSchema(local), e.CodeInvalidCatalog)
	requireCode(t, RequirePinnedSchema(nil), e.CodeInvalidCatalog)
	pinned := mustSpec(t, "  a: b\n")
	pinned.Schema = SchemaRef{File: "s.json", SHA256: digestOf("a")}
	if err := RequirePinnedSchema(pinned); err != nil {
		t.Fatal(err)
	}
}
