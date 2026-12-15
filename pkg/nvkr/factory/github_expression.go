// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"encoding/json"
	"strings"
)

// githubExpressionString emits one string operand, before any YAML encoding.
// Actions doubles apostrophes. Keep line breaks and nested expression openers
// out of the workflow source even when the operand is in a plain YAML scalar.
func githubExpressionString(value string) string {
	var out strings.Builder
	encoded := strings.ContainsAny(value, "\r\n") || strings.Contains(value, "${{")
	if encoded {
		out.WriteString("fromJSON(")
		value = githubJSONString(value)
	}
	out.WriteByte('\'')
	out.WriteString(strings.ReplaceAll(value, "'", "''"))
	out.WriteByte('\'')
	if encoded {
		out.WriteByte(')')
	}
	return out.String()
}

// A JSON key can also be part of an Actions format template. Escape braces
// as JSON data so only the renderer's placeholders reach format().
var githubJSONBraces = strings.NewReplacer("{", `\u007b`, "}", `\u007d`)

func githubJSONString(value string) string {
	encoded, _ := json.Marshal(value) // A string always has a JSON representation.
	return githubJSONBraces.Replace(string(encoded))
}

func githubIndex(key string) string {
	return "[" + githubExpressionString(key) + "]"
}

func githubFormat(template string, args []string) string {
	return "format(" + githubExpressionString(template) + ", " + strings.Join(args, ", ") + ")"
}
