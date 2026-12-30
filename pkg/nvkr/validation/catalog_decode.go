// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package validation

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"go.yaml.in/yaml/v3"
)

func blobDigest(raw []byte) string { sum := sha256.Sum256(raw); return hex.EncodeToString(sum[:]) }
func decodeDocument(raw []byte, target any) error {
	decoder := yaml.NewDecoder(bytes.NewReader(raw))
	var node yaml.Node
	if err := decoder.Decode(&node); err != nil {
		return e.Wrap(e.CodeUsage, err, "decoding validation document")
	}
	var extra yaml.Node
	if err := decoder.Decode(&extra); err != io.EOF {
		return usage("validation requires exactly one document")
	}
	// A refusal names the line and column it found, not the document's text,
	// so an author can find any field it concerns.
	at := func(n *yaml.Node, message string) error {
		return e.New(e.CodeUsage, "line %d column %d: %s", n.Line, n.Column, message)
	}
	var walk func(*yaml.Node, int) error
	walk = func(n *yaml.Node, depth int) error {
		if depth > 64 || n.Kind == yaml.AliasNode || n.Anchor != "" || n.Tag == "!!null" {
			return at(n, "aliases, anchors, nulls and excessive nesting are forbidden")
		}
		// Documents are JSON-shaped: every node must resolve to a JSON type.
		// Normalization would otherwise rewrite a value into different text, such
		// as an unquoted date 2026-12-15 into 2026-12-15T00:00:00Z, or read an
		// application tag such as !custom as plain text, which a string field
		// then accepts.
		if !jsonTags[n.Kind][n.Tag] {
			return at(n, "values must be JSON strings, numbers, booleans, lists or maps; quote text such as dates, and use no other YAML tags")
		}
		if n.Kind == yaml.MappingNode {
			keys := map[string]bool{}
			for i := 0; i < len(n.Content); i += 2 {
				k := n.Content[i]
				if k.Kind != yaml.ScalarNode || k.Tag != "!!str" || k.Value == "<<" || keys[k.Value] {
					return at(k, "duplicate or invalid document key")
				}
				keys[k.Value] = true
			}
		}
		for _, child := range n.Content {
			if err := walk(child, depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	if err := walk(&node, 0); err != nil {
		return err
	}
	var value any
	if err := node.Decode(&value); err != nil {
		return e.Wrap(e.CodeUsage, err, "decoding validation values")
	}
	if err := exactDocumentFields(value, reflect.TypeOf(target).Elem()); err != nil {
		return err
	}
	normalized, err := json.Marshal(value)
	if err != nil {
		return e.Wrap(e.CodeUsage, err, "normalizing validation document")
	}
	strict := json.NewDecoder(bytes.NewReader(normalized))
	strict.DisallowUnknownFields()
	if err := strict.Decode(target); err != nil {
		return e.Wrap(e.CodeUsage, err, "invalid validation fields")
	}
	return nil
}
func safeEntryPath(path string) bool {
	if !pathText(path) || filepath.IsAbs(path) || strings.Contains(path, "\\") || filepath.Clean(path) != path {
		return false
	}
	parts := strings.Split(path, "/")
	if len(parts) > 17 {
		return false
	}
	for _, part := range parts {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}
func readRegular(ctx context.Context, file *os.File, limit int) ([]byte, error) {
	if ctx == nil {
		return nil, usage("document read requires context")
	}
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > int64(limit) {
		return nil, usage("document must be a bounded regular file")
	}
	var out bytes.Buffer
	buffer := make([]byte, 32<<10)
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		n, err := file.Read(buffer)
		if out.Len()+n > limit {
			return nil, usage("document exceeds byte limit")
		}
		out.Write(buffer[:n])
		if err == io.EOF {
			return out.Bytes(), nil
		}
		if err != nil {
			return nil, err
		}
	}
}

// encoding/json accepts case-insensitive field aliases; authored schemas do not.
func exactDocumentFields(value any, schema reflect.Type) error {
	if value == nil {
		return usage("null document value")
	}
	switch schema.Kind() {
	case reflect.Pointer:
		return exactDocumentFields(value, schema.Elem())
	case reflect.Struct:
		object, ok := value.(map[string]any)
		if !ok {
			return usage("expected document object")
		}
		fields := map[string]reflect.Type{}
		var collect func(reflect.Type)
		collect = func(t reflect.Type) {
			for i := 0; i < t.NumField(); i++ {
				f := t.Field(i)
				if f.Anonymous {
					collect(f.Type)
					continue
				}
				name := strings.Split(f.Tag.Get("json"), ",")[0]
				if name != "" && name != "-" {
					fields[name] = f.Type
				}
			}
		}
		collect(schema)
		for name, child := range object {
			field, ok := fields[name]
			if !ok {
				return usage("unknown document field: " + name)
			}
			if err := exactDocumentFields(child, field); err != nil {
				return err
			}
		}
	case reflect.Map:
		object, ok := value.(map[string]any)
		if !ok {
			return usage("expected role object")
		}
		for _, child := range object {
			if err := exactDocumentFields(child, schema.Elem()); err != nil {
				return err
			}
		}
	case reflect.Slice:
		values, ok := value.([]any)
		if !ok {
			return usage("expected document list")
		}
		for _, child := range values {
			if err := exactDocumentFields(child, schema.Elem()); err != nil {
				return err
			}
		}
	}
	return nil
}

// jsonTags lists, for each node kind, the resolved tags that have a JSON type.
// A document node carries no tag; nulls are refused separately.
var jsonTags = map[yaml.Kind]map[string]bool{
	yaml.DocumentNode: {"": true},
	yaml.MappingNode:  {"!!map": true},
	yaml.SequenceNode: {"!!seq": true},
	yaml.ScalarNode:   {"!!str": true, "!!int": true, "!!float": true, "!!bool": true},
}
