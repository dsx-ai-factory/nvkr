// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package releaseexport

import (
	"regexp"
	"sort"
	"strings"

	"github.com/dsx-ai-factory/nvkr/internal/documentpath"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"go.yaml.in/yaml/v3"
)

const (
	// SpecAPIVersion is the only admitted export spec apiVersion.
	SpecAPIVersion = "nvkr.dev/release-export/v1"
	// SpecKind is the only admitted export spec kind.
	SpecKind = "ReleaseExport"

	maxNameBytes = 128
)

var (
	// outputNamePattern matches the delivery output-name pattern.
	outputNamePattern = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9._-]*[a-z0-9])?$`)
	// fileNamePattern admits one base name for a pin or a local schema file.
	fileNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
	fromPathPattern = regexp.MustCompile(`^/outputs/([^/]+)/(ociURL|digest)$`)
)

// SchemaRef names the schema either through a catalog pin or as a file beside
// the spec with its SHA-256. Exactly one form is set.
type SchemaRef struct {
	Pin    string
	File   string
	SHA256 string
}

// Spec is a decoded, structurally valid export spec. It is a description until
// the caller authenticates the bytes it came from.
type Spec struct {
	Name   string
	Schema SchemaRef

	schema     SchemaRef
	format     string
	template   *yaml.Node
	outputs    []string
	ociOutputs []string
}

// Format returns the output format admitted when the spec was decoded.
func (spec *Spec) Format() string { return spec.format }

// FileExtension returns the suffix for the admitted output format.
func (spec *Spec) FileExtension() string {
	switch spec.format {
	case "yaml", "json":
		return "." + spec.format
	default:
		return ""
	}
}

// MediaType returns the OCI media type for the admitted output format.
func (spec *Spec) MediaType() string {
	switch spec.format {
	case "yaml":
		return FileMediaType
	case "json":
		return JSONFileMediaType
	default:
		return ""
	}
}

// Outputs returns the sorted unique output names read by $from.
func (spec *Spec) Outputs() []string {
	return append([]string(nil), spec.outputs...)
}

func invalid(format string, args ...any) error {
	return e.New(e.CodeInvalidCatalog, "release export spec: "+format, args...)
}

// DecodeSpec strictly decodes an export spec. Anchors, aliases, merge keys,
// custom tags, duplicate keys and extra documents are refused by the shared
// bounded decoder; the header, directives and key rules are checked here.
func DecodeSpec(raw []byte) (*Spec, error) {
	root, err := documentpath.Decode(raw)
	if err != nil {
		return nil, err
	}
	fields, err := exactKeys(root, "spec", "apiVersion", "kind", "name", "schema", "output", "template")
	if err != nil {
		return nil, err
	}
	for _, header := range []struct{ field, want string }{{"apiVersion", SpecAPIVersion}, {"kind", SpecKind}} {
		value, err := stringScalar(fields[header.field], header.field)
		if err != nil {
			return nil, err
		}
		if value != header.want {
			return nil, invalid("%s must be %q", header.field, header.want)
		}
	}
	name, err := stringScalar(fields["name"], "name")
	if err != nil {
		return nil, err
	}
	if len(name) > maxNameBytes || !outputNamePattern.MatchString(name) {
		return nil, invalid("name %q is not a valid export name", name)
	}
	output, err := exactKeys(fields["output"], "output", "format")
	if err != nil {
		return nil, err
	}
	format, err := stringScalar(output["format"], "output.format")
	if err != nil {
		return nil, err
	}
	if format != "yaml" && format != "json" {
		return nil, invalid("output.format must be %q or %q", "yaml", "json")
	}
	schema, err := decodeSchemaRef(fields["schema"])
	if err != nil {
		return nil, err
	}
	spec := &Spec{Name: name, Schema: schema, schema: schema, format: format, template: fields["template"]}
	names, locations := make(map[string]bool), make(map[string]bool)
	if err := validateTemplate(spec.template, false, names, locations); err != nil {
		return nil, err
	}
	for name := range names {
		spec.outputs = append(spec.outputs, name)
	}
	sort.Strings(spec.outputs)
	for name := range locations {
		spec.ociOutputs = append(spec.ociOutputs, name)
	}
	sort.Strings(spec.ociOutputs)
	return spec, nil
}

// OCIOutputs returns the sorted outputs whose publication locations are read.
func (spec *Spec) OCIOutputs() []string { return append([]string(nil), spec.ociOutputs...) }

// exactKeys requires node to be a mapping holding exactly the named keys, each once.
func exactKeys(node *yaml.Node, label string, keys ...string) (map[string]*yaml.Node, error) {
	if node == nil || node.Kind != yaml.MappingNode {
		return nil, invalid("%s must be an object", label)
	}
	found := make(map[string]*yaml.Node, len(keys))
	for index := 0; index < len(node.Content); index += 2 {
		found[node.Content[index].Value] = node.Content[index+1]
	}
	if len(found) != len(keys) {
		return nil, invalid("%s must contain exactly %s", label, strings.Join(keys, ", "))
	}
	for _, key := range keys {
		if found[key] == nil {
			return nil, invalid("%s must contain exactly %s", label, strings.Join(keys, ", "))
		}
	}
	return found, nil
}

func stringScalar(node *yaml.Node, label string) (string, error) {
	if node == nil || node.Kind != yaml.ScalarNode || node.Tag != "!!str" {
		return "", invalid("%s must be a string", label)
	}
	return node.Value, nil
}

func decodeSchemaRef(node *yaml.Node) (SchemaRef, error) {
	if node == nil || node.Kind != yaml.MappingNode {
		return SchemaRef{}, invalid("schema must be an object")
	}
	var keys []string
	for index := 0; index < len(node.Content); index += 2 {
		keys = append(keys, node.Content[index].Value)
	}
	sort.Strings(keys)
	switch strings.Join(keys, ",") {
	case "pin":
		pin, err := stringScalar(documentpath.Field(node, "pin"), "schema.pin")
		if err != nil {
			return SchemaRef{}, err
		}
		if err := checkBaseName(pin, "schema.pin"); err != nil {
			return SchemaRef{}, err
		}
		return SchemaRef{Pin: pin}, nil
	case "file,sha256":
		file, err := stringScalar(documentpath.Field(node, "file"), "schema.file")
		if err != nil {
			return SchemaRef{}, err
		}
		if err := checkBaseName(file, "schema.file"); err != nil {
			return SchemaRef{}, err
		}
		sum, err := stringScalar(documentpath.Field(node, "sha256"), "schema.sha256")
		if err != nil {
			return SchemaRef{}, err
		}
		if !canonical.IsDigest(sum) {
			return SchemaRef{}, invalid("schema.sha256 must be sha256:<64 lowercase hex>")
		}
		return SchemaRef{File: file, SHA256: sum}, nil
	default:
		return SchemaRef{}, invalid("schema must be exactly {pin} or {file, sha256}")
	}
}

func checkBaseName(value, label string) error {
	if len(value) > maxNameBytes || !fileNamePattern.MatchString(value) || strings.Contains(value, "..") {
		return invalid("%s %q must be a plain base name", label, value)
	}
	return nil
}
