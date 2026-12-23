// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package inputinspect

import (
	"fmt"
	"io/fs"
	"path/filepath"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	"sigs.k8s.io/yaml"
)

// Check local catalog joins from each maintained or teaching Definition's
// authored location. The inspection loader checks recorded pins and applies
// overlays in order without fetching or authenticating private sources.
func TestAuthoredDefinitionsResolveCatalogStacks(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	read := definition.RootReader(root)
	checked := make(map[string]bool)
	// These tutorials document a separate pin step. Their registries are
	// checked below, but a full join requires the generated lock and source.
	unpinnedExamples := map[string]string{
		"docs/examples/authoring-lab/definition.yaml":            "docs/examples/authoring-lab/catalog",
		"docs/examples/nvke-controller-bindings/definition.yaml": "docs/examples/nvke-controller-bindings",
		"docs/examples/nvke-pin-set/definition.yaml":             "docs/examples/nvke-pin-set",
	}
	for _, dir := range []string{"inputs/definitions", "docs/examples"} {
		t.Run(dir, func(t *testing.T) {
			definitions := 0
			err := filepath.WalkDir(filepath.Join(root, dir), func(file string, entry fs.DirEntry, err error) error {
				if err != nil {
					return err
				}
				if entry.IsDir() && file == filepath.Join(root, "docs", "examples", "authoring-lab", "upstream") {
					return filepath.SkipDir // Source-owned inputs, not NVKR Definitions.
				}
				if !entry.Type().IsRegular() {
					return nil
				}
				switch filepath.Ext(file) {
				case ".yaml", ".yml", ".json":
				default:
					return nil
				}
				name, err := filepath.Rel(root, file)
				if err != nil {
					return err
				}
				name = filepath.ToSlash(name)
				raw, err := read(t.Context(), name)
				if err != nil {
					return err
				}
				var header struct {
					Kind string `json:"kind"`
				}
				if err := yaml.Unmarshal(raw, &header); err != nil {
					t.Errorf("reading document kind for %s: %v", name, err)
					return nil
				}
				if header.Kind != definition.DefinitionKind {
					return nil
				}
				definitions++
				t.Run(name[len(dir)+1:], func(t *testing.T) {
					def, err := definition.LoadDefinition(t.Context(), file)
					if err != nil {
						t.Fatal(err)
					}
					check := func(label string, spec definition.Catalog) {
						t.Helper()
						resolve := func(ref string) string {
							rel := filepath.Join(filepath.Dir(name), filepath.FromSlash(ref))
							if ref == "" || filepath.IsAbs(ref) || !filepath.IsLocal(rel) {
								t.Fatalf("%s: invalid repository-relative reference %q", label, ref)
							}
							return filepath.ToSlash(rel)
						}
						overlays := make([]string, 0, len(spec.Overlays))
						for _, ref := range spec.Overlays {
							overlays = append(overlays, resolve(ref))
						}
						base := resolve(spec.Base)
						key := fmt.Sprintf("%q", append([]string{base}, overlays...))
						if base == unpinnedExamples[name] && len(overlays) == 0 {
							registry := filepath.ToSlash(filepath.Join(base, catalog.RegistryFile))
							raw, err := read(t.Context(), registry)
							if err != nil {
								t.Fatalf("%s: reading unpinned teaching registry %s: %v", label, registry, err)
							}
							var header struct {
								Kind string `json:"kind"`
							}
							if err := yaml.Unmarshal(raw, &header); err != nil || header.Kind != "SourceBuildRegistry" {
								t.Fatalf("%s: %s must be a SourceBuildRegistry: kind=%q, err=%v", label, registry, header.Kind, err)
							}
							t.Logf("%s: %s is declaration-only until its documented pin step", label, registry)
							return
						}
						if checked[key] {
							return
						}
						if _, err := catalog.DescribeStackContext(t.Context(), root, base, overlays); err != nil {
							t.Errorf("%s: resolving catalog %q and ordered overlays %q: %v", label, base, overlays, err)
							return
						}
						checked[key] = true
					}
					check("default", def.Catalog)
					for _, spec := range def.Catalogs {
						check("candidate", spec)
					}
					for _, output := range def.Outputs {
						if output.Catalog != nil {
							check("output "+output.Name, *output.Catalog)
						}
					}
					for _, tool := range def.InternalTools {
						if tool.Catalog != nil {
							check("internal tool "+tool.Name, *tool.Catalog)
						}
					}
				})
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			if definitions == 0 {
				t.Fatal("found no authored Definitions")
			}
		})
	}
}
