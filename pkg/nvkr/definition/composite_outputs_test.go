// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package definition

import (
	"path/filepath"
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestCompositeOrdinaryOutputs(t *testing.T) {
	root, composite := compositeFixture(t)
	composite.Outputs = []DefinitionOutput{{Name: "inventory", Format: OutputBundle, Platform: "linux/amd64", Catalog: &Catalog{Base: "../catalog"}, Components: []string{"inventory"}}}
	writeCompositeFile(t, filepath.Join(root, "defs", "composite.yaml"), composite)
	composition, err := LoadComposite(t.Context(), root, "defs/composite.yaml")
	if err != nil {
		t.Fatal(err)
	}
	record, err := NewCompositionRecord(composition)
	if err != nil {
		t.Fatal(err)
	}
	if err := record.Validate(composition.Effective(), composition.Digest()); err != nil {
		t.Fatal(err)
	}
	if _, member := record.MemberOf("inventory"); member {
		t.Fatal("composite output attributed to member")
	}
	for _, tc := range []struct {
		name string
		edit func(*CompositionRecord)
		want string
	}{
		{"missing declaration", func(r *CompositionRecord) { r.OwnedOutputs = nil }, "does not recompute definitionDigest"},
		{"changed producer", func(r *CompositionRecord) { r.OwnedOutputs[0].Components[0] = "other" }, "does not recompute definitionDigest"},
		{"changed catalog", func(r *CompositionRecord) { r.OwnedOutputs[0].Catalog.Base = "elsewhere" }, "does not recompute definitionDigest"},
		{"changed ownership", func(r *CompositionRecord) { r.Outputs[len(r.Outputs)-1].Member = r.Members[0].Name }, `composite output "inventory" cannot belong to a member`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			copy := record.Clone()
			tc.edit(copy)
			err := copy.Validate(composition.Effective(), composition.Digest())
			requireCode(t, err, e.CodeUnverifiedRef)
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected %q, got %v", tc.want, err)
			}
			if err := record.Validate(composition.Effective(), composition.Digest()); err != nil {
				t.Fatal("record clone aliased original", err)
			}
		})
	}
	t.Run("effective catalog substitution", func(t *testing.T) {
		effective := composition.Effective()
		for i := range effective.Outputs {
			if effective.Outputs[i].Name == "inventory" {
				effective.Outputs[i].Catalog.Base = "elsewhere"
			}
		}
		copy := record.Clone()
		copy.EffectiveDefinitionDigest, err = effective.Digest()
		if err != nil {
			t.Fatal(err)
		}
		err = copy.Validate(effective, composition.Digest())
		requireCode(t, err, e.CodeUnverifiedRef)
		if !strings.Contains(err.Error(), `effective Definition substitutes composite output "inventory"`) {
			t.Fatalf("wrong refusal: %v", err)
		}
	})
}
