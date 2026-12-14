// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"path/filepath"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/factory"
)

// Exercise the same generated Build selection that both hosted native smoke
// and complete-artifact qualification pass to embedded-declaration admission.
// The inventory is a package-derived producer with no upstream declaration.
func TestQualificationEmbeddedReleaseInventory(t *testing.T) {
	for _, bundle := range []string{"nvkr-run-nvke", "nvkr-run-nvke-nightly"} {
		t.Run(bundle, func(t *testing.T) {
			for _, tc := range []struct {
				name       string
				components []string
				code       e.Code
			}{
				{name: "generated selection"},
				{name: "unknown producer", components: []string{"unknown"}, code: e.CodeInvalidCatalog},
				{name: "duplicate inventory", components: []string{"aicr-inventory", "aicr-inventory"}, code: e.CodeInvalidCatalog},
			} {
				t.Run(tc.name, func(t *testing.T) {
					plan, err := factory.LoadPlanContext(t.Context(), filepath.Join("../../../.github", bundle, "plan.json"))
					if err != nil {
						t.Fatal(err)
					}
					found := false
					for i := range plan.Builds {
						build := &plan.Builds[i]
						if build.Name != "aicr-inventory" {
							continue
						}
						found = true
						if len(build.Components) != 1 || build.Components[0] != "aicr-inventory" {
							t.Fatalf("inventory selection = %v", build.Components)
						}
						if tc.components != nil {
							build.Components = tc.components
						}
					}
					if !found {
						t.Fatal("generated Plan has no inventory build")
					}
					status, err := checkQualificationEmbedded(t.Context(), plan, "aicr-inventory")
					if tc.code != "" {
						assertCode(t, err, tc.code)
						if status != "fail" {
							t.Fatalf("status = %q, want fail", status)
						}
						return
					}
					if err != nil || status != "not-applicable" {
						t.Fatalf("status = %q, error = %v, want not-applicable", status, err)
					}
				})
			}
		})
	}
}
