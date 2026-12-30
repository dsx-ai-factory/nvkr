// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package validation

import (
	"fmt"
	"maps"
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestParseMetadata(t *testing.T) {
	many := func(n int) []string {
		var entries []string
		for i := range n {
			entries = append(entries, fmt.Sprintf("k%02d=v", i))
		}
		return entries
	}
	for _, tc := range []struct {
		name    string
		entries []string
		want    map[string]string
	}{
		{"no entries", nil, nil},
		{"one entry", []string{"target=e2e/forge-gb200"}, map[string]string{"target": "e2e/forge-gb200"}},
		{"a value that holds an equals sign", []string{"k=a=b=c"}, map[string]string{"k": "a=b=c"}},
		{"a value that holds a comma", []string{"k=a,b"}, map[string]string{"k": "a,b"}},
		{"a value with spaces", []string{"k=a b"}, map[string]string{"k": "a b"}},
		{"every key character", []string{"a0._-/z=v"}, map[string]string{"a0._-/z": "v"}},
		{"a 64 character key", []string{strings.Repeat("k", 64) + "=v"}, map[string]string{strings.Repeat("k", 64): "v"}},
		{"a 256 byte value", []string{"k=" + strings.Repeat("v", 256)}, map[string]string{"k": strings.Repeat("v", 256)}},
		{"a 256 byte value of 128 characters", []string{"k=" + strings.Repeat("é", 128)}, map[string]string{"k": strings.Repeat("é", 128)}},
		{"16 entries", many(16), map[string]string{
			"k00": "v", "k01": "v", "k02": "v", "k03": "v", "k04": "v", "k05": "v", "k06": "v", "k07": "v",
			"k08": "v", "k09": "v", "k10": "v", "k11": "v", "k12": "v", "k13": "v", "k14": "v", "k15": "v"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseMetadata(tc.entries)
			if err != nil || !maps.Equal(got, tc.want) || (tc.want == nil && got != nil) {
				t.Fatalf("got %v, %v, want %v", got, err, tc.want)
			}
		})
	}
	for _, tc := range []struct {
		name    string
		entries []string
	}{
		{"an entry without an equals sign", []string{"target" + sentinel}},
		{"a repeated key", []string{"k=a", "k=b" + sentinel}},
		{"an empty value", []string{"k="}},
		{"an empty key", []string{"=v" + sentinel}},
		{"an uppercase key", []string{"Target" + sentinel + "=v"}},
		{"a key with a space", []string{"a b" + sentinel + "=v"}},
		{"a 65 character key", []string{strings.Repeat("k", 65) + "=v"}},
		{"a 257 byte value", []string{"k=" + strings.Repeat("v", 257)}},
		{"a value of 256 bytes and one more", []string{"k=" + strings.Repeat("é", 128) + "a"}},
		{"a control character", []string{"k=v\t" + sentinel}},
		{"a newline", []string{"k=v\n" + sentinel}},
		{"a bidirectional override", []string{"k=a\u202e" + sentinel}},
		{"a zero-width space", []string{"k=a\u200b" + sentinel}},
		{"a no-break space", []string{"k=a\u00a0" + sentinel}},
		{"a line separator", []string{"k=a\u2028" + sentinel}},
		{"invalid UTF-8", []string{"k=v\xff" + sentinel}},
		{"17 entries", many(17)},
	} {
		t.Run("refuses "+tc.name, func(t *testing.T) {
			got, err := ParseMetadata(tc.entries)
			catalogCode(t, err, e.CodeUsage)
			if got != nil || strings.Contains(err.Error(), sentinel) {
				t.Fatalf("got %v, %v: a refusal returns nothing and repeats no value", got, err)
			}
		})
	}
}
