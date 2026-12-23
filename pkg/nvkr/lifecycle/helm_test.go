// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/dsx-ai-factory/nvkr/internal/testutil/nvkefixture"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/factory"
)

func TestHelmImageDependency(t *testing.T) {
	t.Chdir(nvkefixture.Root(t))
	definitionPath := filepath.Join("docs", "examples", "nvke-module-tags", "definition.yaml")
	definition, err := LoadDefinition(t.Context(), definitionPath)
	if err != nil {
		t.Fatal(err)
	}
	environment, err := LoadEnvironment(t.Context(), filepath.Join(filepath.Dir(definitionPath), "environment-local.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	plan, err := Compile(t.Context(), definitionPath, definition, "environment.yaml", environment, "test")
	if err != nil {
		t.Fatal(err)
	}
	var charts factory.Node
	for _, node := range plan.Graph.Nodes {
		if node.ID == "package/nvke-helm" {
			charts = node
		}
	}
	if charts.HelmImage == nil || charts.HelmImage.Images["controller"].From != "package/nvke-controller" || !slices.Contains(charts.Inputs, "package/nvke-controller") || !slices.Contains(charts.Inputs, "artifact/nvke-helm/nvke-helm") {
		t.Fatalf("image dependency: %#v", charts)
	}
	definition.Outputs[1].Helm.Images["controller"] = "missing"
	assertCode(t, definition.Validate(), e.CodeInvalidCatalog)
}

func TestSourceHelmSelection(t *testing.T) {
	t.Chdir(nvkefixture.Root(t))
	for _, tc := range []struct {
		name       string
		components []string
		valid      bool
	}{
		{"one source archive", []string{"nvke-helm"}, true},
		{"missing source archive", nil, false},
		{"ambiguous source archives", []string{"first", "second"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			definitionPath := filepath.Join("docs", "examples", "nvke-module-tags", "definition.yaml")
			definition, err := LoadDefinition(t.Context(), definitionPath)
			if err != nil {
				t.Fatal(err)
			}
			definition.Outputs = []DefinitionOutput{{Name: "charts", Format: OutputHelm, Platform: "linux/amd64", Components: tc.components}}
			err = definition.Validate()
			if !tc.valid {
				assertCode(t, err, e.CodeInvalidCatalog)
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			_, err = Compile(t.Context(), definitionPath, definition, "environment.yaml", testEnvironment(), "test")
			// This producer declares a required image slot; omitting the relationship fails.
			assertCode(t, err, e.CodeInvalidCatalog)
		})
	}
}
