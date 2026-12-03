// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package definition

import (
	"path/filepath"
	"testing"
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
	}{
		{"missing declaration", func(r *CompositionRecord) { r.OwnedOutputs = nil }},
		{"changed producer", func(r *CompositionRecord) { r.OwnedOutputs[0].Components[0] = "other" }},
		{"changed catalog", func(r *CompositionRecord) { r.OwnedOutputs[0].Catalog.Base = "elsewhere" }},
		{"changed ownership", func(r *CompositionRecord) { r.Outputs[len(r.Outputs)-1].Member = r.Members[0].Name }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			copy := record.Clone()
			tc.edit(copy)
			if err := copy.Validate(composition.Effective(), composition.Digest()); err == nil {
				t.Fatal("substituted composite output accepted")
			}
			if err := record.Validate(composition.Effective(), composition.Digest()); err != nil {
				t.Fatal("record clone aliased original", err)
			}
		})
	}
}
