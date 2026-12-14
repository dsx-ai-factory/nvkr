// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/internal/runpresenter"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	authored "github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/factory"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/releaseexport"
	"sigs.k8s.io/yaml"
)

func planInspectionExportFixture(t *testing.T) *factory.Plan {
	t.Helper()
	raw, _, _ := githubActionDataCommandFixture(t)
	var baseline factory.Plan
	if err := canonical.UnmarshalExact(raw, &baseline); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "catalog"), 0700); err != nil {
		t.Fatal(err)
	}
	write := func(path string, value any) {
		t.Helper()
		raw, err := canonical.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, path), raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := os.ReadFile(filepath.Join(baseline.Definition.Catalog.Base, catalog.RegistryFile))
	if err != nil {
		t.Fatal(err)
	}
	var registry map[string]any
	if err := yaml.UnmarshalStrict(raw, &registry); err != nil {
		t.Fatal(err)
	}
	const repository = "https://unreachable.invalid/consumer"
	registry["sources"].(map[string]any)["consumer"] = catalog.Source{Repo: repository}
	write("catalog/"+catalog.RegistryFile, registry)
	lock, err := catalog.LoadLockContext(t.Context(), baseline.Definition.Catalog.Base)
	if err != nil {
		t.Fatal(err)
	}
	lock.Pins["consumer"] = catalog.Pin{Tag: "v1.0.0", Commit: strings.Repeat("a", 40), TreeHash: strings.Repeat("b", 40), SourceDateEpoch: 1}
	lock.ExportFiles = map[string]catalog.ExportFilePin{}
	capture := factory.ExportPlan{Name: "install"}
	spec := []byte("apiVersion: nvkr.dev/release-export/v1\nkind: ReleaseExport\nname: install\nschema: {pin: install-schema}\noutput: {format: yaml}\ntemplate:\n  digest: {$from: /outputs/containerd/digest}\n")
	schema := []byte(`{"$schema":"` + releaseexport.SchemaDialect + `","type":"object"}`)
	for _, row := range []struct {
		name   string
		data   []byte
		target *factory.ExportFilePlan
	}{
		{"install-spec", spec, &capture.Spec},
		{"install-schema", schema, &capture.Schema},
	} {
		pin := catalog.ExportFilePin{Type: "export-file/v1", Source: "consumer", Commit: lock.Pins["consumer"].Commit, Path: row.name + ".yaml", SHA256: fmt.Sprintf("sha256:%x", sha256.Sum256(row.data))}
		lock.ExportFiles[row.name] = pin
		*row.target = factory.ExportFilePlan{Pin: row.name, Source: pin.Source, Repository: repository, Commit: pin.Commit, Path: pin.Path, SHA256: pin.SHA256, Data: row.data}
	}
	registry["exportFiles"] = map[string]catalog.ExportFileDeclaration{
		capture.Spec.Pin:   {Source: capture.Spec.Source, Path: capture.Spec.Path},
		capture.Schema.Pin: {Source: capture.Schema.Source, Path: capture.Schema.Path},
	}
	write("catalog/"+catalog.RegistryFile, registry)
	write("catalog/"+catalog.LockFile, lock)
	baseline.Definition.Catalog.Base = "catalog"
	baseline.Definition.Exports = []authored.Export{{Name: "install", Spec: authored.ExportFileRef{Pin: "install-spec"}}}
	write("definition.yaml", baseline.Definition)
	write("environment.yaml", baseline.Environment)
	t.Chdir(root)
	plan, err := factory.CompileDocuments(t.Context(), "definition.yaml", baseline.Definition, "environment.yaml", baseline.Environment, factoryGeneratorVersion(), factory.CompileOptions{Exports: []factory.ExportPlan{capture}})
	if err != nil {
		t.Fatal(err)
	}
	// Inspection reuses captured Plan data; unsigned Plans cannot render export jobs.
	if err := os.MkdirAll(filepath.Dir(factory.FactoryPlanPath), 0700); err != nil {
		t.Fatal(err)
	}
	raw, err = canonical.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(factory.FactoryPlanPath, raw, 0600); err != nil {
		t.Fatal(err)
	}
	return plan
}

