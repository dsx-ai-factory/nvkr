// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package canonical

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestJSONDocumentDepthBound(t *testing.T) {
	for name, validate := range map[string]func([]byte) error{"exact": ValidateJSONDocument, "folded": ValidateFoldedJSONDocument} {
		t.Run(name, func(t *testing.T) {
			for _, tc := range []struct {
				name, raw string
				invalid   bool
			}{
				{"array-boundary", strings.Repeat("[", 10000) + "0" + strings.Repeat("]", 10000), false},
				{"object-boundary", strings.Repeat(`{"a":`, 10000) + "0" + strings.Repeat("}", 10000), false},
				{"array-too-deep", strings.Repeat("[", 10001) + "0" + strings.Repeat("]", 10001), true},
				{"object-too-deep", strings.Repeat(`{"a":`, 10001) + "0" + strings.Repeat("}", 10001), true},
				{"unterminated-deep", strings.Repeat("[", 1<<20), true},
				{"nested-duplicate", strings.Repeat("[", 9999) + `{"a":1,"a":2}` + strings.Repeat("]", 9999), true},
			} {
				t.Run(tc.name, func(t *testing.T) {
					err := validate([]byte(tc.raw))
					if !tc.invalid {
						if err != nil {
							t.Fatal(err)
						}
						return
					}
					var coded *e.Error
					if !errors.As(err, &coded) || coded.Code != e.CodeVerifyFailed {
						t.Fatalf("depth/duplicate error = %v", err)
					}
				})
			}
		})
	}
}

func TestWalkJSONDepthGuard(t *testing.T) {
	for _, key := range []struct {
		name string
		fold func(string) string
	}{{"exact", func(s string) string { return s }}, {"folded", foldJSONName}} {
		for _, tc := range []struct {
			name, raw string
			invalid   bool
		}{
			{"array boundary", "[0]", false},
			{"object boundary", `{"a":0}`, false},
			{"nested array", "[[0]]", true},
			{"nested object", `{"a":{"a":0}}`, true},
		} {
			t.Run(key.name+"/"+tc.name, func(t *testing.T) {
				err := walkJSON(json.NewDecoder(strings.NewReader(tc.raw)), key.fold, maxJSONDepth-1)
				if !tc.invalid {
					if err != nil {
						t.Fatal(err)
					}
					return
				}
				var coded *e.Error
				if !errors.As(err, &coded) || coded.Code != e.CodeVerifyFailed {
					t.Fatalf("depth guard error = %v", err)
				}
			})
		}
	}
}
