// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package definition

import (
	"errors"
	"slices"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestExportDefinitionAdmission(t *testing.T) {
	for _, tc := range []struct {
		name    string
		exports []Export
		valid   bool
	}{
		{"none", nil, true},
		{"one", []Export{{Name: "install", Spec: ExportFileRef{Pin: "install-spec"}}}, true},
		{"unsorted", []Export{{Name: "z", Spec: ExportFileRef{Pin: "spec"}}, {Name: "a", Spec: ExportFileRef{Pin: "spec"}}}, true},
		{"duplicate", []Export{{Name: "a", Spec: ExportFileRef{Pin: "spec"}}, {Name: "a", Spec: ExportFileRef{Pin: "other"}}}, false},
		{"bad name", []Export{{Name: "../install", Spec: ExportFileRef{Pin: "spec"}}}, false},
		{"bad pin", []Export{{Name: "install", Spec: ExportFileRef{Pin: "../spec"}}}, false},
		{"empty pin", []Export{{Name: "install"}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			definition := compositeMemberFixture("product", "exports")
			definition.Exports = tc.exports
			err := definition.Validate()
			if tc.valid {
				if err != nil {
					t.Fatal(err)
				}
			} else {
				assertDefinitionCode(t, err, e.CodeInvalidCatalog)
			}
		})
	}
}

func assertDefinitionCode(t *testing.T, err error, want e.Code) {
	t.Helper()
	if err == nil {
		t.Fatalf("wanted %s", want)
	}
	var coded *e.Error
	if !errors.As(err, &coded) || coded.Code != want {
		t.Fatalf("want %s: %v", want, err)
	}
}

func TestExportCompositeRootAndMember(t *testing.T) {
	root, composite := compositeFixture(t)
	before, err := composite.Digest()
	if err != nil {
		t.Fatal(err)
	}
	composite.Exports = []Export{{Name: "install", Spec: ExportFileRef{Pin: "install-spec"}}}
	after, err := composite.Digest()
	if err != nil || before == after {
		t.Fatalf("root exports not bound: %v", err)
	}
	raw, err := canonical.Marshal(composite)
	if err != nil {
		t.Fatal(err)
	}
	composition, err := AdmitComposite(t.Context(), "defs/composite.yaml", raw, RootReader(root))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(composition.Effective().Exports, composite.Exports) {
		t.Fatal("root exports lost")
	}
	record, err := NewCompositionRecord(composition)
	if err != nil {
		t.Fatal(err)
	}
	if err := record.Validate(composition.Effective(), after); err != nil {
		t.Fatal(err)
	}
	if digest, err := record.DefinitionDigest(); err != nil || digest != after {
		t.Fatalf("record lost exports: %v", err)
	}
	clone := record.Clone()
	clone.Exports[0].Name = "changed"
	if record.Exports[0].Name != "install" {
		t.Fatal("record clone aliases exports")
	}
	members := mergeMembers()
	members[0].Definition.Exports = composite.Exports
	_, _, err = mergeComposite("defs/composite.yaml", Metadata{Name: "product"}, members)
	assertDefinitionCode(t, err, e.CodeInvalidCatalog)
}

func TestExportPushCloneAndComposite(t *testing.T) {
	for _, value := range []bool{true, false} {
		name := "false"
		if value {
			name = "true"
		}
		t.Run(name, func(t *testing.T) {
			root, composite := compositeFixture(t)
			push := value
			composite.Exports = []Export{{Name: "install", Spec: ExportFileRef{Pin: "install-spec"}, Push: &push}}
			raw, err := canonical.Marshal(composite)
			if err != nil {
				t.Fatal(err)
			}
			composition, err := AdmitComposite(t.Context(), "defs/composite.yaml", raw, RootReader(root))
			if err != nil {
				t.Fatal(err)
			}
			effective := composition.Effective()
			digest, err := composite.Digest()
			if err != nil {
				t.Fatal(err)
			}
			record, err := NewCompositionRecord(composition)
			if err != nil {
				t.Fatal(err)
			}
			if err := record.Validate(effective, digest); err != nil {
				t.Fatal(err)
			}
			effectiveClone := effective.Clone()
			compositeClone := composite.Clone()
			recordClone := record.Clone()
			*effectiveClone.Exports[0].Push = !value
			*compositeClone.Exports[0].Push = !value
			*recordClone.Exports[0].Push = !value
			if *effective.Exports[0].Push != value || *composite.Exports[0].Push != value || *record.Exports[0].Push != value {
				t.Fatal("export Push pointer aliases an independent clone")
			}
			assertDefinitionCode(t, recordClone.Validate(effective, digest), e.CodeUnverifiedRef)
			*record.Exports[0].Push = !value
			if *composition.Effective().Exports[0].Push != value {
				t.Fatal("new record aliases its issuing composition")
			}
		})
	}
}
