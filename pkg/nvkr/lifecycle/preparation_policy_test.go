// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	authored "github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestDryRunPreparationPolicy(t *testing.T) {
	source, err := filepath.Abs("../../../inputs/catalogs")
	if err != nil {
		t.Fatal(err)
	}
	for _, route := range []string{"explicit", "captured", "built-in", "composite"} {
		for _, acquire := range []bool{false, true} {
			t.Run(route+map[bool]string{false: "/local", true: "/source-required"}[acquire], func(t *testing.T) {
				root, _ := starterCatalog(t, "host-package", false)
				d := Definition{APIVersion: DefinitionAPIVersion, Kind: DefinitionKind,
					Metadata: Metadata{Name: "preview"}, Catalog: Catalog{Base: "catalog"},
					Outputs: []DefinitionOutput{{Name: "output", Format: OutputExecutable, Platform: "linux/amd64", Components: []string{"artifact"}}}}
				if acquire {
					if err := os.CopyFS(filepath.Join(root, "catalogs"), os.DirFS(source)); err != nil {
						t.Fatal(err)
					}
					d.Catalog.Base = "catalogs/nvke"
				}
				writeCanonicalTestFile(t, filepath.Join(root, "definition.json"), d)
				t.Chdir(root)
				definitionPath := "definition.json"
				if route == "composite" {
					digest, err := d.Digest()
					if err != nil {
						t.Fatal(err)
					}
					writeCanonicalTestFile(t, "composite.json", authored.CompositeDefinition{
						APIVersion: authored.CompositeAPIVersion, Kind: authored.CompositeKind,
						Metadata: Metadata{Name: "preview"},
						Members:  []authored.CompositeMember{{Name: d.Metadata.Name, Definition: definitionPath, Digest: digest}},
					})
					definitionPath = "composite.json"
				}
				prepare := func(dry bool) (*PreparedRun, error) {
					policy := PreparationOptions{DryRun: dry}
					switch route {
					case "captured":
						return PrepareCapturedFiles(t.Context(), root, definitionPath, "environment.json", "test", "preview", policy)
					case "built-in":
						return PrepareDefaultLocal(t.Context(), root, definitionPath, "test", "preview", policy)
					default:
						return PrepareFiles(t.Context(), definitionPath, "environment.json", "test", "preview", policy)
					}
				}
				// Source acquisition cannot run Git. Catalog owner tests also
				// prove refusal before temporary Git-store creation.
				t.Setenv("PATH", filepath.Join(root, "absent"))
				prepared, err := prepare(true)
				if acquire {
					assertCode(t, err, e.CodeEngineCapability)
					if prepared != nil {
						t.Fatal("refusal exposed a prepared Run")
					}
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				live, err := prepare(false)
				if err != nil {
					t.Fatal(err)
				}
				if !reflect.DeepEqual(prepared.Description(), live.Description()) || prepared.inputs != live.inputs {
					t.Fatal("dry preparation changed local Plan identity or captured inputs")
				}
			})
		}
	}
}
