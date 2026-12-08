// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package definition

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestInventoryAuthoredMigration(t *testing.T) {
	root, composite := compositeDerivedFixture(t)
	writeCompositeFile(t, filepath.Join(root, "defs", "composite.yaml"), composite)
	_, err := LoadComposite(t.Context(), root, "defs/composite.yaml")
	requireCode(t, err, e.CodeInvalidCatalog)
	historical, err := loadHistoricalComposite(t.Context(), root, "defs/composite.yaml")
	if err != nil {
		t.Fatal(err)
	}
	effective := historical.Effective()
	raw, err := canonical.Marshal(effective)
	if err != nil {
		t.Fatal(err)
	}
	writeCompositeRaw(t, filepath.Join(root, "legacy.yaml"), raw)
	_, err = LoadDefinition(t.Context(), filepath.Join(root, "legacy.yaml"))
	requireCode(t, err, e.CodeInvalidCatalog)
	decoded, err := DecodeDefinition(raw)
	if err != nil {
		t.Fatal(err)
	}
	before, err := effective.Digest()
	if err != nil {
		t.Fatal(err)
	}
	after, err := decoded.Digest()
	if err != nil || after != before {
		t.Fatal("historical identity changed", err)
	}
	composite.DerivedOutputs = nil
	composite.Outputs = []DefinitionOutput{{Name: "inventory", Platform: "linux/amd64", Format: OutputBundle, Catalog: &Catalog{Base: "../catalog"}, Components: []string{"inventory"}}}
	changed, err := composite.Digest()
	if err != nil {
		t.Fatal(err)
	}
	if changed == historical.Digest() {
		t.Fatal("ordinary output retained legacy composite identity")
	}
}

func TestCompositeInventoryFormsCannotCoexist(t *testing.T) {
	_, composite := compositeDerivedFixture(t)
	composite.Outputs = []DefinitionOutput{{Name: "ordinary-inventory", Platform: "linux/amd64", Format: OutputBundle, Catalog: &Catalog{Base: "../catalog"}, Components: []string{"inventory"}}}
	for _, legacy := range []bool{false, true} {
		individual := composite
		if legacy {
			individual.Outputs = nil
		} else {
			individual.DerivedOutputs = nil
		}
		if err := individual.Validate(); err != nil {
			t.Fatalf("individual form (legacy=%t): %v", legacy, err)
		}
	}
	for _, check := range []struct {
		name string
		run  func() error
	}{
		{"validate", composite.Validate},
		{"digest", func() error { _, err := composite.Digest(); return err }},
	} {
		t.Run(check.name, func(t *testing.T) {
			err := check.run()
			requireCode(t, err, e.CodeInvalidCatalog)
			if !strings.Contains(err.Error(), "outputs cannot coexist with retired derivedOutputs") {
				t.Fatalf("unexpected refusal cause: %v", err)
			}
		})
	}
}

func TestPinCompositeRejectsRetiredInventory(t *testing.T) {
	for _, check := range []bool{false, true} {
		root, composite := compositeDerivedFixture(t)
		writeCompositeFile(t, filepath.Join(root, "defs", "composite.yaml"), composite)
		report, err := PinComposite(t.Context(), root, "defs/composite.yaml", check)
		requireCode(t, err, e.CodeInvalidCatalog)
		if report.Written {
			t.Fatal("retired composite was rewritten")
		}
	}
}
