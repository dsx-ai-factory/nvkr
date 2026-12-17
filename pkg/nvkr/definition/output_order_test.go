// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package definition

import (
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

// Each output-name refusal says which rule the Definition broke, so an author
// can fix it from the message.
func TestDefinitionOutputNameRefusalsNameTheRule(t *testing.T) {
	output := func(name string) DefinitionOutput {
		return DefinitionOutput{Name: name, Platform: "linux/amd64", Components: []string{"cli"}, Format: OutputExecutable}
	}
	for _, tc := range []struct {
		name  string
		names []string
		rule  string
	}{
		{"sorted", []string{"a-cli", "b-cli"}, ""},
		{"unsorted", []string{"nvkectl", "nvke-controller"}, `definition outputs must be sorted by name: "nvke-controller" must come before "nvkectl"`},
		{"repeated", []string{"cli", "cli"}, `definition output "cli" is repeated`},
		// Both repeated and out of order: the repetition is named.
		{"repeated and unsorted", []string{"a", "b", "a"}, `definition output "a" is repeated`},
		{"empty", []string{""}, `definition output name "" must be lowercase`},
		{"uppercase", []string{"CLI"}, `definition output name "CLI" must be lowercase`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			definition := Definition{APIVersion: DefinitionAPIVersion, Kind: DefinitionKind, Metadata: Metadata{Name: "fixture"}, Catalog: Catalog{Base: "catalog"}}
			for _, name := range tc.names {
				definition.Outputs = append(definition.Outputs, output(name))
			}
			err := definition.Validate()
			if tc.rule == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			requireCode(t, err, e.CodeInvalidCatalog)
			if !strings.Contains(err.Error(), tc.rule) {
				t.Fatalf("refusal %v does not name %q", err, tc.rule)
			}
		})
	}
}
