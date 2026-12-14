// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package releaseexport

import (
	"bytes"
	"strings"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"go.yaml.in/yaml/v3"
)

const (
	directiveFrom    = "$from"
	directiveLiteral = "$literal"
	locationPrefix   = "oci://"
	digestPrefix     = "sha256:"
)

// directive reports which directive a mapping is. A mapping holding a directive
// key must hold nothing else.
func directive(node *yaml.Node) (key string, value *yaml.Node, err error) {
	for index := 0; index < len(node.Content); index += 2 {
		name := node.Content[index].Value
		if name != directiveFrom && name != directiveLiteral {
			continue
		}
		if len(node.Content) != 2 {
			return "", nil, invalid("%s must be the only key of its object", name)
		}
		return name, node.Content[index+1], nil
	}
	return "", nil, nil
}

// templateKey applies the key rules everywhere, including inside $literal: a key
// starting with $$ is the escape for one leading $, and any other key starting
// with $ is refused.
func templateKey(key string) (string, error) {
	switch {
	case strings.HasPrefix(key, "$$"):
		return key[1:], nil
	case strings.HasPrefix(key, "$"):
		return "", invalid("key %q starts with a single $; write $$ for a literal $", key)
	}
	return key, nil
}

// validateTemplate checks the structure that does not depend on Release facts
// and collects the output names read by $from.
func validateTemplate(node *yaml.Node, literal bool, names, locations map[string]bool) error {
	switch node.Kind {
	case yaml.MappingNode:
		if !literal {
			kind, value, err := directive(node)
			if err != nil {
				return err
			}
			switch kind {
			case directiveFrom:
				name, fact, err := parseFrom(value)
				if err != nil {
					return err
				}
				if names != nil {
					names[name] = true
				}
				if locations != nil && fact == "ociURL" {
					locations[name] = true
				}
				return nil
			case directiveLiteral:
				return validateTemplate(value, true, names, locations)
			}
		}
		for index := 0; index < len(node.Content); index += 2 {
			if _, err := templateKey(node.Content[index].Value); err != nil {
				return err
			}
			if err := validateTemplate(node.Content[index+1], literal, names, locations); err != nil {
				return err
			}
		}
	case yaml.SequenceNode:
		for _, item := range node.Content {
			if err := validateTemplate(item, literal, names, locations); err != nil {
				return err
			}
		}
	}
	return nil
}

// parseFrom decodes a $from value into an output name and fact name.
func parseFrom(value *yaml.Node) (output, fact string, err error) {
	path, err := stringScalar(value, "$from value")
	if err != nil {
		return "", "", err
	}
	match := fromPathPattern.FindStringSubmatch(path)
	if match == nil || !outputNamePattern.MatchString(match[1]) {
		return "", "", invalid("$from path %q is not /outputs/<name>/ociURL or /outputs/<name>/digest", path)
	}
	return match[1], match[2], nil
}

// checkLocations refuses a string value that looks like an OCI location or a
// digest but is not one of the Release's output facts. $from values and $literal
// subtrees are not checked.
func checkLocations(node *yaml.Node, facts Facts) error {
	switch node.Kind {
	case yaml.MappingNode:
		kind, _, _ := directive(node)
		if kind != "" {
			return nil
		}
		for index := 1; index < len(node.Content); index += 2 {
			if err := checkLocations(node.Content[index], facts); err != nil {
				return err
			}
		}
	case yaml.SequenceNode:
		for _, item := range node.Content {
			if err := checkLocations(item, facts); err != nil {
				return err
			}
		}
	case yaml.ScalarNode:
		if node.Tag != "!!str" || !(strings.HasPrefix(node.Value, locationPrefix) || strings.HasPrefix(node.Value, digestPrefix)) {
			return nil
		}
		if !facts.known[node.Value] {
			return e.New(e.CodeInvalidCatalog, "release export spec: string value %q is a location or digest that is not an output of the Release; wrap a deliberate constant in $literal", node.Value)
		}
	}
	return nil
}

