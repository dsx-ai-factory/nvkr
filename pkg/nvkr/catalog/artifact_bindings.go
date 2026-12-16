// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package catalog

import (
	"bytes"
	"io"
	"sort"
	"strings"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/prealloc"
	"go.yaml.in/yaml/v3"
)

// artifactBindings describes names only. It does not establish recipe coverage;
// the pinned resolver owns component selection and binding target semantics.
type artifactBindings struct {
	names   map[string]string
	content string
}

func validateBindingsDeclaration(builder, name string) error {
	if name == "" {
		return nil
	}
	if builder != BuilderReleaseInventory {
		return e.New(e.CodeInvalidCatalog, "bindings %q requires builderType release-inventory", name)
	}
	return validateCatalogPath(name)
}

func (c Component) validateBindingsContent() error {
	if err := validateBindingsDeclaration(c.BuilderType, c.Bindings); err != nil {
		return err
	}
	if c.Bindings == "" {
		if c.BindingsContent != "" {
			return e.New(e.CodeInvalidCatalog, "bindingsContent requires bindings")
		}
		return nil
	}
	if err := ValidateFilePayload(c.Bindings, []byte(c.BindingsContent)); err != nil {
		return err
	}
	_, err := decodeArtifactBindings([]byte(c.BindingsContent), c.Bindings)
	return err
}

// ValidateInventoryBindings checks captured bindings against resolved Run output
// formats. It does not read the filesystem or interpret recipe selection.
func (c Component) ValidateInventoryBindings(formats map[string]string) error {
	if err := c.validateBindingsContent(); err != nil {
		return err
	}
	if c.Bindings == "" {
		return nil
	}
	bindings, err := decodeArtifactBindings([]byte(c.BindingsContent), c.Bindings)
	if err != nil {
		return err
	}
	return bindings.validateInventoryNames(formats)
}

// readArtifactBindings shares the catalog operation's bounded input provider.
func readArtifactBindings(p DataProvider, name string) (*artifactBindings, error) {
	if err := validateCatalogPath(name); err != nil {
		return nil, err
	}
	raw, err := p.ReadFile(name)
	if err != nil {
		return nil, e.Wrap(e.CodeInvalidCatalog, err, "reading bindings %q", name)
	}
	if err := ValidateFilePayload(name, raw); err != nil {
		return nil, err
	}
	return decodeArtifactBindings(raw, name)
}

func decodeArtifactBindings(raw []byte, name string) (*artifactBindings, error) {
	fail := func(entry, reason string) error {
		return e.New(e.CodeInvalidCatalog, "bindings %q entry %q: %s", name, entry, reason)
	}
	decoder := yaml.NewDecoder(bytes.NewReader(raw))
	var doc yaml.Node
	if err := decoder.Decode(&doc); err != nil {
		return nil, e.Wrap(e.CodeInvalidCatalog, err, "parsing bindings %q", name)
	}
	var extra yaml.Node
	if err := decoder.Decode(&extra); err != io.EOF {
		return nil, fail("document", "expected exactly one YAML document")
	}
	if len(doc.Content) != 1 {
		return nil, fail("document", "expected a mapping")
	}
	if err := validateBindingsNode(doc.Content[0], "document", 0, fail); err != nil {
		return nil, err
	}
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode {
		return nil, fail("document", "expected a mapping")
	}
	fields := map[string]*yaml.Node{}
	for i := 0; i < len(root.Content); i += 2 {
		fields[root.Content[i].Value] = root.Content[i+1]
	}
	for _, header := range []struct{ name, want string }{{"apiVersion", "aicr.run/v1beta1"}, {"kind", "ArtifactBindings"}} {
		value := fields[header.name]
		if value == nil || value.Kind != yaml.ScalarNode || value.Tag != "!!str" || value.Value != header.want {
			return nil, fail(header.name, "expected "+header.want)
		}
	}
	for i := 0; i < len(root.Content); i += 2 {
		key := root.Content[i].Value
		switch key {
		case "apiVersion", "kind", "charts", "images", "ignoredArtifacts":
		default:
			return nil, fail(key, "unknown field")
		}
	}
	result := &artifactBindings{names: map[string]string{}, content: string(raw)}
	for _, section := range []string{"charts", "images", "ignoredArtifacts"} {
		mapping := fields[section]
		if mapping == nil {
			continue
		}
		if mapping.Kind != yaml.MappingNode {
			return nil, fail(section, "expected a mapping")
		}
		for i := 0; i < len(mapping.Content); i += 2 {
			key, value := mapping.Content[i], mapping.Content[i+1]
			if key.Value == "" || strings.TrimSpace(key.Value) != key.Value {
				return nil, fail(section+"."+key.Value, "expected a nonempty name without surrounding whitespace")
			}
			if value.Kind != yaml.MappingNode {
				return nil, fail(section+"."+key.Value, "expected a binding mapping")
			}
			if previous, ok := result.names[key.Value]; ok {
				return nil, fail(key.Value, "ambiguous binding in "+previous+" and "+section)
			}
			result.names[key.Value] = section
		}
	}
	return result, nil
}

