// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"encoding/json"
	"strings"
)

// githubExpressionString emits one string operand, before any YAML encoding.
// Keep line breaks and expression delimiters in data out of workflow source.
func githubExpressionString(value string) string {
	if strings.ContainsAny(value, "\r\n") || strings.Contains(value, "${{") || strings.Contains(value, "}}") {
		return "fromJSON(" + githubExpressionLiteral(githubJSONString(value)) + ")"
	}
	return githubExpressionLiteral(value)
}

// Actions doubles apostrophes inside a single-quoted string literal.
func githubExpressionLiteral(value string) string {
	var out strings.Builder
	out.WriteByte('\'')
	out.WriteString(strings.ReplaceAll(value, "'", "''"))
	out.WriteByte('\'')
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
	// Only the renderer supplies braces here, including format's literal
	// closing brace (}}). Member names have already passed through githubJSONString.
	return "format(" + githubExpressionLiteral(template) + ", " + strings.Join(args, ", ") + ")"
}
