// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
)

func TestOSFrozenInputProjectionPreservesSelection(t *testing.T) {
	if _, err := exec.LookPath("jq"); err != nil {
		t.Skip("OS wrapper requires jq")
	}
	script, err := os.ReadFile(demoScript(t, "nvke-os-local.sh"))
	if err != nil {
		t.Fatal(err)
	}
	const start = "  jq --arg definition \"${definition_source}\" --arg catalog \"${definition_catalog}\" --arg frozen_catalog \"${catalog_source}\" --argjson overlays \"${definition_overlays}\" '\n"
	_, remainder, found := strings.Cut(string(script), start)
	if !found {
		t.Fatal("OS freeze projection invocation is missing")
	}
	projection, _, found := strings.Cut(remainder, "' \\\n  >\"${frozen_definition}\"")
	if !found {
		t.Fatal("OS freeze projection output is missing")
	}
	root := filepath.Dir(filepath.Dir(demoScript(t, "nvke-os-local.sh")))
	for _, selection := range []struct {
		name       string
		definition string
		catalog    string
		overlays   []string
	}{
		{
			name:       "26.04/amd64",
			definition: "os-amd64.yaml",
			catalog:    "../../catalogs/node-images",
			overlays:   []string{},
		},
		{
			name:       "26.04/arm64",
			definition: "os-arm64.yaml",
			catalog:    "../../catalogs/node-images",
			overlays:   []string{"../../catalogs/node-images/variants/diagnostic-arm64-kvm.yaml"},
		},
		{
			name:       "24.04/amd64",
			definition: "ubuntu24/definition-amd64.yaml",
			catalog:    "../../../catalogs/node-images",
			overlays: []string{
				"../../../catalogs/node-images/variants/native-toolchains.yaml",
				"../../../catalogs/node-images/variants/ubuntu24.json",
			},
		},
		{
			name:       "24.04/arm64",
			definition: "ubuntu24/definition-arm64.yaml",
			catalog:    "../../../catalogs/node-images",
			overlays: []string{
				"../../../catalogs/node-images/variants/native-toolchains.yaml",
				"../../../catalogs/node-images/variants/ubuntu24.json",
			},
		},
	} {
		t.Run(selection.name, func(t *testing.T) {
			original, err := definition.LoadDefinition(t.Context(), filepath.Join(root, "inputs/definitions/diagnostics", selection.definition))
			if err != nil {
				t.Fatal(err)
			}
			if original.Catalog.Base != selection.catalog || !slices.Equal(original.Catalog.Overlays, selection.overlays) {
				t.Fatal("maintained Definition does not select the expected ordered catalog stack")
			}
			overlays, err := json.Marshal(selection.overlays)
			if err != nil {
				t.Fatal(err)
			}
			definitionSource := "inputs/definitions/diagnostics/" + selection.definition
			expected := "catalog base " + jsonText(t, selection.catalog) + ", no overlays"
			if len(selection.overlays) > 0 {
				expected = "catalog base " + jsonText(t, selection.catalog) + ", overlays " + string(overlays) + " in this order"
			}
			refusal := "OS bootstrap requires " + definitionSource + " to select " + expected +
				" and no per-output catalog (paths relative to the Definition), but it selects "
			changes := []string{"unchanged", "foreign catalog", "output override", "foreign overlay", "foreign catalog and overlay"}
			if len(selection.overlays) > 0 {
				changes = append(changes, "missing overlays")
			}
			if len(selection.overlays) > 1 {
				changes = append(changes, "missing first overlay", "missing last overlay", "reordered overlays")
			}
			for _, change := range changes {
				t.Run(change, func(t *testing.T) {
					selected := original.Clone()
					foreignOverlay := `overlays ["../../catalogs/node-images/variants/nvidia-tcg.json"]`
					var differs string
					switch change {
					case "foreign catalog":
						selected.Catalog.Base = "foreign/catalog"
						differs = `catalog base "foreign/catalog"`
					case "output override":
						selected.Outputs[0].Catalog = &definition.Catalog{Base: selected.Catalog.Base}
						differs = "a per-output catalog on " + jsonText(t, []string{selected.Outputs[0].Name})
					case "foreign overlay":
						selected.Catalog.Overlays = []string{"../../catalogs/node-images/variants/nvidia-tcg.json"}
						differs = foreignOverlay
					case "foreign catalog and overlay":
						selected.Catalog.Base = "foreign/catalog"
						selected.Catalog.Overlays = []string{"../../catalogs/node-images/variants/nvidia-tcg.json"}
						differs = `catalog base "foreign/catalog", ` + foreignOverlay
					case "missing overlays":
						selected.Catalog.Overlays = nil
						differs = "no overlays"
					case "missing first overlay":
						selected.Catalog.Overlays = selected.Catalog.Overlays[1:]
						differs = "overlays " + jsonText(t, selected.Catalog.Overlays)
					case "missing last overlay":
						selected.Catalog.Overlays = selected.Catalog.Overlays[:len(selected.Catalog.Overlays)-1]
						differs = "overlays " + jsonText(t, selected.Catalog.Overlays)
					case "reordered overlays":
						slices.Reverse(selected.Catalog.Overlays)
						differs = "overlays " + jsonText(t, selected.Catalog.Overlays)
					}
					raw, err := json.Marshal(selected)
					if err != nil {
						t.Fatal(err)
					}
					frozenCatalog := "inputs/catalogs/node-images/" + filepath.Base(selection.catalog)
					command := exec.CommandContext(t.Context(), "jq", "--arg", "definition", definitionSource,
						"--arg", "catalog", selection.catalog,
						"--arg", "frozen_catalog", frozenCatalog,
						"--argjson", "overlays", string(overlays), projection)
					command.Stdin = bytes.NewReader(raw)
					output, err := command.Output()
					if change != "unchanged" {
						if err == nil || len(output) != 0 {
							t.Fatal("unsupported catalog selection produced frozen inputs")
						}
						var exit *exec.ExitError
						if !errors.As(err, &exit) {
							t.Fatal(err)
						}
						if got, want := strings.TrimSpace(string(exit.Stderr)), refusal+differs; !strings.HasSuffix(got, want) {
							t.Fatalf("refusal = %q, want it to end with %q", got, want)
						}
						return
					}
					if err != nil {
						t.Fatal(err)
					}
					frozen, err := definition.DecodeDefinition(output)
					if err != nil {
						t.Fatal(err)
					}
					if frozen.Catalog.Base != frozenCatalog || len(frozen.Catalog.Overlays) != len(original.Catalog.Overlays) {
						t.Fatal("frozen Definition lost its catalog stack")
					}
					for i, overlay := range original.Catalog.Overlays {
						if frozen.Catalog.Overlays[i] != filepath.Base(overlay) {
							t.Fatal("frozen Definition did not select its copied overlay")
						}
					}
					frozen.Catalog = original.Catalog
					if !reflect.DeepEqual(frozen, original) {
						t.Fatal("freezing catalog locations changed the producer selection")
					}
				})
			}
		})
	}
}

func jsonText(t *testing.T, value any) string {
	t.Helper()
	text, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(text)
}
