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

func exportLifecycleInputsFixture(t *testing.T) *factory.Plan {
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
		name   string
		data   []byte
		target *factory.ExportFilePlan
	}{
		{"install-spec", spec, &capture.Spec}, {"install-schema", schema, &capture.Schema},
	} {
		pin := catalog.ExportFilePin{Type: "export-file/v1", Source: "consumer", Commit: lock.Pins["consumer"].Commit, Path: row.name + ".yaml", SHA256: fmt.Sprintf("sha256:%x", sha256.Sum256(row.data))}
		lock.ExportFiles[row.name] = pin
		*row.target = factory.ExportFilePlan{Pin: row.name, Source: pin.Source, Repository: repository, Commit: pin.Commit, Path: pin.Path, SHA256: pin.SHA256, Data: slices.Clone(row.data)}
	}
	registry["exportFiles"] = map[string]catalog.ExportFileDeclaration{
		capture.Spec.Pin:   {Source: capture.Spec.Source, Path: capture.Spec.Path},
		capture.Schema.Pin: {Source: capture.Schema.Source, Path: capture.Schema.Path},
	}
	writeCanonicalTestFile(t, "catalog/"+catalog.RegistryFile, registry)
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
	return plan
}

func exportLifecycleFixture(t *testing.T) *factory.Plan {
	t.Helper()
	plan := publishingLifecycleExportFixture(t)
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
				p.SHA256 = "sha256:" + strings.Repeat("d", 64)
				lock.ExportFiles["install-spec"] = p
			})
		}},
		{name: "schema pin", drift: true, mutate: func(t *testing.T) {
			mutateLifecycleExportLock(t, func(lock *catalog.PinLock) {
				p := lock.ExportFiles["install-schema"]
				p.SHA256 = "sha256:" + strings.Repeat("d", 64)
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
		refuse bool
		plain  bool
		mutate func(*testing.T)
		code   e.Code
	}{
		{name: "unchanged export with unreachable repository"},
		{name: "PrepareFiles unchanged", plain: true},
		{name: "PrepareFiles stale", plain: true, code: e.CodePipelineDrift, mutate: staleLifecycleExportCapture},
		{name: "GitLab export generation refused", gitlab: true, refuse: true},
		{name: "GitLab captured preparation refused", gitlab: true, code: e.CodeEngineCapability},
		{name: "PrepareFiles GitLab committed capture with unreachable repository", gitlab: true, plain: true},
		{name: "changed lock", code: e.CodePipelineDrift, mutate: func(t *testing.T) {
			mutateLifecycleExportLock(t, func(lock *catalog.PinLock) {
				pin := lock.ExportFiles["install-schema"]
				pin.SHA256 = "sha256:" + strings.Repeat("d", 64)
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
				plan.Environment.Signing, plan.Environment.Publication = nil, nil
				plan.Environment.GitLab = &authored.GitLab{APIURL: "https://gitlab.example.test/api/v4", ProjectID: 7, APIReadCredentialRef: "gitlab:NVKR_API_READ", APIReadCredentialKind: "private-token",
					Runners: map[string]authored.GitLabRunner{"linux/amd64": {Tags: []string{"synthetic-native-runner"}, BootstrapImage: "registry.example.test/go@sha256:" + strings.Repeat("a", 64)}}}
				writeCanonicalTestFile(t, "environment.json", plan.Environment)
				var err error
				plan, err = CompileFiles(t.Context(), "definition.json", "environment.json", plan.GeneratorVersion, factory.CompileOptions{Exports: plan.Exports})
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(authored.GitLabDefaultCIConfigPath, []byte("include:\n  - local: .gitlab/nvkr-run/pipeline.yml\n"), 0600); err != nil {
					t.Fatal(err)
				}
				if err := factory.AdmitGitLabRoot(t.Context(), plan, "."); err != nil {
					t.Fatal(err)
				}
				_, err = factory.Generate(t.Context(), plan, factory.EngineGitLab, ".", false)
				assertCode(t, err, e.CodeEngineCapability)
				if _, err := os.Stat(factory.GitLabPlanPath); !os.IsNotExist(err) {
					t.Fatalf("refused generation wrote a Plan: %v", err)
				}
				if tc.refuse {
					return
				}
				// Replay uses captured data without generating an unsupported workflow.
				writeCanonicalTestFile(t, factory.GitLabPlanPath, plan)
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
			var prepared *PreparedRun
			if tc.plain {
				prepared, err = PrepareFiles(t.Context(), "definition.json", "environment.json", plan.GeneratorVersion, "plain-exports", PreparationOptions{})
			} else {
				t.Chdir(t.TempDir())
				prepared, err = PrepareCapturedFiles(t.Context(), root, "definition.json", "environment.json", plan.GeneratorVersion, "captured-exports", PreparationOptions{})
			}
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
			if tc.plain {
				return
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
	// Finalization remains independent of export rendering and publication.
	plan := exportLifecycleInputsFixture(t)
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
	for _, tc := range []struct {
		name             string
		composite, stale bool
		code             e.Code
	}{
		{name: "simple"}, {name: "composite", composite: true},
		{name: "stale simple", stale: true, code: e.CodePipelineDrift},
		{name: "stale composite", composite: true, stale: true, code: e.CodePipelineDrift},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan := exportLifecycleFixture(t)
			definitionPath := "definition.json"
			if tc.composite {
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
			if tc.stale {
				staleLifecycleExportCapture(t)
			}
			monitor, err := CompileProgressFiles(t.Context(), definitionPath, "environment.json", plan.GeneratorVersion)
			if tc.code != "" {
				assertCode(t, err, tc.code)
				if monitor != nil {
					t.Fatal("stale capture returned progress")
				}
				return
			}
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

func staleLifecycleExportCapture(t *testing.T) {
	t.Helper()
	mutateLifecycleExportLock(t, func(lock *catalog.PinLock) {
		pin := lock.ExportFiles["install-schema"]
		pin.SHA256 = "sha256:" + strings.Repeat("d", 64)
		lock.ExportFiles["install-schema"] = pin
	})
}

func TestExportHostedHandoffReplaysCaptures(t *testing.T) {
	for _, tc := range []struct {
		name  string
		stale bool
		code  e.Code
	}{
		{name: "unchanged reaches signing admission", code: e.CodeEngineCapability},
		{name: "stale capture", stale: true, code: e.CodePipelineDrift},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan := exportLifecycleInputsFixture(t)
			writeCanonicalTestFile(t, "plan.json", plan)
			for key, value := range qualificationProducerEnvironment() {
				t.Setenv(key, value)
			}
			if tc.stale {
				staleLifecycleExportCapture(t)
			}
			run, err := FinalizeGeneratedWithHandoff(t.Context(), "definition.json", "environment.json", "plan.json", plan.GeneratorVersion, "42-2", ".nvkr/factory", "run.json", "handoff.json")
			assertCode(t, err, tc.code)
			if run != nil {
				t.Fatal("rejected handoff returned a Run")
			}
		})
	}
}

func TestExportHostedReplayBoundaries(t *testing.T) {
	for _, entry := range []struct {
		name  string
		check func(*testing.T, *factory.Plan) error
	}{
		{"GitLab finalizer", func(t *testing.T, plan *factory.Plan) error {
			replay, snapshot, err := captureGitLabFinalizerInputs(t.Context(), plan, plan.GeneratorVersion)
			if err == nil && (len(snapshot.Exports) != 1 || len(replay.Exports) != 1) {
				t.Fatal("lost export capture")
			}
			return err
		}},
		{"qualification files", func(t *testing.T, plan *factory.Plan) error {
			return checkQualificationFileInputs(t.Context(), QualificationFilesOptions{DefinitionPath: plan.DefinitionPath, EnvironmentPath: plan.EnvironmentPath}, plan)
		}},
		{"development qualification", func(t *testing.T, plan *factory.Plan) error {
			return checkDevelopmentQualificationInputs(t.Context(), plan)
		}},
	} {
		for _, tc := range []struct {
			name  string
			stale bool
			code  e.Code
		}{
			{name: "unchanged offline"}, {name: "stale capture", stale: true, code: e.CodePipelineDrift},
		} {
			t.Run(entry.name+"/"+tc.name, func(t *testing.T) {
				plan := exportLifecycleInputsFixture(t)
				if tc.stale {
					staleLifecycleExportCapture(t)
				}
				if entry.name == "development qualification" {
					for _, name := range []string{"definition.json", "environment.json", "catalog/" + catalog.RegistryFile, "catalog/" + catalog.LockFile} {
						raw, err := os.ReadFile(name)
						if err != nil {
							t.Fatal(err)
						}
						destination := filepath.Join(DevelopmentQualificationSourceRoot, name)
						if err := os.MkdirAll(filepath.Dir(destination), 0700); err != nil {
							t.Fatal(err)
						}
						if err := os.WriteFile(destination, raw, 0600); err != nil {
							t.Fatal(err)
						}
					}
				}
				err := entry.check(t, plan)
				if tc.code != "" {
					assertCode(t, err, tc.code)
				} else if err != nil {
					t.Fatal(err)
				}
			})
		}
	}
}

func TestGenerationExportNotice(t *testing.T) {
	for _, tc := range []struct {
		name                                      string
		development, publishing, empty, composite bool
		want                                      string
	}{
		{name: "production", publishing: true},
		{name: "development", development: true, want: "Development exports are captured in the Plan but are not signed or pushed."},
		{name: "build-only", want: "Build-only exports are captured in the Plan but are not signed or pushed."},
		{name: "no exports", empty: true},
		{name: "composite development", development: true, composite: true, want: "Development exports are captured in the Plan but are not signed or pushed."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan := exportLifecycleInputsFixture(t)
			if tc.publishing {
				plan = publishingLifecycleExportFixture(t)
			}
			plan.Environment.GitHubDevelopment = tc.development
			writeCanonicalTestFile(t, "environment.json", plan.Environment)
			if tc.empty {
				plan.Definition.Exports = nil
				writeCanonicalTestFile(t, "definition.json", plan.Definition)
			}
			definitionPath := "definition.json"
			if tc.composite {
				member := plan.Definition.Clone()
				member.Exports = nil
				writeCanonicalTestFile(t, "member.json", member)
				digest, err := member.Digest()
				if err != nil {
					t.Fatal(err)
				}
				definitionPath = "composite.json"
				writeCanonicalTestFile(t, definitionPath, authored.CompositeDefinition{APIVersion: authored.CompositeAPIVersion, Kind: authored.CompositeKind, Metadata: authored.Metadata{Name: "notice"}, Exports: plan.Definition.Exports, Members: []authored.CompositeMember{{Name: member.Metadata.Name, Definition: "member.json", Digest: digest}}})
			}
			notice, err := GenerationNoticeFiles(t.Context(), definitionPath, "environment.json")
			if err != nil || notice != tc.want {
				t.Fatalf("notice=%q want=%q err=%v", notice, tc.want, err)
			}
		})
	}
}

func TestExportGenerationRefusesBeforeCaptureAccess(t *testing.T) {
	for _, tc := range []struct {
		name, engine string
		change       func(*factory.Plan)
	}{
		{name: "GitLab", engine: factory.EngineGitLab},
		{name: "Tekton", engine: factory.EngineTekton},
		{name: "custom credential", engine: factory.EngineGitHub, change: func(p *factory.Plan) {
			p.Environment.Publication.Anonymous = false
			p.Environment.Publication.CredentialRef = "github:CUSTOM_WRITER"
		}},
		{name: "unsigned", engine: factory.EngineGitHub, change: func(p *factory.Plan) { p.Environment.Signing = nil }},
	} {
		for _, check := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/check=%t", tc.name, check), func(t *testing.T) {
				plan := publishingLifecycleExportFixture(t)
				if tc.change != nil {
					tc.change(plan)
					writeCanonicalTestFile(t, "environment.json", plan.Environment)
				}
				root := filepath.Join(t.TempDir(), "missing")
				// No committed captures exist there, and the pinned source is
				// unreachable. Capability admission must win in either mode.
				_, err := GenerateFiles(t.Context(), "definition.json", "environment.json", plan.GeneratorVersion, tc.engine, root, check)
				assertCode(t, err, e.CodeEngineCapability)
				if _, err := os.Lstat(root); !os.IsNotExist(err) {
					t.Fatal("rejected generation wrote output")
				}
			})
		}
	}
}