func TestPlanInspectionReusesCommittedExports(t *testing.T) {
	for _, tc := range []struct {
		name      string
		missing   bool
		noExports bool
		code      e.Code
	}{
		{name: "committed capture present compiles"},
		{name: "capture missing fails with the coded error", missing: true, code: e.CodePipelineDrift},
		{name: "no exports needs no saved Plan", missing: true, noExports: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			baseline := planInspectionExportFixture(t)
			if tc.missing {
				if err := os.Rename(factory.FactoryPlanPath, "saved-plan.json"); err != nil {
					t.Fatal(err)
				}
			}
			if tc.noExports {
				baseline.Definition.Exports = nil
				raw, err := canonical.Marshal(baseline.Definition)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile("definition.yaml", raw, 0600); err != nil {
					t.Fatal(err)
				}
			}
			before := generatedTree(t, ".")
			out, err := invokeLifecycleCLI(t, "run", "plan", "--definition", "definition.yaml", "--environment", "environment.yaml", "--format=json")
			if !reflect.DeepEqual(before, generatedTree(t, ".")) {
				t.Fatal("Plan inspection wrote files")
			}
			if tc.code != "" {
				assertLifecycleCommandCode(t, err, tc.code)
				if out != "" {
					t.Fatal("missing capture emitted a Plan")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var plan factory.Plan
			if err := canonical.UnmarshalExact([]byte(out), &plan); err != nil {
				t.Fatal(err)
			}
			if tc.noExports {
				if len(plan.Exports) != 0 {
					t.Fatal("no-export Definition acquired exports")
				}
			} else if !reflect.DeepEqual(plan.Exports, baseline.Exports) {
				t.Fatal("inspection changed committed export captures")
			}
		})
	}
}

func TestRunGenerateReportsCapturedExports(t *testing.T) {
	for _, development := range []bool{false, true} {
		for _, ui := range []string{"plain", "tui"} {
			t.Run(fmt.Sprintf("development=%t/ui=%s", development, ui), func(t *testing.T) {
				base := planInspectionExportFixture(t)
				base.Environment.GitHubDevelopment = development
				raw, err := canonical.Marshal(base.Environment)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile("environment.yaml", raw, 0600); err != nil {
					t.Fatal(err)
				}
				plan, err := factory.CompileDocuments(t.Context(), "definition.yaml", base.Definition, "environment.yaml", base.Environment, factoryGeneratorVersion(), factory.CompileOptions{Exports: base.Exports})
				if err != nil {
					t.Fatal(err)
				}
				if _, err := factory.Generate(t.Context(), plan, factory.EngineGitHub, ".", false); err != nil {
					t.Fatal(err)
				}
				app := newApp()
				var note string
				app.Metadata = map[string]interface{}{commandPresentationServicesKey: runPresentationServices{
					eligible: func(io.Writer) bool { return true },
					show: func(_ context.Context, _ runpresenter.Options, source runSnapshotSource, _ func(context.Context) error) runpresenter.Result {
						note = source.Snapshot().Note
						return runpresenter.Result{}
					},
				}}
				before := generatedTree(t, ".")
				out, err := runCLIWithCapturedStdout(t, app, "nvkr", "run", "generate", "--definition=definition.yaml", "--environment=environment.yaml", "--check", "--ui="+ui)
				if err != nil {
					t.Fatal(err)
				}
				if !reflect.DeepEqual(before, generatedTree(t, ".")) {
					t.Fatal("generation check wrote files")
				}
				want := "Build-only exports are captured in the Plan but are not signed or pushed."
				if development {
					want = "Development exports are captured in the Plan but are not signed or pushed."
				}
				shown := string(out)
				if ui == "tui" {
					shown = note
				}
				if !strings.Contains(shown, want) {
					t.Fatalf("generation omitted export limit: %q", shown)
				}
			})
		}
	}
}
