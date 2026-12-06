// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	authored "github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/factory"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/releaseexport"
	"sigs.k8s.io/yaml"
)

func exportLifecycleFixture(t *testing.T) *factory.Plan {
	t.Helper()
	definition, environment := testDefinition(t), testEnvironment()
	source := definition.Catalog.Base
	root := t.TempDir()
	t.Chdir(root)
	if err := os.MkdirAll("catalog", 0700); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(source, catalog.RegistryFile))
	if err != nil {
		t.Fatal(err)
	}
	var registry map[string]any
	if err := yaml.UnmarshalStrict(raw, &registry); err != nil {
		t.Fatal(err)
	}
	const repository = "https://unreachable.invalid/consumer"
	registry["sources"].(map[string]any)["consumer"] = catalog.Source{Repo: repository}
	writeCanonicalTestFile(t, "catalog/"+catalog.RegistryFile, registry)
	raw, err = os.ReadFile(filepath.Join(source, catalog.LockFile))
	if err != nil {
		t.Fatal(err)
	}
	var lock catalog.PinLock
	if err := yaml.UnmarshalStrict(raw, &lock); err != nil {
		t.Fatal(err)
	}
	lock.Pins["consumer"] = catalog.Pin{Tag: "v1.0.0", Commit: strings.Repeat("a", 40), TreeHash: strings.Repeat("b", 40), SourceDateEpoch: 1}
	lock.ExportFiles = map[string]catalog.ExportFilePin{}
	capture := factory.ExportPlan{Name: "install"}
	spec := []byte("apiVersion: nvkr.dev/release-export/v1\nkind: ReleaseExport\nname: install\nschema: {pin: install-schema}\noutput: {format: yaml}\ntemplate:\n  digest: {$from: /outputs/cli/digest}\n")
	schema := []byte(`{"$schema":"` + releaseexport.SchemaDialect + `","type":"object"}`)
	for _, row := range []struct {
		name    string
		data    []byte
		dialect string
		target  *factory.ExportFilePlan
	}{
		{"install-spec", spec, "", &capture.Spec}, {"install-schema", schema, releaseexport.SchemaDialect, &capture.Schema},
	} {
		pin := catalog.ExportFilePin{Type: "export-file/v1", Source: "consumer", Commit: strings.Repeat("c", 40), Path: row.name + ".yaml", SHA256: fmt.Sprintf("sha256:%x", sha256.Sum256(row.data)), Dialect: row.dialect}
		lock.ExportFiles[row.name] = pin
		*row.target = factory.ExportFilePlan{Pin: row.name, Source: pin.Source, Repository: repository, Commit: pin.Commit, Path: pin.Path, SHA256: pin.SHA256, Dialect: pin.Dialect, Data: slices.Clone(row.data)}
	}
	writeCanonicalTestFile(t, "catalog/"+catalog.LockFile, lock)
	definition.Catalog = Catalog{Base: "catalog"}
	definition.Exports = []authored.Export{{Name: "install", Spec: authored.ExportFileRef{Pin: "install-spec"}}}
	environment.Publication, environment.Signing = nil, nil
	writeCanonicalTestFile(t, "definition.json", definition)
	writeCanonicalTestFile(t, "environment.json", environment)
	plan, _, err := factory.CaptureCompileFiles(t.Context(), ".", "definition.json", "environment.json", "test (deadbeef)", factory.CompileOptions{Exports: []factory.ExportPlan{capture}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := factory.Generate(t.Context(), plan, factory.EngineGitHub, ".", false); err != nil {
		t.Fatal(err)
	}
	return plan
}

func TestExportGenerateCheckReusesCommittedData(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*testing.T)
		drift  bool
	}{
		{name: "offline unchanged lock"},
		{name: "spec pin", drift: true, mutate: func(t *testing.T) {
			mutateLifecycleExportLock(t, func(lock *catalog.PinLock) {
				p := lock.ExportFiles["install-spec"]
				p.Commit = strings.Repeat("d", 40)
				lock.ExportFiles["install-spec"] = p
			})
		}},
		{name: "schema pin", drift: true, mutate: func(t *testing.T) {
			mutateLifecycleExportLock(t, func(lock *catalog.PinLock) {
				p := lock.ExportFiles["install-schema"]
				p.Commit = strings.Repeat("d", 40)
				lock.ExportFiles["install-schema"] = p
			})
		}},
		{name: "schema dialect", drift: true, mutate: func(t *testing.T) {
			mutateLifecycleExportLock(t, func(lock *catalog.PinLock) {
				p := lock.ExportFiles["install-schema"]
				p.Dialect = "https://example.invalid/future"
				lock.ExportFiles["install-schema"] = p
			})
		}},
		{name: "source repository", drift: true, mutate: func(t *testing.T) {
			raw, err := os.ReadFile("catalog/" + catalog.RegistryFile)
			if err != nil {
				t.Fatal(err)
			}
			var registry map[string]any
			if err := yaml.UnmarshalStrict(raw, &registry); err != nil {
				t.Fatal(err)
			}
			registry["sources"].(map[string]any)["consumer"] = catalog.Source{Repo: "https://unreachable.invalid/other"}
			writeCanonicalTestFile(t, "catalog/"+catalog.RegistryFile, registry)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan := exportLifecycleFixture(t)
			want, err := plan.Digest()
			if err != nil {
				t.Fatal(err)
			}
			if tc.mutate != nil {
				tc.mutate(t)
			}
			got, err := GenerateFiles(t.Context(), "definition.json", "environment.json", "test (deadbeef)", factory.EngineGitHub, ".", true)
			if tc.drift {
				assertCode(t, err, e.CodePipelineDrift)
				return
			}
			if err != nil || got != want {
				t.Fatalf("offline check changed Plan: %s / %s: %v", got, want, err)
			}
		})
	}
}

