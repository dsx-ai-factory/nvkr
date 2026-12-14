// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package definition

import (
	"errors"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestImagerOutputAdmissionAndIdentity(t *testing.T) {
	for _, arch := range []string{"amd64", "arm64"} {
		for _, tc := range []struct {
			name string
			edit func(*DefinitionOutput)
		}{
			{"valid", nil},
			{"missing member", func(o *DefinitionOutput) { o.Imager.Member = "" }},
			{"member path", func(o *DefinitionOutput) { o.Imager.Member = "nested/imager.efi" }},
			{"missing profile", func(o *DefinitionOutput) { o.Imager.Profile = "" }},
			{"multiple producers", func(o *DefinitionOutput) { o.Components = []string{"one", "two"} }},
			{"wrong format", func(o *DefinitionOutput) { o.Format = OutputOCI }},
			{"non-Linux", func(o *DefinitionOutput) { o.Platform = "darwin/arm64" }},
		} {
			t.Run(arch+"/"+tc.name, func(t *testing.T) {
				d := Definition{APIVersion: DefinitionAPIVersion, Kind: DefinitionKind, Metadata: Metadata{Name: "imagers"}, Catalog: Catalog{Base: "catalog"},
					Outputs: []DefinitionOutput{{Name: "qcow-imager-" + arch, Format: OutputExecutable, Platform: "linux/" + arch, Components: []string{"producer"},
						Imager: &ImagerOutput{Member: "qcow-imager.efi", Profile: "test-v1"}}}}
				if tc.edit != nil {
					tc.edit(&d.Outputs[0])
				}
				err := d.Validate()
				if tc.edit != nil {
					var coded *e.Error
					if !errors.As(err, &coded) || coded.Code != e.CodeInvalidCatalog {
						t.Fatalf("expected invalid catalog, got %v", err)
					}
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				before, err := canonical.Marshal(d)
				if err != nil {
					t.Fatal(err)
				}
				clone := d.Clone()
				clone.Outputs[0].Imager.Profile = "other-v1"
				after, err := canonical.Marshal(clone)
				if err != nil || string(before) == string(after) || d.Outputs[0].Imager.Profile != "test-v1" {
					t.Fatalf("profile lost from identity or clone ownership: %v", err)
				}
			})
		}
	}
}

func TestImagerOutputSelectiveBootBinding(t *testing.T) {
	for _, arch := range []string{"amd64", "arm64"} {
		for _, scenario := range []string{"exact", "wrong member", "wrong profile"} {
			t.Run(arch+"/"+scenario, func(t *testing.T) {
				platform, name := "linux/"+arch, "qcow-imager-"+arch
				outputs := []DefinitionOutput{
					{Name: "disk", Format: OutputDiskImage, Platform: platform, Components: []string{"disk-producer"}},
					{Name: name, Format: OutputExecutable, Platform: platform, Components: []string{"producer"},
						Imager: &ImagerOutput{Member: "qcow-imager.efi", Profile: "original-v1"}},
				}
				selection := BootSelection{SchemaVersion: BootSelectionSchemaVersion,
					Disks:   []BootDisk{{Output: "disk", Platform: platform}},
					Imagers: []BootImager{{Output: name, Member: "qcow-imager.efi", Profile: "original-v1", Platform: platform}}}
				switch scenario {
				case "wrong member":
					selection.Imagers[0].Member = "producer"
				case "wrong profile":
					selection.Imagers[0].Profile = "replacement-v2"
				}
				err := selection.ValidateOutputs(outputs)
				if scenario == "exact" {
					if err != nil {
						t.Fatal(err)
					}
					return
				}
				var coded *e.Error
				if !errors.As(err, &coded) || coded.Code != e.CodeInvalidCatalog {
					t.Fatalf("expected invalid catalog, got %v", err)
				}
			})
		}
	}
}
