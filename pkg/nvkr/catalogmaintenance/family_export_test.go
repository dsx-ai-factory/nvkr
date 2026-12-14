// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package catalogmaintenance

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/factory"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/lifecycle"
	"sigs.k8s.io/yaml"
)

func familyExportFixture(t *testing.T) Config {
	t.Helper()
	base, err := filepath.Abs("../../../testdata/catalogs/kubernetes-layered")
	if err != nil {
		t.Fatal(err)
	}
	var registry map[string]any
	if err := yaml.UnmarshalStrict(readFixture(t, filepath.Join(base, catalog.RegistryFile)), &registry); err != nil {
		t.Fatal(err)
	}
	registry["sources"].(map[string]any)["app"] = catalog.Source{Repo: "https://maintenance.example.invalid/source"}
	lock, err := catalog.LoadLockContext(t.Context(), base)
	if err != nil {
		t.Fatal(err)
	}
	lock.Pins["app"] = catalog.Pin{Tag: "v1.0.0", Commit: strings.Repeat("a", 40), TreeHash: strings.Repeat("b", 40), SourceDateEpoch: 1}
	t.Chdir(t.TempDir())
	if err := os.Mkdir("catalog", 0700); err != nil {
		t.Fatal(err)
	}
	writeJSON(t, "catalog/"+catalog.RegistryFile, registry)
	writeJSON(t, "catalog/"+catalog.LockFile, lock)
	writeFixture(t, "definition.yaml", []byte("apiVersion: nvkr.dev/definition/v5\nkind: Definition\nmetadata: {name: fixture}\ncatalog: {base: catalog}\noutputs:\n- {name: tools, format: executable, platform: linux/amd64, components: [containerd]}\n"))
	environment := definition.Environment{
		APIVersion: definition.EnvironmentAPIVersion, Kind: definition.EnvironmentKind,
		Metadata:         definition.Metadata{Name: "fixture"},
		ToolchainAccess:  &definition.ToolchainAccess{PublicRoots: []string{"docker.io/library/golang"}},
		UtilityContainer: "golang@sha256:" + strings.Repeat("a", 64), UtilityPlatform: "linux/amd64",
	}
	writeJSON(t, "environment.yaml", environment)
	environment.GitHubBundle = "sibling"
	writeJSON(t, "sibling.yaml", environment)
	return Config{Definition: "definition.yaml", Environment: "environment.yaml", DevelopmentEnvironment: "sibling.yaml", Catalog: "catalog"}
}

func TestPrepareFamilyRunsReusesCommittedExports(t *testing.T) {
	for _, tc := range []struct {
		name      string
		check     bool
		missing   bool
		noExports bool
		composite bool
		code      e.Code
	}{
		{name: "committed capture present compiles"},
		{name: "committed capture present compiles in check mode", check: true},
		{name: "capture missing fails with the coded error", missing: true, code: e.CodePipelineDrift},
		{name: "capture missing fails in check mode", check: true, missing: true, code: e.CodePipelineDrift},
		{name: "composite committed capture present compiles", composite: true},
		{name: "composite committed capture present compiles in check mode", composite: true, check: true},
		{name: "no exports needs no saved Plan", noExports: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := familyExportFixture(t)
			var captures []factory.ExportPlan
			if !tc.noExports {
				captures = addMaintenanceExport(t, cfg)
			}
			if tc.composite {
				member, err := definition.LoadDefinition(t.Context(), cfg.Definition)
				if err != nil {
					t.Fatal(err)
				}
				exports := member.Exports
				member.Exports = nil
				writeJSON(t, "member.json", member)
				digest, err := member.Digest()
				if err != nil {
					t.Fatal(err)
				}
				cfg.Definition = "composite.json"
				writeJSON(t, cfg.Definition, definition.CompositeDefinition{
					APIVersion: definition.CompositeAPIVersion, Kind: definition.CompositeKind,
					Metadata: definition.Metadata{Name: "composite-export"}, Exports: exports,
					Members: []definition.CompositeMember{{Name: member.Metadata.Name, Definition: "member.json", Digest: digest}},
				})
				var bundles []*factory.GeneratedBundle
				for _, environment := range []string{cfg.Environment, cfg.DevelopmentEnvironment} {
					plan, err := factory.CompileAuthoredFiles(t.Context(), ".", cfg.Definition, environment, "test (deadbeef)", factory.CompileOptions{Exports: captures})
					if err != nil {
						t.Fatal(err)
					}
					bundle, err := factory.Render(t.Context(), plan, factory.EngineGitHub)
					if err != nil {
						t.Fatal(err)
					}
					bundles = append(bundles, bundle)
				}
				if err := factory.WriteGeneratedBundles(t.Context(), ".", bundles); err != nil {
					t.Fatal(err)
				}
			}
			if tc.missing {
				if err := os.Rename(".github/nvkr-run-sibling/plan.json", "saved-sibling-plan.json"); err != nil {
					t.Fatal(err)
				}
			}
			root, err := os.Getwd()
			if err != nil {
				t.Fatal(err)
			}
			t.Chdir(t.TempDir())
			runs, err := prepareFamilyRuns(t.Context(), cfg, "test (deadbeef)", root, tc.check)
			if tc.code != "" {
				assertCode(t, err, tc.code)
				if len(runs) != 0 {
					t.Fatal("missing capture returned family runs")
				}
				return
			}
			if err != nil || len(runs) != 2 {
				t.Fatalf("family preparation: %d runs: %v", len(runs), err)
			}
			for _, environmentPath := range []string{cfg.Environment, cfg.DevelopmentEnvironment} {
				environment, err := lifecycle.LoadEnvironment(t.Context(), filepath.Join(root, environmentPath))
				if err != nil {
					t.Fatal(err)
				}
				options, err := factory.GeneratedExportOptions(t.Context(), root, factory.EngineGitHub, environment)
				if err != nil || !reflect.DeepEqual(options.Exports, captures) || options.FetchExports {
					t.Fatalf("%s changed committed export captures: %+v: %v", environmentPath, options, err)
				}
			}
		})
	}
}