func mutateLifecycleExportLock(t *testing.T, mutate func(*catalog.PinLock)) {
	t.Helper()
	raw, err := os.ReadFile("catalog/" + catalog.LockFile)
	if err != nil {
		t.Fatal(err)
	}
	var lock catalog.PinLock
	if err := yaml.UnmarshalStrict(raw, &lock); err != nil {
		t.Fatal(err)
	}
	mutate(&lock)
	writeCanonicalTestFile(t, "catalog/"+catalog.LockFile, lock)
}

func TestPrepareCapturedFilesReusesCommittedExports(t *testing.T) {
	for _, tc := range []struct {
		name   string
		gitlab bool
		mutate func(*testing.T)
		code   e.Code
	}{
		{name: "unchanged export with unreachable repository"},
		{name: "GitLab export with unreachable repository", gitlab: true},
		{name: "changed lock", code: e.CodePipelineDrift, mutate: func(t *testing.T) {
			mutateLifecycleExportLock(t, func(lock *catalog.PinLock) {
				pin := lock.ExportFiles["install-schema"]
				pin.Commit = strings.Repeat("d", 40)
				lock.ExportFiles["install-schema"] = pin
			})
		}},
		{name: "missing committed Plan", code: e.CodePipelineDrift, mutate: func(t *testing.T) {
			if err := os.Rename(factory.FactoryPlanPath, "saved-plan.json"); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan := exportLifecycleFixture(t)
			if tc.gitlab {
				plan.Environment.GitLab = &authored.GitLab{APIURL: "https://gitlab.example.test/api/v4", ProjectID: 7, APIReadCredentialRef: "gitlab:NVKR_API_READ", APIReadCredentialKind: "private-token",
					Runners: map[string]authored.GitLabRunner{"linux/amd64": {Tags: []string{"synthetic-native-runner"}, BootstrapImage: "registry.example.test/go@sha256:" + strings.Repeat("a", 64)}}}
				writeCanonicalTestFile(t, "environment.json", plan.Environment)
				var err error
				plan, err = CompileFiles(t.Context(), "definition.json", "environment.json", plan.GeneratorVersion, factory.CompileOptions{Exports: plan.Exports})
				if err != nil {
					t.Fatal(err)
				}
				if _, err := factory.Generate(t.Context(), plan, factory.EngineGitLab, ".", false); err != nil {
					t.Fatal(err)
				}
				if err := os.Rename(factory.FactoryPlanPath, "saved-github-plan.json"); err != nil {
					t.Fatal(err)
				}
			}
			if tc.mutate != nil {
				tc.mutate(t)
			}
			root, err := os.Getwd()
			if err != nil {
				t.Fatal(err)
			}
			t.Chdir(t.TempDir())
			prepared, err := PrepareCapturedFiles(t.Context(), root, "definition.json", "environment.json", plan.GeneratorVersion, "captured-exports")
			if tc.code != "" {
				assertCode(t, err, tc.code)
				if prepared != nil {
					t.Fatal("refused export reuse returned a prepared Run")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			want, err := plan.Digest()
			if err != nil {
				t.Fatal(err)
			}
			if prepared.Description().PlanDigest != want {
				t.Fatal("preparation changed the committed export Plan")
			}
			var snapshot factory.InputSnapshot
			if err := canonical.UnmarshalExact([]byte(prepared.inputs), &snapshot); err != nil {
				t.Fatal(err)
			}
			replay, err := factory.CompileSnapshot(t.Context(), snapshot, plan.GeneratorVersion)
			if err != nil {
				t.Fatal(err)
			}
			got, err := replay.Digest()
			if err != nil || got != want {
				t.Fatalf("captured exports did not reproduce the Plan: %s / %s: %v", got, want, err)
			}
		})
	}
}

func TestExportHostedFinalizeReusesCommittedData(t *testing.T) {
	plan := exportLifecycleFixture(t)
	writeCanonicalTestFile(t, "plan.json", plan)
	artifacts := map[string]factory.Artifact{}
	for _, artifact := range plan.Graph.Artifacts {
		artifacts[artifact.ID] = artifact
	}
	for _, node := range plan.Graph.Nodes {
		if node.Kind != factory.NodeVerify {
			continue
		}
		for _, id := range node.Inputs {
			artifact := artifacts[id]
			if artifact.Kind == "producer-result" {
				input := artifacts["artifact/"+artifact.BuildTarget+"/"+artifact.Component]
				writeCanonicalTestFile(t, artifact.Path, fixtureProducerResult(t, plan, artifact, input.Path))
			} else {
				if err := os.MkdirAll(filepath.Dir(artifact.Path), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(artifact.Path, []byte("synthetic export replay payload"), 0755); err != nil {
					t.Fatal(err)
				}
			}
		}
		if err := factory.ExecuteNode(t.Context(), plan, node.ID, nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	for _, node := range plan.Graph.Nodes {
		if node.Kind == factory.NodeSBOM {
			if err := factory.ExecuteNode(t.Context(), plan, node.ID, nil, nil); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := factory.ExecuteNode(t.Context(), plan, "package/cli", nil, nil); err != nil {
		t.Fatal(err)
	}
	writeHostedRestoreOutcomes(t, ".nvkr/factory", plan)
	run, err := FinalizeGenerated(t.Context(), "definition.json", "environment.json", "plan.json", "test (deadbeef)", "offline-exports", ".nvkr/factory", ".nvkr/run.json")
	if err != nil || run == nil || run.Status != RunComplete {
		t.Fatalf("offline finalizer: run=%+v, err=%v", run, err)
	}
}

func TestExportCompileProgressFilesReusesCommittedData(t *testing.T) {
	for _, composite := range []bool{false, true} {
		t.Run(fmt.Sprintf("composite=%t", composite), func(t *testing.T) {
			plan := exportLifecycleFixture(t)
			definitionPath := "definition.json"
			if composite {
				member := plan.Definition.Clone()
				member.Exports = nil
				writeCanonicalTestFile(t, "member.json", member)
				digest, err := member.Digest()
				if err != nil {
					t.Fatal(err)
				}
				definitionPath = "composite.json"
				writeCanonicalTestFile(t, definitionPath, authored.CompositeDefinition{
					APIVersion: authored.CompositeAPIVersion, Kind: authored.CompositeKind,
					Metadata: authored.Metadata{Name: "composite-export"}, Exports: plan.Definition.Exports,
					Members: []authored.CompositeMember{{Name: member.Metadata.Name, Definition: "member.json", Digest: digest}},
				})
				plan, err = CompileFiles(t.Context(), definitionPath, "environment.json", plan.GeneratorVersion, factory.CompileOptions{Exports: plan.Exports})
				if err != nil {
					t.Fatal(err)
				}
				if _, err := factory.Generate(t.Context(), plan, factory.EngineGitHub, ".", false); err != nil {
					t.Fatal(err)
				}
			}
			monitor, err := CompileProgressFiles(t.Context(), definitionPath, "environment.json", plan.GeneratorVersion)
			if err != nil {
				t.Fatal(err)
			}
			want, err := plan.Digest()
			if err != nil || monitor.Snapshot().PlanDigest != want {
				t.Fatalf("offline progress changed export Plan identity: %v", err)
			}
		})
	}
}

func TestCompileFilesReusesCommittedExports(t *testing.T) {
	for _, tc := range []struct {
		name      string
		missing   bool
		composite bool
		explicit  bool
		capture   bool
		code      e.Code
	}{
		{name: "committed capture present compiles"},
		{name: "capture missing fails with the coded error", missing: true, code: e.CodePipelineDrift},
		{name: "composite committed capture present compiles", composite: true},
		{name: "composite capture missing fails", composite: true, missing: true, code: e.CodePipelineDrift},
		{name: "explicit empty options do not load committed captures", explicit: true, code: e.CodePipelineDrift},
		{name: "explicit captures need no saved Plan", explicit: true, capture: true, missing: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			baseline := exportLifecycleFixture(t)
			definitionPath := "definition.json"
			if tc.composite {
				member := baseline.Definition.Clone()
				member.Exports = nil
				writeCanonicalTestFile(t, "member.json", member)
				digest, err := member.Digest()
				if err != nil {
					t.Fatal(err)
				}
				definitionPath = "composite.json"
				writeCanonicalTestFile(t, definitionPath, authored.CompositeDefinition{
					APIVersion: authored.CompositeAPIVersion, Kind: authored.CompositeKind,
					Metadata: authored.Metadata{Name: "composite-export"}, Exports: baseline.Definition.Exports,
					Members: []authored.CompositeMember{{Name: member.Metadata.Name, Definition: "member.json", Digest: digest}},
				})
				baseline, err = CompileFiles(t.Context(), definitionPath, "environment.json", baseline.GeneratorVersion, factory.CompileOptions{Exports: baseline.Exports})
				if err != nil {
					t.Fatal(err)
				}
				if _, err := factory.Generate(t.Context(), baseline, factory.EngineGitHub, ".", false); err != nil {
					t.Fatal(err)
				}
			}
			if tc.missing {
				if err := os.Rename(factory.FactoryPlanPath, "saved-plan.json"); err != nil {
					t.Fatal(err)
				}
			}
			var options []factory.CompileOptions
			if tc.explicit {
				options = []factory.CompileOptions{{}}
				if tc.capture {
					options[0].Exports = baseline.Exports
				}
			}
			plan, err := CompileFiles(t.Context(), definitionPath, "environment.json", baseline.GeneratorVersion, options...)
			if tc.code != "" {
				assertCode(t, err, tc.code)
				if plan != nil {
					t.Fatal("failed compilation returned a Plan")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			want, err := baseline.Digest()
			if err != nil {
				t.Fatal(err)
			}
			got, err := plan.Digest()
			if err != nil || got != want {
				t.Fatalf("compilation changed committed exports: %s / %s: %v", got, want, err)
			}
		})
	}
}

func TestCompileReusesCommittedExports(t *testing.T) {
	for _, tc := range []struct {
		name      string
		missing   bool
		noExports bool
		invalid   bool
		code      e.Code
	}{
		{name: "committed capture present compiles"},
		{name: "capture missing fails with the coded error", missing: true, code: e.CodePipelineDrift},
		{name: "no exports needs no saved Plan", missing: true, noExports: true},
		{name: "invalid Definition precedes missing capture", missing: true, invalid: true, code: e.CodeInvalidCatalog},
	} {
		t.Run(tc.name, func(t *testing.T) {
			baseline := exportLifecycleFixture(t)
			if tc.missing {
				if err := os.Rename(factory.FactoryPlanPath, "saved-plan.json"); err != nil {
					t.Fatal(err)
				}
			}
			input := baseline.Definition.Clone()
			if tc.noExports {
				input.Exports = nil
			}
			if tc.invalid {
				input.APIVersion = "invalid"
			}
			plan, err := Compile(t.Context(), "definition.json", input, "environment.json", baseline.Environment, baseline.GeneratorVersion)
			if tc.code != "" {
				assertCode(t, err, tc.code)
				if plan != nil {
					t.Fatal("missing capture returned a Plan")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if tc.noExports {
				if len(plan.Exports) != 0 {
					t.Fatal("no-export Definition acquired exports")
				}
				return
			}
			want, err := baseline.Digest()
			if err != nil {
				t.Fatal(err)
			}
			got, err := plan.Digest()
			if err != nil || got != want {
				t.Fatalf("compilation changed committed exports: %s / %s: %v", got, want, err)
			}
		})
	}
}
