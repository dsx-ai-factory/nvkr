// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package releaseexport

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/dsx-ai-factory/nvkr/internal/documentpath"
	"github.com/dsx-ai-factory/nvkr/internal/securepath"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/santhosh-tekuri/jsonschema/v6"
	"go.yaml.in/yaml/v3"
)

const (
	// MaxSchemaBytes bounds schema bytes read or compiled.
	MaxSchemaBytes = 4 << 20

	// SchemaDialect is the single dialect CompileSchema admits (ADR-33 section 3).
	// The JSON or YAML schema document must declare it in $schema; the lock
	// pins only the exact source bytes.
	SchemaDialect = "https://json-schema.org/draft/2020-12/schema"

	// schemaResourceURL names the root schema inside the compiler. Nothing is
	// ever fetched from it: the document is registered directly.
	schemaResourceURL = "https://schema.invalid/nvkr-release-export.json"
)

// denyLoader refuses every external load and counts the attempts.
type denyLoader struct{ attempts int }

func (loader *denyLoader) Load(url string) (any, error) {
	loader.attempts++
	return nil, errors.New("external schema loading is disabled: " + url)
}

// Schema is a compiled, hash-checked JSON Schema. It is created only by
// CompileSchema, which checks the bytes against their SHA-256 first.
type Schema struct {
	compiled *jsonschema.Schema
	sha256   string
	source   SchemaRef
	loader   *denyLoader
}

// SHA256 returns the digest of the exact schema bytes.
func (schema *Schema) SHA256() string { return schema.sha256 }

// CompileSchema checks raw against source.SHA256 before parsing it, then
// decodes JSON or YAML and compiles it offline under the single admitted dialect, which the
// schema must declare in $schema. Remote and external references, and every
// external or metaschema load, are refused. source names where the bytes came
// from: exactly one of Pin or File, which Fill later compares to the spec.
// For a pin, the caller must resolve its SHA-256 from a trusted lock entry;
// this package only checks the supplied bytes against the supplied digest.
func CompileSchema(raw []byte, source SchemaRef) (*Schema, error) {
	if (source.Pin == "") == (source.File == "") {
		return nil, e.New(e.CodeInvalidCatalog, "release export schema source must name exactly one of a pin or a file")
	}
	wantSHA256 := source.SHA256
	if !canonical.IsDigest(wantSHA256) {
		return nil, e.New(e.CodeInvalidCatalog, "release export schema digest must be sha256:<64 lowercase hex>")
	}
	if len(raw) == 0 || len(raw) > MaxSchemaBytes {
		return nil, e.New(e.CodeInvalidCatalog, "release export schema must contain 1 to %d bytes", MaxSchemaBytes)
	}
	sum := sha256.Sum256(raw)
	got := "sha256:" + hex.EncodeToString(sum[:])
	if got != wantSHA256 {
		return nil, e.New(e.CodeFetchFailed, "release export schema bytes do not match the pinned SHA-256")
	}
	document, err := decodeSchemaDocument(raw)
	if err != nil {
		return nil, e.Wrap(e.CodeInvalidCatalog, err, "parsing release export schema")
	}
	root, ok := document.(map[string]any)
	if !ok {
		return nil, e.New(e.CodeInvalidCatalog, "release export schema must be an object")
	}
	if declared, _ := root["$schema"].(string); declared != SchemaDialect {
		return nil, e.New(e.CodeInvalidCatalog, "release export schema must declare $schema %q", SchemaDialect)
	}
	if err := refuseExternalRefs(document); err != nil {
		return nil, err
	}
	loader := &denyLoader{}
	compiler := jsonschema.NewCompiler()
	compiler.UseLoader(loader)
	if err := compiler.AddResource(schemaResourceURL, document); err != nil {
		return nil, e.Wrap(e.CodeInvalidCatalog, err, "registering release export schema")
	}
	compiled, err := compiler.Compile(schemaResourceURL)
	if err != nil {
		return nil, e.Wrap(e.CodeInvalidCatalog, err, "compiling release export schema")
	}
	if loader.attempts != 0 {
		return nil, e.New(e.CodeInvalidCatalog, "release export schema requires an external load")
	}
	return &Schema{compiled: compiled, sha256: got, source: source, loader: loader}, nil
}

// decodeSchemaDocument preserves the existing JSON path. YAML uses the same
// bounded, strict decoder and exact JSON projection as export templates; neither
// duplicate keys nor YAML references can disappear during conversion.
func decodeSchemaDocument(raw []byte) (any, error) {
	trimmed := bytes.TrimSpace(raw)
	if json.Valid(raw) || bytes.HasPrefix(trimmed, []byte("{")) || bytes.HasPrefix(trimmed, []byte("\xef\xbb\xbf")) {
		if err := canonical.ValidateJSONDocument(raw); err != nil {
			return nil, err
		}
	} else {
		node, err := documentpath.Decode(raw)
		if err != nil {
			return nil, err
		}
		if err := validateSchemaNumbers(node); err != nil {
			return nil, err
		}
		value, err := project(node)
		if err != nil {
			return nil, err
		}
		raw, err = json.Marshal(value)
		if err != nil {
			return nil, err
		}
	}
	return jsonschema.UnmarshalJSON(bytes.NewReader(raw))
}

