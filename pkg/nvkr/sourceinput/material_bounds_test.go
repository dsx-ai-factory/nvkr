// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sourceinput

import (
	"errors"
	"fmt"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func boundedMaterials(count int) []Material {
	materials := make([]Material, count)
	for i := range materials {
		materials[i] = preparationFixture().Submodules[0]
		materials[i].Path = fmt.Sprintf("child-%03d", i)
	}
	return materials
}

func TestPreparationMaterialBounds(t *testing.T) {
	for _, row := range []struct {
		name string
		root *Preparation
		want e.Code
	}{
		{"immediate limit", &Preparation{Submodules: boundedMaterials(256)}, ""},
		{"immediate excess", &Preparation{Submodules: boundedMaterials(257)}, e.CodeInvalidCatalog},
		{"nested total limit", nestedMaterialBranches(127), ""},
		{"nested total excess", nestedMaterialBranches(128), e.CodeInvalidCatalog},
	} {
		t.Run(row.name, func(t *testing.T) {
			err := Validate(row.root)
			if row.want == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			var coded *e.Error
			if !errors.As(err, &coded) || coded.Code != row.want {
				t.Fatalf("material budget error=%v, want %s", err, row.want)
			}
		})
	}
}

func nestedMaterialBranches(children int) *Preparation {
	root := &Preparation{Submodules: boundedMaterials(2)}
	for i := range root.Submodules {
		root.Submodules[i].Preparation = &Preparation{Submodules: boundedMaterials(children)}
	}
	return root
}