// validateInventoryNames checks the complete inventory, independent of component
// selection and architecture. The caller must first resolve each material to an
// output of this Run; formats are the output's helm-oci or oci format.
func (bindings *artifactBindings) validateInventoryNames(formats map[string]string) error {
	if bindings == nil {
		return e.New(e.CodeInvalidCatalog, "artifact bindings are missing")
	}
	names := make([]string, 0, prealloc.Hint(len(formats), len(bindings.names)))
	for name := range formats {
		names = append(names, name)
	}
	for name := range bindings.names {
		if _, ok := formats[name]; !ok {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	for _, name := range names {
		format, supplied := formats[name]
		section, bound := bindings.names[name]
		if !supplied {
			if section != "ignoredArtifacts" {
				return e.New(e.CodeInvalidCatalog, "binding %q in %s has no inventory entry", name, section)
			}
			continue
		}
		want := ""
		switch format {
		case "helm-oci":
			want = "charts"
		case "oci":
			want = "images"
		default:
			return e.New(e.CodeInvalidCatalog, "inventory entry %q has unsupported output format %q", name, format)
		}
		if !bound {
			return e.New(e.CodeInvalidCatalog, "inventory entry %q has no binding or explicit ignore", name)
		}
		if section != want && section != "ignoredArtifacts" {
			return e.New(e.CodeInvalidCatalog, "inventory entry %q has format %q but binding kind %s", name, format, section)
		}
	}
	return nil
}

// Reject ambiguity without interpreting target values. Aliases and merge keys
// would make the set of literal names depend on YAML expansion semantics.
func validateBindingsNode(node *yaml.Node, entry string, depth int, fail func(string, string) error) error {
	if depth > MaxCatalogTraversalDepth {
		return fail(entry, "mapping nesting exceeds limit")
	}
	if node.Kind == yaml.AliasNode || node.Anchor != "" {
		return fail(entry, "anchors and aliases are unsupported")
	}
	if node.Kind == yaml.MappingNode {
		seen := map[string]bool{}
		for i := 0; i < len(node.Content); i += 2 {
			key, value := node.Content[i], node.Content[i+1]
			if key.Kind != yaml.ScalarNode || key.Tag != "!!str" || key.Value == "<<" {
				return fail(entry, "expected literal string mapping keys")
			}
			child := entry + "." + key.Value
			if key.Anchor != "" {
				return fail(child, "anchors and aliases are unsupported")
			}
			if seen[key.Value] {
				return fail(child, "duplicate mapping key")
			}
			seen[key.Value] = true
			if err := validateBindingsNode(value, child, depth+1, fail); err != nil {
				return err
			}
		}
	} else {
		for _, child := range node.Content {
			if err := validateBindingsNode(child, entry, depth+1, fail); err != nil {
				return err
			}
		}
	}
	return nil
}