// build copies the template into a new tree, substituting $from and unwrapping
// $literal. Scalars keep tag, style and comments; mappings keep key order.
func build(node *yaml.Node, facts Facts, literal bool) (*yaml.Node, error) {
	switch node.Kind {
	case yaml.MappingNode:
		if !literal {
			kind, value, err := directive(node)
			if err != nil {
				return nil, err
			}
			switch kind {
			case directiveFrom:
				result, err := resolveFrom(value, facts)
				if err != nil {
					return nil, err
				}
				mergeDirectiveComments(result, node, value)
				return result, nil
			case directiveLiteral:
				result, err := build(value, facts, true)
				if err != nil {
					return nil, err
				}
				mergeDirectiveComments(result, node, value)
				return result, nil
			}
		}
		copied := *node
		copied.Content = make([]*yaml.Node, len(node.Content))
		for index := 0; index < len(node.Content); index += 2 {
			key := *node.Content[index]
			name, err := templateKey(key.Value)
			if err != nil {
				return nil, err
			}
			key.Value = name
			value, err := build(node.Content[index+1], facts, literal)
			if err != nil {
				return nil, err
			}
			copied.Content[index], copied.Content[index+1] = &key, value
		}
		return &copied, nil
	case yaml.SequenceNode:
		copied := *node
		copied.Content = make([]*yaml.Node, len(node.Content))
		for index, item := range node.Content {
			value, err := build(item, facts, literal)
			if err != nil {
				return nil, err
			}
			copied.Content[index] = value
		}
		return &copied, nil
	case yaml.ScalarNode:
		copied := *node
		return &copied, nil
	}
	return nil, invalid("unsupported YAML node")
}

func mergeComments(result, node *yaml.Node) {
	for _, pair := range [][2]*string{
		{&result.HeadComment, &node.HeadComment},
		{&result.LineComment, &node.LineComment},
		{&result.FootComment, &node.FootComment},
	} {
		if *pair[1] != "" {
			if *pair[0] != "" {
				*pair[0] += "\n"
			}
			*pair[0] += *pair[1]
		}
	}
}

func mergeDirectiveComments(result, wrapper, value *yaml.Node) {
	result.HeadComment, result.LineComment, result.FootComment = "", "", ""
	mergeComments(result, wrapper)
	mergeComments(result, wrapper.Content[0])
	mergeComments(result, value)
}

func resolveFrom(value *yaml.Node, facts Facts) (*yaml.Node, error) {
	output, fact, err := parseFrom(value)
	if err != nil {
		return nil, err
	}
	held, ok := facts.outputs[output]
	if !ok {
		return nil, e.New(e.CodeReleaseIncomplete, "release export: Release has no output %q", output)
	}
	text := held.digest
	if fact == "ociURL" {
		text = held.ociURL
	}
	if text == "" {
		return nil, e.New(e.CodeReleaseIncomplete, "release export: output %q has no %s in the Release", output, fact)
	}
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: text}, nil
}

// render fills the template from facts. It returns a node tree, never bytes.
func render(spec *Spec, facts Facts) (*yaml.Node, error) {
	if spec == nil || spec.template == nil {
		return nil, e.New(e.CodeInternal, "release export: render requires a decoded spec")
	}
	if err := checkLocations(spec.template, facts); err != nil {
		return nil, err
	}
	return build(spec.template, facts, false)
}

// encode writes the node tree with two-space indentation and one trailing newline.
func encode(node *yaml.Node) ([]byte, error) {
	var buffer bytes.Buffer
	encoder := yaml.NewEncoder(&buffer)
	encoder.SetIndent(2)
	if err := encoder.Encode(node); err != nil {
		return nil, e.Wrap(e.CodeInternal, err, "encoding release export file")
	}
	if err := encoder.Close(); err != nil {
		return nil, e.Wrap(e.CodeInternal, err, "encoding release export file")
	}
	return buffer.Bytes(), nil
}