// validateSchemaNumbers rejects YAML number spellings with different JSON
// meanings and plain strings that Go's numeric parser recognizes as numbers.
func validateSchemaNumbers(node *yaml.Node) error {
	if node.Kind == yaml.ScalarNode {
		switch node.Tag {
		case "!!int", "!!float":
			if !json.Valid([]byte(node.Value)) {
				return e.New(e.CodeInvalidCatalog, "schema number %q must use JSON decimal syntax", node.Value)
			}
		case "!!str":
			if node.Style == 0 {
				_, err := strconv.ParseFloat(node.Value, 64)
				if err == nil || errors.Is(err, strconv.ErrRange) {
					return e.New(e.CodeInvalidCatalog, "schema string %q looks like a number; quote it", node.Value)
				}
			}
		}
	}
	for _, child := range node.Content {
		if err := validateSchemaNumbers(child); err != nil {
			return err
		}
	}
	return nil
}

// refuseExternalRefs checks dialect declarations and references in every branch.
func refuseExternalRefs(value any) error {
	return walkSchema(value, false)
}

func walkSchema(value any, schemaMap bool) error {
	switch node := value.(type) {
	case map[string]any:
		for key, child := range node {
			if schemaMap {
				if err := walkSchema(child, false); err != nil {
					return err
				}
				continue
			}
			switch key {
			case "const", "enum", "default", "examples":
				continue
			}
			if text, ok := child.(string); ok && key == "$schema" && text != SchemaDialect {
				return e.New(e.CodeInvalidCatalog, "release export schema declares unsupported dialect %q", text)
			}
			if text, ok := child.(string); ok && (key == "$ref" || key == "$dynamicRef" || key == "$recursiveRef") && !strings.HasPrefix(text, "#") {
				return e.New(e.CodeInvalidCatalog, "release export schema %s %q is not a same-document reference; remote and external references are refused", key, text)
			}
			isSchemaMap := key == "$defs" || key == "definitions" || key == "properties" || key == "patternProperties" || key == "dependentSchemas"
			if err := walkSchema(child, isSchemaMap); err != nil {
				return err
			}
		}
	case []any:
		for _, child := range node {
			if err := walkSchema(child, false); err != nil {
				return err
			}
		}
	}
	return nil
}

func (schema *Schema) validate(instance any) error {
	if err := schema.compiled.Validate(instance); err != nil {
		return e.Wrap(e.CodeInvalidCatalog, err, "release export file fails its schema")
	}
	return nil
}

// Fill fills the spec's template from facts, validates the result against
// schema and returns the file bytes. It is the only function that returns file
// bytes, and it returns none when any check fails. For a spec that names its
// schema as a file, the schema must be that file.
// For a pin, the caller must resolve its SHA-256 from a trusted lock entry;
// this package only checks the supplied bytes against the supplied digest.
func Fill(spec *Spec, facts Facts, schema *Schema) ([]byte, error) {
	if spec == nil || schema == nil || schema.compiled == nil {
		return nil, e.New(e.CodeInternal, "release export fill requires a decoded spec and a compiled schema")
	}
	if spec.schema.Pin != schema.source.Pin || spec.schema.File != schema.source.File {
		return nil, e.New(e.CodeInvalidCatalog, "release export schema was not compiled from the schema the spec names")
	}
	if spec.schema.File != "" && spec.schema.SHA256 != schema.sha256 {
		return nil, e.New(e.CodeFetchFailed, "release export schema bytes do not match the spec's SHA-256")
	}
	node, err := render(spec, facts)
	if err != nil {
		return nil, err
	}
	instance, err := project(node)
	if err != nil {
		return nil, err
	}
	if err := schema.validate(instance); err != nil {
		return nil, err
	}
	switch spec.format {
	case "yaml":
		return encode(node)
	case "json":
		return encodeJSON(node, instance)
	default:
		return nil, invalid("output.format must be %q or %q", "yaml", "json")
	}
}

// RequirePinnedSchema refuses the local schema form, which a hosted export job
// must not accept.
func RequirePinnedSchema(spec *Spec) error {
	if spec == nil || spec.schema.Pin == "" {
		return e.New(e.CodeInvalidCatalog, "a hosted release export requires a pinned schema, not a local schema file")
	}
	return nil
}

// LocalSchema reads the schema file named by the spec from the spec's own
// directory and compiles it under the admitted dialect. The name is a plain
// base name and must be a regular file, not a symlink.
func LocalSchema(ctx context.Context, specPath string, spec *Spec) (*Schema, error) {
	if spec == nil || spec.schema.File == "" {
		return nil, e.New(e.CodeInvalidCatalog, "release export spec does not name a local schema file")
	}
	if err := checkBaseName(spec.schema.File, "schema.file"); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, e.Wrap(e.CodeTimeout, err, "reading release export schema")
	}
	path := filepath.Join(filepath.Dir(specPath), spec.schema.File)
	file, _, err := securepath.OpenRegular(path)
	if err != nil {
		return nil, e.Wrap(e.CodeInvalidCatalog, err, "reading release export schema")
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, MaxSchemaBytes+1))
	if err != nil {
		return nil, e.Wrap(e.CodeInvalidCatalog, err, "reading release export schema")
	}
	if err := ctx.Err(); err != nil {
		return nil, e.Wrap(e.CodeTimeout, err, "reading release export schema")
	}
	return CompileSchema(raw, spec.schema)
}
