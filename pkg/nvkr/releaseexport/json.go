// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package releaseexport

import (
	"bytes"
	"encoding/json"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"go.yaml.in/yaml/v3"
)

// encodeJSON encodes the exact instance that passed schema validation. The node
// tree supplies object order only; encoding/json owns string escaping, scalar
// encoding, syntax validation, indentation and the trailing newline.
func encodeJSON(node *yaml.Node, instance any) ([]byte, error) {
	var raw, formatted bytes.Buffer
	if err := appendJSONInTemplateOrder(&raw, node, instance); err != nil {
		return nil, e.Wrap(e.CodeInternal, err, "encoding release export JSON file")
	}
	encoder := json.NewEncoder(&formatted)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(json.RawMessage(raw.Bytes())); err != nil {
		return nil, e.Wrap(e.CodeInternal, err, "encoding release export JSON file")
	}
	return formatted.Bytes(), nil
}

// appendJSONInTemplateOrder adapts the projected maps to the template's key
// order. All keys and scalar values are encoded by the standard JSON encoder;
// there is no second YAML scalar conversion or JSON quoting implementation.
func appendJSONInTemplateOrder(buffer *bytes.Buffer, node *yaml.Node, instance any) error {
	encoder := json.NewEncoder(buffer)
	encoder.SetEscapeHTML(false)
	switch value := instance.(type) {
	case map[string]any:
		buffer.WriteByte('{')
		for index := 0; index < len(node.Content); index += 2 {
			if index != 0 {
				buffer.WriteByte(',')
			}
			key := node.Content[index].Value
			if err := encoder.Encode(key); err != nil {
				return err
			}
			buffer.WriteByte(':')
			if err := appendJSONInTemplateOrder(buffer, node.Content[index+1], value[key]); err != nil {
				return err
			}
		}
		buffer.WriteByte('}')
	case []any:
		buffer.WriteByte('[')
		for index, item := range value {
			if index != 0 {
				buffer.WriteByte(',')
			}
			if err := appendJSONInTemplateOrder(buffer, node.Content[index], item); err != nil {
				return err
			}
		}
		buffer.WriteByte(']')
	default:
		return encoder.Encode(instance)
	}
	return nil
}
