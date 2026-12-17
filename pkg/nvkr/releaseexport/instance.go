// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package releaseexport

import (
	"encoding/json"
	"math"
	"math/big"
	"strconv"
	"strings"

	"github.com/dsx-ai-factory/nvkr/internal/prealloc"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"go.yaml.in/yaml/v3"
)

// maxExactFloatDigits is the number of significant decimal digits every float64
// round-trips. A float written with more is refused rather than rounded.
const maxExactFloatDigits = 15

// project converts a filled node tree into the JSON value the schema checks.
// Each scalar is read by its resolved YAML tag, using the same yaml.v3 resolver
// that decodes it, and becomes an exact JSON value. Values JSON cannot hold
// exactly are refused.
func project(node *yaml.Node) (any, error) {
	switch node.Kind {
	case yaml.MappingNode:
		object := make(map[string]any, prealloc.Hint(len(node.Content)/2))
		for index := 0; index < len(node.Content); index += 2 {
			value, err := project(node.Content[index+1])
			if err != nil {
				return nil, err
			}
			object[node.Content[index].Value] = value
		}
		return object, nil
	case yaml.SequenceNode:
		items := make([]any, 0, len(node.Content))
		for _, item := range node.Content {
			value, err := project(item)
			if err != nil {
				return nil, err
			}
			items = append(items, value)
		}
		return items, nil
	case yaml.ScalarNode:
		return projectScalar(node)
	}
	return nil, e.New(e.CodeInvalidCatalog, "release export file has an unsupported YAML node")
}

func projectScalar(node *yaml.Node) (any, error) {
	switch node.Tag {
	case "!!str":
		return node.Value, nil
	case "!!null", "!!timestamp":
		var value any
		if err := node.Decode(&value); err != nil {
			return nil, e.Wrap(e.CodeInvalidCatalog, err, "release export file has an unreadable %s %q", node.Tag, node.Value)
		}
		if node.Tag == "!!null" {
			return nil, nil
		}
		return node.Value, nil
	case "!!bool":
		var value bool
		if err := node.Decode(&value); err != nil {
			return nil, e.Wrap(e.CodeInvalidCatalog, err, "release export file has an unreadable boolean %q", node.Value)
		}
		return value, nil
	case "!!int":
		var value any
		if err := node.Decode(&value); err != nil {
			return nil, e.Wrap(e.CodeInvalidCatalog, err, "release export file has an unreadable integer %q", node.Value)
		}
		switch number := value.(type) {
		case int:
			return json.Number(strconv.FormatInt(int64(number), 10)), nil
		case int64:
			return json.Number(strconv.FormatInt(number, 10)), nil
		case uint64:
			return json.Number(strconv.FormatUint(number, 10)), nil
		}
		return nil, e.New(e.CodeInvalidCatalog, "release export file integer %q is not exactly representable", node.Value)
	case "!!float":
		var value float64
		if err := node.Decode(&value); err != nil {
			return nil, e.Wrap(e.CodeInvalidCatalog, err, "release export file has an unreadable number %q", node.Value)
		}
		if math.IsInf(value, 0) || math.IsNaN(value) {
			return nil, e.New(e.CodeInvalidCatalog, "release export file number %q is not a finite JSON number", node.Value)
		}
		// Resolve the original spelling without the float tag to detect YAML's
		// nondecimal integers before its int-to-float conversion can round them.
		plain := *node
		plain.Tag = ""
		plain.Style = 0
		var resolved any
		if err := plain.Decode(&resolved); err != nil {
			return nil, e.Wrap(e.CodeInvalidCatalog, err, "release export file has an unreadable number %q", node.Value)
		}
		text := strings.TrimLeft(node.Value, "+-")
		if len(text) > 1 && text[0] == '0' {
			var integer *big.Int
			switch number := resolved.(type) {
			case int:
				integer = big.NewInt(int64(number))
			case int64:
				integer = big.NewInt(number)
			case uint64:
				integer = new(big.Int).SetUint64(number)
			}
			if integer != nil {
				projected, accuracy := new(big.Float).SetFloat64(value).Int(nil)
				if accuracy != big.Exact || projected.Cmp(integer) != 0 {
					return nil, e.New(e.CodeInvalidCatalog, "release export file number %q loses precision as a JSON number; quote it to keep a string", node.Value)
				}
				return json.Number(integer.String()), nil
			}
		}
		digits := significantDigits(node.Value)
		if math.Abs(value) < 0x1p-1022 && digits > 0 {
			return nil, e.New(e.CodeInvalidCatalog, "release export file number %q underflows as a JSON number", node.Value)
		}
		if digits > maxExactFloatDigits {
			return nil, e.New(e.CodeInvalidCatalog, "release export file number %q loses precision as a JSON number; quote it to keep a string", node.Value)
		}
		return json.Number(strconv.FormatFloat(value, 'g', -1, 64)), nil
	}
	return nil, e.New(e.CodeInvalidCatalog, "release export file has unsupported scalar tag %q", node.Tag)
}

// significantDigits counts the decimal digits of the mantissa without leading
// or trailing zeros.
func significantDigits(text string) int {
	text = strings.ReplaceAll(text, "_", "")
	if cut := strings.IndexAny(text, "eE"); cut >= 0 {
		text = text[:cut]
	}
	digits := strings.TrimLeft(strings.ReplaceAll(strings.TrimLeft(text, "+-"), ".", ""), "0")
	return len(strings.TrimRight(digits, "0"))
}
