// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	authored "github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/development"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
	yamlv3 "go.yaml.in/yaml/v3"
	"sigs.k8s.io/yaml"
)

func publishingExportFixture(t *testing.T) (string, *Plan) {
	t.Helper()
	root, base, _ := exportFactoryFixture(t)
	environment := base.Environment.Clone()
	environment.Publication = &authored.Publication{RepositoryPrefix: "ghcr.io/example/project", CredentialRef: "github:GITHUB_TOKEN", Mode: "per-output-v1"}
	environment.Signing = cosignSigningProfile()
	definition := base.Definition.Clone()
	definition.CosignTool = "cosign"
	writeSnapshotFixtureDocument(t, root, snapshotDefinition, definition)
	raw, err := os.ReadFile(filepath.Join(root, "catalog", catalog.RegistryFile))
	if err != nil {
		t.Fatal(err)
	}
	var registry map[string]any
	if err := yaml.UnmarshalStrict(raw, &registry); err != nil {
		t.Fatal(err)
	}
	registry["sources"].(map[string]any)["cosign"] = catalog.Source{Repo: "https://example.invalid/cosign", Tool: &catalog.ToolSource{Format: ToolFormatTarGzip, URL: "https://example.invalid/cosign.tar.gz", Platform: "linux/amd64", ExecutablePath: "cosign"}}
	writeSnapshotFixtureDocument(t, root, "catalog/"+catalog.RegistryFile, registry)
	lock := readExportFixtureLock(t, root)
	lock.Pins["cosign"] = catalog.Pin{Tag: "v1.0.0", Commit: strings.Repeat("a", 40), TreeHash: strings.Repeat("b", 40), SourceDateEpoch: 1, Tool: &catalog.ToolPin{Format: ToolFormatTarGzip, URL: "https://example.invalid/cosign.tar.gz", Platform: "linux/amd64", ArchiveDigest: testCosignArchiveDigest, ExecutablePath: "cosign", ExecutableDigest: testCosignExecutableDigest}}
	writeExportFixtureLock(t, root, lock)
	refreshExportFixtureOverlay(t, root)
	writeSnapshotFixtureDocument(t, root, snapshotEnvironment, environment)
	plan, _, err := CaptureCompileFiles(t.Context(), root, snapshotDefinition, snapshotEnvironment, "test (deadbeef)", CompileOptions{Exports: base.Exports})
	if err != nil {
		t.Fatal(err)
	}
	return root, plan
}

func recompileExportFixture(t *testing.T, root string, plan *Plan) *Plan {
	t.Helper()
	writeSnapshotFixtureDocument(t, root, snapshotDefinition, plan.Definition)
	writeSnapshotFixtureDocument(t, root, snapshotEnvironment, plan.Environment)
	result, _, err := CaptureCompileFiles(t.Context(), root, snapshotDefinition, snapshotEnvironment, plan.GeneratorVersion, CompileOptions{Exports: plan.Exports})
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func TestGitHubReleaseExportJobs(t *testing.T) {
	for _, tc := range []struct {
		name                             string
		count                            int
		push, scoped, partitions, native bool
	}{
		{name: "zero"}, {name: "one", count: 1}, {name: "two", count: 2}, {name: "push", count: 1, push: true}, {name: "scoped-push", count: 1, push: true, scoped: true}, {name: "partitions", count: 2, push: true, partitions: true}, {name: "native", count: 1, push: true, native: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, plan := publishingExportFixture(t)
			if tc.count == 0 {
				plan.Exports = nil
				plan.Definition.Exports = nil
			}
			if tc.count == 2 {
				capture := addExportFixturePins(t, root, "second")
				plan.Exports = append(plan.Exports, capture)
				plan.Definition.Exports = append(plan.Definition.Exports, authored.Export{Name: "second", Spec: authored.ExportFileRef{Pin: "second-spec"}})
				refreshExportFixtureOverlay(t, root)
			}
			for i := range plan.Definition.Exports {
				push := tc.push
				plan.Definition.Exports[i].Push = &push
			}
			if tc.scoped {
				plan.Environment.Publication.CredentialRef = ProductionRegistryWriteCredential
			}
			if tc.native {
				plan.Environment.RunsOn = ""
				plan.Environment.GitHubRunners = map[string]string{"linux/amd64": "ubuntu-24.04"}
			}
			plan.Environment.GitHubExecutionPartitions = tc.partitions
			if tc.partitions {
				previous := githubForcePartitionFallback
				githubForcePartitionFallback = true
				t.Cleanup(func() { githubForcePartitionFallback = previous })
			}
			plan = recompileExportFixture(t, root, plan)
			bundle, err := Render(t.Context(), plan, EngineGitHub)
			if err != nil {
				t.Fatal(err)
			}
			second, err := Render(t.Context(), plan, EngineGitHub)
			if err != nil {
				t.Fatal(err)
			}
			if !maps.EqualFunc(bundle.Files, second.Files, bytes.Equal) {
				t.Fatal("regeneration changed bytes")
			}
			if err := ValidateGitHubBundle(t.Context(), plan, bundle); err != nil {
				t.Fatal(err)
			}
			if outputRoot := os.Getenv("NVKR_EXPORT_FIXTURES"); outputRoot != "" {
				for name, raw := range bundle.Files {
					target := filepath.Join(outputRoot, tc.name, name)
					if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(target, raw, 0600); err != nil {
						t.Fatal(err)
					}
				}
			}
			workflow := bundle.Files[bundle.WorkflowPath]
			if tc.partitions {
				workers := 0
				for name, raw := range bundle.Files {
					if name == bundle.WorkflowPath || !strings.HasPrefix(name, ".github/workflows/") {
						continue
					}
					workers++
					var document yamlv3.Node
					if err := yamlv3.Unmarshal(raw, &document); err != nil {
						t.Fatal(err)
					}
					jobs := githubYAMLField(document.Content[0], "jobs")
					for _, export := range plan.Exports {
						if githubYAMLField(jobs, githubExportJobID(export.Name)) != nil || githubYAMLField(jobs, githubExportPushJobID(export.Name)) != nil {
							t.Fatal("export moved into partition worker")
						}
					}
				}
				if workers == 0 {
					t.Fatal("fixture did not exercise partition fallback")
				}
			}
			var doc githubWorkflowDocument
			if tc.partitions {
				if err := yaml.Unmarshal(workflow, &doc); err != nil {
					t.Fatal(err)
				}
			} else {
				doc = decodeGitHubWorkflow(t, expandedGitHubWorkflow(t, bundle))
			}
			if tc.count == 0 {
				if len(doc.Jobs[githubFinalizerJobID].Outputs) != 0 || bytes.Contains(workflow, []byte("release-reference")) {
					t.Fatal("export-free finalizer changed")
				}
			}
			if tc.count > 0 {
				finalize, record, handoff, reference := -1, -1, -1, -1
				for i, step := range doc.Jobs[githubFinalizerJobID].Steps {
					switch step.Name {
					case "Finalize Run and check completeness":
						finalize = i
					case "Upload final Run record":
						record = i
					case "Upload complete qualification handoff":
						handoff = i
					case "Expose published Release for exports":
						reference = i
					}
				}
				if finalize < 0 || record <= finalize || handoff <= record || reference <= handoff {
					t.Fatal("export reference can prevent a complete Run record or qualification handoff upload")
				}
			}
			for _, export := range plan.Exports {
				job := doc.Jobs[githubExportJobID(export.Name)]
				if len(job.Env) != 0 {
					t.Fatal("export job exposes credentials to all steps")
				}
				if job.Environment != githubReleaseEnvironment || len(job.Needs) != 1 || job.Needs[0] != githubFinalizerJobID {
					t.Fatalf("wrong export job: %+v", job)
				}
				raw, err := canonical.Marshal(job)
				if err != nil {
					t.Fatal(err)
				}
				if bytes.Contains(raw, []byte("NVKR_CI_STORAGE_")) || bytes.Contains(raw, []byte("PIN_SOURCE_TOKEN")) {
					t.Fatal("export receives a storage/source credential")
				}
				wantPackages := "read"
				if tc.scoped {
					wantPackages = ""
				}
				if job.Permissions["packages"] != wantPackages || job.Permissions["id-token"] != "write" || job.Permissions["contents"] != "read" {
					t.Fatal("wrong export permissions")
				}
				wantGuard := "${{ needs.nvkr-lifecycle-run.result == 'success' && github.event_name == 'workflow_dispatch' && github.ref == format('refs/heads/{0}', github.event.repository.default_branch) }}"
				if job.If != wantGuard {
					t.Fatalf("wrong export guard: %s", job.If)
				}
				checkout, upload := false, false
				for _, step := range job.Steps {
					switch step.Name {
					case "Check out workflow source":
						checkout = true
						if step.With["persist-credentials"] != "false" {
							t.Fatal("checkout persists credentials")
						}
					case "Upload signed export":
						upload = true
						if step.ID != githubExportUploadID || step.Uses != plan.Actions["upload-artifact"].Uses() || !reflect.DeepEqual(step.With, map[string]string{
							"name": "nvkr-export-" + export.Name + "-${{ github.run_attempt }}", "path": "nvkr-export/" + export.Name + "/" + export.Name + ".yaml\nnvkr-export/" + export.Name + "/" + export.Name + ".yaml.sigstore.json", "if-no-files-found": "error", "retention-days": "7",
						}) {
							t.Fatal("export upload changed its exact artifact name, paths or retention")
						}
					}
				}
				if !checkout || !upload {
					t.Fatal("missing export checkout or upload")
				}
				inlinePush := tc.push && tc.scoped
				for i, step := range job.Steps {
					if step.Env["NVKR_CREDENTIAL"] != "" && step.Name != "Verify Release and sign export" && step.Name != "Push signed export" {
						t.Fatal("registry credential reached export setup or upload")
					}
					if step.Name == "Verify Release and sign export" {
						want := "${{ secrets.GITHUB_TOKEN }}"
						if tc.scoped {
							want = "${{ secrets.NVKR_REGISTRY_READ }}"
						}
						if step.Env["NVKR_CREDENTIAL"] != want {
							t.Fatal("export verification lost its registry reader")
						}
					}
					if strings.HasPrefix(step.Uses, "./") {
						t.Fatal("private transfer action reached export job")
					}
					if step.Env[githubRepositoryTokenEnv] != "" && (!inlinePush || i != len(job.Steps)-1) {
						t.Fatal("repository token reached non-push step")
					}
					for _, value := range step.Env {
						if strings.Contains(value, "NVKR_REGISTRY_WRITE") && (!inlinePush || i != len(job.Steps)-1) {
							t.Fatal("writer reached non-push step")
						}
					}
					if (strings.Contains(step.Run, "release-export-push")) != (inlinePush && i == len(job.Steps)-1) {
						t.Fatal("push order changed")
					}
				}
				push, exists := doc.Jobs[githubExportPushJobID(export.Name)]
				if exists != (tc.push && !tc.scoped) {
					t.Fatal("wrong separate push job admission")
				}
				if exists {
					if push.Environment != githubReleaseEnvironment || !reflect.DeepEqual(push.Needs, []string{githubExportJobID(export.Name)}) ||
						push.Permissions["packages"] != "write" || push.Permissions["id-token"] != "" || len(push.Env) != 0 {
						t.Fatalf("wrong push authority boundary: %+v", push)
					}
					download := push.Steps[len(push.Steps)-2]
					if download.ID != githubExportDownloadID || download.Uses != plan.Actions["download-artifact"].Uses() || len(download.Env) != 0 ||
						!reflect.DeepEqual(download.With, map[string]string{"artifact-ids": "${{ needs.nvkr-export-" + export.Name + ".outputs.artifact-id }}", "path": "nvkr-export/" + export.Name}) {
						t.Fatal("wrong signed export transfer")
					}
					if !reflect.DeepEqual(job.Outputs, map[string]string{"artifact-id": "${{ steps.upload-release-export.outputs.artifact-id }}"}) {
						t.Fatal("signer does not retain the uploaded artifact ID across push-only retries")
					}
					for i, step := range push.Steps {
						if strings.Contains(step.Run, "release-export-push") != (i == len(push.Steps)-1) {
							t.Fatal("push does not follow download")
						}
						if i != len(push.Steps)-1 && (step.Env["NVKR_CREDENTIAL"] != "" || step.Env[githubRepositoryTokenEnv] != "") {
							t.Fatal("writer escaped push step")
						}
						if step.Name == "Acquire pinned cosign" || strings.Contains(step.Run, "release-export --") {
							t.Fatal("signing reached write job")
						}
					}
					if push.Steps[len(push.Steps)-1].Env["NVKR_CREDENTIAL"] != "${{ secrets.GITHUB_TOKEN }}" {
						t.Fatal("push lost writer")
					}
				}
			}
			// Record every final member, including action templates, without machine paths.
			var golden bytes.Buffer
			for _, path := range sortedFileNames(bundle.Files) {
				if strings.HasPrefix(path, ".github/workflows/") || strings.Contains(path, "/actions/") {
					fmt.Fprintf(&golden, "--- %s\n%s", path, bundle.Files[path])
				}
			}
			path := filepath.Join("testdata", "github-export-"+tc.name+".golden")
			if os.Getenv("UPDATE_GOLDEN") == "1" {
				if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, golden.Bytes(), 0600); err != nil {
					t.Fatal(err)
				}
			}
			expected, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(golden.Bytes(), expected) {
				t.Fatal("export workflow/action golden changed")
			}
		})
	}
}

func TestGitHubReleaseExportValidation(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*yamlv3.Node)
	}{
		{"no environment", func(j *yamlv3.Node) { githubYAMLRemove(j, "environment") }},
		{"development environment", func(j *yamlv3.Node) { githubYAMLSet(j, "environment", githubYAMLString("nvkr-dev-release")) }},
		{"write without push", func(j *yamlv3.Node) {
			githubYAMLSet(githubYAMLField(j, "permissions"), "packages", githubYAMLString("write"))
		}},
		{"other needs", func(j *yamlv3.Node) {
			githubYAMLSet(j, "needs", githubNeedsSequence([]string{"build-runner-ubuntu-24-04"}))
		}},
		{"always upload", func(j *yamlv3.Node) {
			steps := githubYAMLField(j, "steps")
			githubYAMLSet(steps.Content[len(steps.Content)-1], "if", githubYAMLString(githubAlwaysCondition))
		}},
		{"rewritten upload", func(j *yamlv3.Node) {
			steps := githubYAMLField(j, "steps")
			githubYAMLSet(steps.Content[len(steps.Content)-1], "uses", githubYAMLString("./.github/nvkr-run/actions/ci-upload"))
		}},
		{"source token", func(j *yamlv3.Node) {
			githubYAMLSet(j, "env", githubYAMLMap("NVKR_SOURCE_TOKEN", githubYAMLString("${{ secrets.SOURCE }}")))
		}},
		{"storage token", func(j *yamlv3.Node) {
			githubYAMLSet(j, "env", githubYAMLMap("NVKR_CI_STORAGE_TOKEN", githubYAMLString("${{ secrets.STORAGE }}")))
		}},
		{"arbitrary runner", func(j *yamlv3.Node) { githubYAMLSet(j, "runs-on", githubYAMLString("self-hosted")) }},
		{"extra output path", func(j *yamlv3.Node) {
			steps := githubYAMLField(j, "steps")
			githubYAMLSet(githubYAMLField(steps.Content[len(steps.Content)-1], "with"), "path", githubYAMLString("."))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, plan := publishingExportFixture(t)
			no := false
			plan.Definition.Exports[0].Push = &no
			plan = recompileExportFixture(t, root, plan)
			bundle, err := RenderGitHub(t.Context(), plan)
			if err != nil {
				t.Fatal(err)
			}
			var doc yamlv3.Node
			if err := yamlv3.Unmarshal(bundle.Files[bundle.WorkflowPath], &doc); err != nil {
				t.Fatal(err)
			}
			tc.change(githubYAMLField(githubYAMLField(doc.Content[0], "jobs"), "nvkr-export-install"))
			bundle.Files[bundle.WorkflowPath], err = encodeGitHubYAML(&doc)
			if err != nil {
				t.Fatal(err)
			}
			// Rebind descriptive integrity so semantic admission sees the tamper.
			bundle.WorkflowDigest = pipeline.FileDigest(bundle.Files[bundle.WorkflowPath])
			err = ValidateGitHubBundle(t.Context(), plan, bundle)
			code := e.CodeEngineCapability
			if tc.name == "other needs" {
				code = e.CodeInvalidCatalog
			}
			assertFactoryErrorCode(t, err, code)
		})
	}
}

func TestGitHubReleaseExportRenderAdmission(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*Plan)
		code   e.Code
	}{
		{"admitted", nil, ""},
		{"development", func(p *Plan) { p.Environment.GitHubDevelopment = true }, e.CodeEngineCapability},
		{"GitLab environment", func(p *Plan) { p.Environment.GitLab = &authored.GitLab{} }, e.CodeEngineCapability},
		{"Tekton environment", func(p *Plan) { p.Environment.Tekton = &authored.TektonExecution{} }, e.CodeEngineCapability},
		{"local publication", func(p *Plan) { p.Environment.LocalPublication = &authored.LocalPublication{} }, e.CodeEngineCapability},
		{"missing publication", func(p *Plan) { p.Environment.Publication = nil }, e.CodeEngineCapability},
		{"unsigned", func(p *Plan) { p.Environment.Signing = nil }, e.CodeEngineCapability},
		{"keyed", func(p *Plan) { p.Environment.Signing.Mode = "keyed" }, e.CodeEngineCapability},
		{"issuer", func(p *Plan) { p.Environment.Signing.Issuer = "https://issuer.example.test" }, e.CodeEngineCapability},
		{"missing release reference", func(p *Plan) { target := p.Targets["release"]; target.Ref = ""; p.Targets["release"] = target }, e.CodeEngineCapability},
		{"missing Definition digest", func(p *Plan) { p.DefinitionDigest = "" }, e.CodeEngineCapability},
		{"missing Environment digest", func(p *Plan) { p.EnvironmentDigest = "" }, e.CodeEngineCapability},
		{"unseparated registry credential", func(p *Plan) {
			target := p.Targets["release"]
			target.CredentialRef = "github:CUSTOM_WRITER"
			p.Targets["release"] = target
		}, e.CodeEngineCapability},
		{"dotted job name", func(p *Plan) { p.Exports[0].Name = "install.v1" }, e.CodeEngineCapability},
		{"local schema", func(p *Plan) {
			exp := &p.Exports[0]
			exp.Spec.Data = bytes.ReplaceAll(exp.Spec.Data, []byte("schema: {pin: install-schema}"), []byte("schema: {file: schema.json, sha256: "+exp.Schema.SHA256+"}"))
			exp.Spec.SHA256 = fmt.Sprintf("sha256:%x", sha256.Sum256(exp.Spec.Data))
		}, e.CodeInvalidCatalog},
		{"not per-output publication", func(p *Plan) { p.Environment.Publication.Mode = "" }, e.CodeEngineCapability},
		{"missing output reference", func(p *Plan) { delete(p.Targets, outputPublicationRoute("tools")) }, e.CodeEngineCapability},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, plan := publishingExportFixture(t)
			// Every refusal starts with the same fully admitted production Plan,
			// including an OCI output reference so each publication term matters.
			exp := &plan.Exports[0]
			exp.Spec.Data = bytes.ReplaceAll(exp.Spec.Data, []byte("/digest"), []byte("/ociURL"))
			exp.Spec.SHA256 = fmt.Sprintf("sha256:%x", sha256.Sum256(exp.Spec.Data))
			if err := AdmitHostedReleaseExport(plan, exp.Name); err != nil {
				t.Fatal(err)
			}
			if tc.change != nil {
				tc.change(plan)
			}
			err := AdmitHostedReleaseExport(plan, plan.Exports[0].Name)
			if tc.code == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			assertFactoryErrorCode(t, err, tc.code)
		})
	}
}

func TestReleaseExportGenerationAdmissionBeforeFetch(t *testing.T) {
	for _, tc := range []struct {
		name   string
		engine string
		change func(*Plan)
	}{
		{"GitLab engine", EngineGitLab, nil}, {"Tekton engine", EngineTekton, nil},
		{"GitLab build-only", EngineGitLab, func(p *Plan) { p.Environment.Publication = nil; p.Environment.Signing = nil }},
		{"Tekton build-only", EngineTekton, func(p *Plan) { p.Environment.Publication = nil; p.Environment.Signing = nil }},
		{"GitLab environment", EngineGitHub, func(p *Plan) { p.Environment.GitLab = &authored.GitLab{} }},
		{"Tekton environment", EngineGitHub, func(p *Plan) { p.Environment.Tekton = &authored.TektonExecution{} }},
		{"keyed", EngineGitHub, func(p *Plan) { p.Environment.Signing.Mode = "keyed" }},
		{"unsigned", EngineGitHub, func(p *Plan) { p.Environment.Signing = nil }},
		{"issuer", EngineGitHub, func(p *Plan) { p.Environment.Signing.Issuer = "https://issuer.example.test" }},
		{"local publication", EngineGitHub, func(p *Plan) { p.Environment.LocalPublication = &authored.LocalPublication{} }},
		{"credential", EngineGitHub, func(p *Plan) { p.Environment.Publication.CredentialRef = "github:CUSTOM_WRITER" }},
		{"dotted job name", EngineGitHub, func(p *Plan) { p.Definition.Exports[0].Name = "install.v1" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, plan := publishingExportFixture(t)
			if tc.change != nil {
				tc.change(plan)
			}
			if plan.Environment.Publication == nil {
				// Recompile build-only fixtures so push defaults and identity match
				// before GitLab validates the Plan ahead of root admission.
				plan = recompileExportFixture(t, root, plan)
			}
			// A missing destination ensures that capability refusal precedes any
			// check-mode filesystem lookup as well as write-mode output.
			for _, check := range []bool{false, true} {
				_, err := Generate(t.Context(), plan, tc.engine, filepath.Join(root, "missing"), check)
				assertFactoryErrorCode(t, err, e.CodeEngineCapability)
			}
			if tc.engine != EngineGitHub {
				return
			} // engine-only refusal belongs to the generator
			loads := 0
			compiled, err := compileDocumentsForExports(t.Context(), snapshotDefinition, plan.Definition, snapshotEnvironment, plan.Environment, plan.GeneratorVersion, CompileOptions{FetchExports: true},
				func(context.Context, authored.Catalog) (*catalog.Stack, error) {
					loads++
					return nil, e.New(e.CodeFetchFailed, "must not load catalog or fetch export")
				}, nil)
			assertFactoryErrorCode(t, err, e.CodeEngineCapability)
			if compiled != nil || loads != 0 {
				t.Fatal("refused export compilation reached catalog or export I/O")
			}
		})
	}
}

func TestGitHubReleaseExportCaptureWithoutHostedJobs(t *testing.T) {
	for _, development := range []bool{false, true} {
		t.Run(fmt.Sprintf("development=%t", development), func(t *testing.T) {
			root, base, _ := exportFactoryFixture(t)
			base.GeneratorVersion = "test (deadbeef)"
			base.Environment.GitHubDevelopment = development
			plan := recompileExportFixture(t, root, base)
			// Both capture and ordinary offline compilation retain the same bytes.
			replayed, err := CompileAuthoredFiles(t.Context(), root, snapshotDefinition, snapshotEnvironment, plan.GeneratorVersion, CompileOptions{Exports: plan.Exports})
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(replayed.Exports, base.Exports) || replayed.Exports[0].Push {
				t.Fatal("compilation changed captures or enabled push")
			}
			bundle, err := Render(t.Context(), replayed, EngineGitHub)
			if err != nil {
				t.Fatal(err)
			}
			if err := ValidateGitHubBundle(t.Context(), replayed, bundle); err != nil {
				t.Fatal(err)
			}
			doc := decodeGitHubWorkflow(t, expandedGitHubWorkflow(t, bundle))
			if _, exists := doc.Jobs[githubExportJobID("install")]; exists || len(doc.Jobs[githubFinalizerJobID].Outputs) != 0 || bytes.Contains(bundle.Files[bundle.WorkflowPath], []byte("release-reference")) {
				t.Fatal("non-production publication emitted hosted export work")
			}
			// Calling the actual hosted-job emitter must still refuse this Plan.
			assertFactoryErrorCode(t, AdmitHostedReleaseExport(replayed, "install"), e.CodeEngineCapability)
			job, err := githubExportJob(replayed, replayed.Exports[0], testActionRefs(t, replayed))
			assertFactoryErrorCode(t, err, e.CodeEngineCapability)
			if !reflect.DeepEqual(job, githubJob{}) {
				t.Fatal("refused hosted job returned partial output")
			}
			// Capturing exports does not add an export generation capability to
			// other adapters, even when this GitHub bundle is build-only.
			other, err := Render(t.Context(), replayed, EngineGitLab)
			assertFactoryErrorCode(t, err, e.CodeEngineCapability)
			if other != nil {
				t.Fatal("unsupported adapter emitted an export bundle")
			}
		})
	}
}

func TestGitHubReleaseExportRuntimeInputs(t *testing.T) {
	for _, mode := range []string{"runtime plan", "single source", "multiple sources"} {
		t.Run(mode, func(t *testing.T) {
			root, plan := publishingExportFixture(t)
			plan.Environment.GitHubBundle, plan.Environment.GitHubRuntimePlan = "runtime-export", true
			source := authored.GitHubRuntimeSource{Repository: "https://github.com/containerd/containerd", Ref: "refs/heads/main"}
			switch mode {
			case "single source":
				plan.Environment.GitHubRuntimeSource = &source
			case "multiple sources":
				plan.Environment.GitHubRuntimeSources = []authored.GitHubRuntimeSource{source}
			}
			if mode == "single source" {
				writeSnapshotFixtureDocument(t, root, snapshotEnvironment, plan.Environment)
				var err error
				plan, err = CompileAuthoredFiles(t.Context(), root, snapshotDefinition, snapshotEnvironment, plan.GeneratorVersion, CompileOptions{Exports: plan.Exports})
				if err != nil {
					t.Fatal(err)
				}
			} else {
				plan = recompileExportFixture(t, root, plan)
			}
			bundle, err := Render(t.Context(), plan, EngineGitHub)
			if err != nil {
				t.Fatal(err)
			}
			doc := decodeGitHubWorkflow(t, expandedGitHubWorkflow(t, bundle))
			job := doc.Jobs[githubExportJobID("install")]
			download, install, acquire, sign := -1, -1, -1, -1
			for i, step := range job.Steps {
				switch step.Name {
				case "Download NVKR runtime inputs":
					download = i
					if step.Uses != plan.Actions["download-artifact"].Uses() || !reflect.DeepEqual(step.With, map[string]string{"name": "nvkr-runtime-inputs", "path": ".nvkr/runtime-inputs"}) || len(step.Env) != 0 {
						t.Fatal("export does not restore the same-Run frozen inputs")
					}
				case "Install NVKR runtime inputs":
					install = i
					if step.Run != "./nvkr-exec factory github install-stage-runtime-inputs --plan "+shellQuote(bundle.PlanPath) || len(step.Env) != 0 {
						t.Fatal("export does not use stage input admission")
					}
				case "Acquire pinned cosign":
					acquire = i
				case "Verify Release and sign export":
					sign = i
				}
			}
			if download < 0 || install != download+1 || acquire != install+1 || sign != acquire+1 {
				t.Fatal("export uses the Plan before installing frozen inputs")
			}
			push := doc.Jobs[githubExportPushJobID("install")]
			if len(push.Steps) < 4 || push.Steps[len(push.Steps)-4].Name != "Download NVKR runtime inputs" ||
				push.Steps[len(push.Steps)-3].Name != "Install NVKR runtime inputs" ||
				push.Steps[len(push.Steps)-2].ID != githubExportDownloadID {
				t.Fatal("push does not install the frozen Plan before consuming the signed export")
			}
			// The semantic validator must detect missing or bypassed installation.
			for _, missing := range []bool{false, true} {
				changed := *bundle
				changed.Files = maps.Clone(bundle.Files)
				var document yamlv3.Node
				if err := yamlv3.Unmarshal(changed.Files[changed.WorkflowPath], &document); err != nil {
					t.Fatal(err)
				}
				steps := githubYAMLField(githubYAMLField(githubYAMLField(document.Content[0], "jobs"), githubExportJobID("install")), "steps")
				if missing {
					steps.Content = append(steps.Content[:install:install], steps.Content[install+1:]...)
				} else {
					githubYAMLSet(steps.Content[install], "run", githubYAMLString(":"))
				}
				changed.Files[changed.WorkflowPath], err = encodeGitHubYAML(&document)
				if err != nil {
					t.Fatal(err)
				}
				changed.WorkflowDigest = pipeline.FileDigest(changed.Files[changed.WorkflowPath])
				assertFactoryErrorCode(t, ValidateGitHubBundle(t.Context(), plan, &changed), e.CodeEngineCapability)
			}
		})
	}
}

func TestGitHubReleaseExportNeedsCollision(t *testing.T) {
	for _, reverse := range []bool{false, true} {
		t.Run(fmt.Sprintf("reverse=%t", reverse), func(t *testing.T) {
			_, plan := publishingExportFixture(t)
			other := plan.Exports[0]
			other.Name = "push-" + other.Name
			plan.Exports = append(plan.Exports, other)
			if reverse {
				plan.Exports[0], plan.Exports[1] = plan.Exports[1], plan.Exports[0]
			}
			projection, err := githubNeedsForPlan(t.Context(), plan)
			assertFactoryErrorCode(t, err, e.CodeEngineCapability)
			if projection != nil {
				t.Fatal("colliding export and push jobs returned a dependency projection")
			}
		})
	}
}

func TestGitHubReleaseExportPushPrivatePinSetCredentials(t *testing.T) {
	_, plan := publishingExportFixture(t)
	const source = "https://github.com/example/private-pins"
	plan.CatalogSnapshot.Sources["private-pins"] = catalog.Source{Repo: source, PinSet: &catalog.PinSet{}}
	plan.Environment.SourceAccess = map[string]authored.SourceAccess{source: {Mirror: source, CredentialRef: "github:PRIVATE_PINS_READ"}}
	job, err := githubExportPushJob(plan, plan.Exports[0], testActionRefs(t, plan))
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range job.Steps {
		if step.Name != "Push signed export" {
			for key := range step.Env {
				if strings.HasPrefix(key, "NVKR_PIN_SOURCE_TOKEN_") || strings.HasPrefix(key, "GIT_CONFIG_") {
					t.Fatal("catalog credential escaped the push step")
				}
			}
			continue
		}
		if step.Env["NVKR_PIN_SOURCE_TOKEN_0"] != "${{ secrets.PRIVATE_PINS_READ }}" {
			t.Fatal("push cannot revalidate its private pin set")
		}
		for _, token := range []string{"", "synthetic-private-source-token"} {
			t.Run(fmt.Sprintf("empty=%t", token == ""), func(t *testing.T) {
				root := t.TempDir()
				// Exercise the generated shell and Git's actual scoped credential
				// helper at the command boundary, without contacting a private server.
				writeSnapshotFixtureFile(t, root, "nvkr-exec", []byte("#!/bin/sh\nset -eu\ntest \"$1 $2 $3\" = 'factory github release-export-push'\nprintf 'url="+source+"\\n\\n' | git credential fill\n"))
				if err := os.Chmod(filepath.Join(root, "nvkr-exec"), 0700); err != nil {
					t.Fatal(err)
				}
				cmd := exec.CommandContext(t.Context(), "sh", "-c", step.Run)
				cmd.Dir = root
				for _, entry := range os.Environ() {
					if !strings.HasPrefix(entry, "GIT_") && !strings.HasPrefix(entry, "NVKR_") {
						cmd.Env = append(cmd.Env, entry)
					}
				}
				for key, value := range step.Env {
					if strings.Contains(value, "${{") {
						value = "synthetic-unused"
					}
					if key == "NVKR_PIN_SOURCE_TOKEN_0" {
						value = token
					}
					cmd.Env = append(cmd.Env, key+"="+value)
				}
				raw, err := cmd.CombinedOutput()
				if token == "" {
					if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 20 || !bytes.Contains(raw, []byte("NVKR-E-FETCH-FAILED")) || bytes.Contains(raw, []byte("password=")) {
						t.Fatalf("empty credential reached push: %v: %s", err, raw)
					}
				} else if err != nil || !bytes.Contains(raw, []byte("password="+token)) {
					t.Fatalf("private pin-set credential did not reach Git: %v: %s", err, raw)
				}
			})
		}
	}
}

func TestGitHubReleaseExportAnonymousPush(t *testing.T) {
	root, plan := publishingExportFixture(t)
	plan.Environment.Publication.RepositoryPrefix = "registry.example.test/product"
	plan.Environment.Publication.CredentialRef = ""
	plan.Environment.Publication.Anonymous = true
	plan = recompileExportFixture(t, root, plan)
	bundle, err := Render(t.Context(), plan, EngineGitHub)
	if err != nil {
		t.Fatal(err)
	}
	if err := ValidateGitHubBundle(t.Context(), plan, bundle); err != nil {
		t.Fatal(err)
	}
	job := decodeGitHubWorkflow(t, expandedGitHubWorkflow(t, bundle)).Jobs[githubExportJobID("install")]
	if job.Permissions["packages"] != "" {
		t.Fatal("anonymous export receives unnecessary package permission")
	}
	for _, step := range job.Steps {
		if step.Env["NVKR_CREDENTIAL"] != "" {
			t.Fatal("anonymous export receives a registry credential")
		}
	}
}

func TestGitHubReleaseExportInstallsFrozenSourcePlan(t *testing.T) {
	root, baseline := publishingExportFixture(t)
	baseline.Environment.GitHubBundle, baseline.Environment.GitHubRuntimePlan = "frozen-export", true
	const source = "https://github.com/containerd/containerd"
	baseline.Environment.GitHubRuntimeSources = []authored.GitHubRuntimeSource{{Repository: source, Ref: "refs/heads/main"}}
	baseline = recompileExportFixture(t, root, baseline)
	writeGitHubRuntimeBaseline(t, root, baseline)
	exportRoot := copyGitHubRuntimeRoot(t, root)

	// Resolve an actual Git commit through the normal dispatch-freeze entry point.
	// This repository is a disposable upstream fixture, outside the worktree.
	repository := t.TempDir()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "url."+repository+".insteadOf")
	t.Setenv("GIT_CONFIG_VALUE_0", source)
	for _, args := range [][]string{
		{"init", "--template=", "-q", "-b", "main"},
		{"-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "-c", "commit.gpgsign=false", "commit", "--allow-empty", "-qm", "dispatch source"},
	} {
		if raw, err := exec.CommandContext(t.Context(), "git", append([]string{"-C", repository}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("upstream fixture: %v: %s", err, raw)
		}
	}
	frozen, err := FreezeRuntimeSources(t.Context(), root, snapshotDefinition, snapshotEnvironment, baseline.GeneratorVersion)
	if err != nil {
		t.Fatal(err)
	}
	before, err := baseline.Digest()
	if err != nil {
		t.Fatal(err)
	}
	want, err := frozen.Digest()
	if err != nil || want == before || frozen.RuntimeInputs == nil {
		t.Fatalf("dispatch did not freeze a different Plan: %v", err)
	}
	// The dispatch bootstrap installs its generated candidate before exporting
	// the same-Run carrier, as lifecycle.GenerateRuntimeFiles does.
	if err := PrepareGitHubRuntimeBundle(t.Context(), frozen, root, false); err != nil {
		t.Fatal(err)
	}
	if err := StageGitHubRuntimeInputs(t.Context(), frozen, root); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"plan.json", "manifest.json"} {
		raw, err := os.ReadFile(filepath.Join(root, githubRuntimeExportDirectory, name))
		if err != nil {
			t.Fatal(err)
		}
		writeSnapshotFixtureFile(t, exportRoot, githubRuntimeInputDirectory+"/"+name, raw)
	}
	// This is the owner invoked by the generated export job before run-node and
	// release-export. It must install the publisher's Plan, including its snapshot.
	if err := InstallGitHubStageRuntimeInputs(t.Context(), baseline, exportRoot); err != nil {
		t.Fatal(err)
	}
	installed, err := LoadPlanContext(t.Context(), filepath.Join(exportRoot, githubLayoutFor(baseline).planPath))
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyPlanDigest(installed, want); err != nil {
		t.Fatal(err)
	}
	if err := admitGitHubPlan(t.Context(), installed); err != nil {
		t.Fatal("frozen export Plan must pass execution admission", err)
	}
}

func TestGitHubReleaseExportPushValidation(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*yamlv3.Node)
	}{
		{"writer on sign", func(j *yamlv3.Node) {
			steps := githubYAMLField(j, "steps")
			githubYAMLSet(steps.Content[len(steps.Content)-3], "env", githubInterfaceClone(githubYAMLField(steps.Content[len(steps.Content)-1], "env")))
		}},
		{"push before upload", func(j *yamlv3.Node) {
			steps := githubYAMLField(j, "steps")
			last := len(steps.Content) - 1
			steps.Content[last], steps.Content[last-1] = steps.Content[last-1], steps.Content[last]
		}},
		{"push always", func(j *yamlv3.Node) {
			steps := githubYAMLField(j, "steps")
			githubYAMLSet(steps.Content[len(steps.Content)-1], "if", githubYAMLString(githubAlwaysCondition))
		}},
		{"scoped packages write", func(j *yamlv3.Node) {
			githubYAMLSet(githubYAMLField(j, "permissions"), "packages", githubYAMLString("write"))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, plan := publishingExportFixture(t)
			plan.Environment.Publication.CredentialRef = ProductionRegistryWriteCredential
			plan = recompileExportFixture(t, root, plan)
			bundle, err := RenderGitHub(t.Context(), plan)
			if err != nil {
				t.Fatal(err)
			}
			var doc yamlv3.Node
			if err := yamlv3.Unmarshal(bundle.Files[bundle.WorkflowPath], &doc); err != nil {
				t.Fatal(err)
			}
			tc.change(githubYAMLField(githubYAMLField(doc.Content[0], "jobs"), "nvkr-export-install"))
			bundle.Files[bundle.WorkflowPath], err = encodeGitHubYAML(&doc)
			if err != nil {
				t.Fatal(err)
			}
			// Rebind descriptive integrity so semantic admission sees the tamper.
			bundle.WorkflowDigest = pipeline.FileDigest(bundle.Files[bundle.WorkflowPath])
			assertFactoryErrorCode(t, ValidateGitHubBundle(t.Context(), plan, bundle), e.CodeEngineCapability)
		})
	}
}

func TestGitHubReleaseExportReference(t *testing.T) {
	for _, mode := range []string{"exact", "unbound digest", "no exports"} {
		t.Run(mode, func(t *testing.T) {
			root, plan := publishingExportFixture(t)
			t.Chdir(root)
			reference := "ghcr.io/example/project/releases@sha256:" + strings.Repeat("a", 64)
			if mode == "unbound digest" {
				reference = "ghcr.io/example/project/releases:mutable"
			}
			for _, artifact := range plan.Graph.Artifacts {
				if artifact.ID == "publication/release" {
					writeSnapshotFixtureFile(t, root, artifact.Path, []byte(reference+"\n"))
				}
			}
			if mode == "no exports" {
				plan.Exports = nil
				plan.Definition.Exports = nil
			}
			if err := os.WriteFile("github-output", nil, 0600); err != nil {
				t.Fatal(err)
			}
			err := WriteGitHubReleaseExportReference(t.Context(), plan, "github-output")
			switch mode {
			case "exact":
				if err != nil {
					t.Fatal(err)
				}
			case "no exports":
				assertFactoryErrorCode(t, err, e.CodeEngineCapability)
			default:
				assertFactoryErrorCode(t, err, e.CodeUnpinnedSource)
			}
			raw, readErr := os.ReadFile("github-output")
			if readErr != nil {
				t.Fatal(readErr)
			}
			if mode == "exact" {
				if string(raw) != "reference="+reference+"\n" {
					t.Fatalf("output=%q", raw)
				}
			} else if len(raw) != 0 {
				t.Fatal("refused reference wrote output")
			}
		})
	}
}

func TestGitHubReleaseExportFinalizerValidation(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*yamlv3.Node)
	}{
		{"missing output", func(j *yamlv3.Node) { githubYAMLRemove(j, "outputs") }},
		{"extra output", func(j *yamlv3.Node) {
			githubYAMLSet(githubYAMLField(j, "outputs"), "other", githubYAMLString("untrusted"))
		}},
		{"reference always", func(j *yamlv3.Node) {
			for _, step := range githubYAMLField(j, "steps").Content {
				if githubYAMLValue(step, "id") == "release-reference" {
					githubYAMLSet(step, "if", githubYAMLString(githubAlwaysCondition))
				}
			}
		}},
		{"reference before finalize", func(j *yamlv3.Node) {
			steps := githubYAMLField(j, "steps")
			finalize, reference := -1, -1
			for i, step := range steps.Content {
				switch githubYAMLValue(step, "id") {
				case "finalize-catalog":
					finalize = i
				case "release-reference":
					reference = i
				}
			}
			steps.Content[finalize], steps.Content[reference] = steps.Content[reference], steps.Content[finalize]
		}},
		{"reference before handoff", func(j *yamlv3.Node) {
			steps := githubYAMLField(j, "steps")
			for i, step := range steps.Content {
				if githubYAMLValue(step, "id") == "release-reference" {
					steps.Content[i-1], steps.Content[i] = steps.Content[i], steps.Content[i-1]
					break
				}
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, plan := publishingExportFixture(t)
			bundle, err := RenderGitHub(t.Context(), plan)
			if err != nil {
				t.Fatal(err)
			}
			var doc yamlv3.Node
			if err := yamlv3.Unmarshal(bundle.Files[bundle.WorkflowPath], &doc); err != nil {
				t.Fatal(err)
			}
			tc.change(githubYAMLField(githubYAMLField(doc.Content[0], "jobs"), githubFinalizerJobID))
			bundle.Files[bundle.WorkflowPath], err = encodeGitHubYAML(&doc)
			if err != nil {
				t.Fatal(err)
			}
			// Rebind descriptive integrity so semantic admission sees the tamper.
			bundle.WorkflowDigest = pipeline.FileDigest(bundle.Files[bundle.WorkflowPath])
			assertFactoryErrorCode(t, ValidateGitHubBundle(t.Context(), plan, bundle), e.CodeEngineCapability)
		})
	}
}

func TestGitHubReleaseExportCapturedBytesBeforeDecoding(t *testing.T) {
	for _, file := range []string{"spec", "schema"} {
		t.Run(file, func(t *testing.T) {
			_, plan := publishingExportFixture(t)
			if file == "spec" {
				plan.Exports[0].Spec.Data = []byte("malformed: [")
			} else {
				plan.Exports[0].Schema.Data = []byte("malformed")
			}
			bundle, err := Render(t.Context(), plan, EngineGitHub)
			assertFactoryErrorCode(t, err, e.CodePipelineDrift)
			if bundle != nil {
				t.Fatal("changed captures produced a bundle")
			}
		})
	}
}

// Rebind transport integrity so these mutations exercise semantic admission.
func TestGitHubReleaseExportPlatformPushValidation(t *testing.T) {
	for _, tc := range []struct {
		name, job string
		change    func(*yamlv3.Node)
		code      e.Code
	}{
		{name: "write token on signer", change: func(j *yamlv3.Node) {
			githubYAMLSet(githubYAMLField(j, "permissions"), "packages", githubYAMLString("write"))
		}},
		{name: "writer secret on signer", change: func(j *yamlv3.Node) {
			for _, step := range githubYAMLField(j, "steps").Content {
				if githubYAMLValue(step, "name") == "Verify Release and sign export" {
					githubYAMLSet(githubYAMLField(step, "env"), "NVKR_CREDENTIAL", githubYAMLString("${{ secrets.NVKR_REGISTRY_WRITE }}"))
				}
			}
		}},
		{name: "push OIDC", job: "push", change: func(j *yamlv3.Node) {
			githubYAMLSet(githubYAMLField(j, "permissions"), "id-token", githubYAMLString("write"))
		}},
		{name: "push always", job: "push", change: func(j *yamlv3.Node) { githubYAMLSet(j, "if", githubYAMLString(githubAlwaysCondition)) }},
		{name: "download wrong attempt", job: "push", change: func(j *yamlv3.Node) {
			steps := githubYAMLField(j, "steps")
			githubYAMLSet(githubYAMLField(steps.Content[len(steps.Content)-2], "with"), "name", githubYAMLString("nvkr-export-install-1"))
		}},
		{name: "download uses push attempt", job: "push", change: func(j *yamlv3.Node) {
			steps := githubYAMLField(j, "steps")
			with := githubYAMLField(steps.Content[len(steps.Content)-2], "with")
			githubYAMLRemove(with, "artifact-ids")
			githubYAMLSet(with, "name", githubYAMLString("nvkr-export-install-${{ github.run_attempt }}"))
		}},
		{name: "signer substitutes artifact output", change: func(j *yamlv3.Node) {
			githubYAMLSet(j, "outputs", githubYAMLMap("artifact-id", githubYAMLString("123")))
		}},
		{name: "signer omits artifact output", change: func(j *yamlv3.Node) { githubYAMLRemove(j, "outputs") }},
		{name: "download wrong path", job: "push", change: func(j *yamlv3.Node) {
			steps := githubYAMLField(j, "steps")
			githubYAMLSet(githubYAMLField(steps.Content[len(steps.Content)-2], "with"), "path", githubYAMLString("."))
		}},
		{name: "push before download", job: "push", change: func(j *yamlv3.Node) {
			steps := githubYAMLField(j, "steps")
			last := len(steps.Content) - 1
			steps.Content[last], steps.Content[last-1] = steps.Content[last-1], steps.Content[last]
		}},
		{name: "push bypasses signer", job: "push", code: e.CodeInvalidCatalog, change: func(j *yamlv3.Node) {
			githubYAMLSet(j, "needs", githubNeedsSequence([]string{githubFinalizerJobID}))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, plan := publishingExportFixture(t)
			bundle, err := RenderGitHub(t.Context(), plan)
			if err != nil {
				t.Fatal(err)
			}
			var doc yamlv3.Node
			if err := yamlv3.Unmarshal(bundle.Files[bundle.WorkflowPath], &doc); err != nil {
				t.Fatal(err)
			}
			id := githubExportJobID("install")
			if tc.job == "push" {
				id = githubExportPushJobID("install")
			}
			tc.change(githubYAMLField(githubYAMLField(doc.Content[0], "jobs"), id))
			bundle.Files[bundle.WorkflowPath], err = encodeGitHubYAML(&doc)
			if err != nil {
				t.Fatal(err)
			}
			bundle.WorkflowDigest = pipeline.FileDigest(bundle.Files[bundle.WorkflowPath])
			code := tc.code
			if code == "" {
				code = e.CodeEngineCapability
			}
			assertFactoryErrorCode(t, ValidateGitHubBundle(t.Context(), plan, bundle), code)
		})
	}
}

func TestGitHubReleaseExportDevelopmentPublicationCaptured(t *testing.T) {
	for _, explicitFalse := range []bool{false, true} {
		t.Run(fmt.Sprintf("explicit-false=%t", explicitFalse), func(t *testing.T) {
			root, plan := publishingExportFixture(t)
			env := &plan.Environment
			env.GitHubDevelopment = true
			env.Publication.RepositoryPrefix = "ghcr.io/example/nvkr/development"
			env.Publication.CredentialRef = development.WriteCredentialRef
			env.Publication.Anonymous = false
			namespace, err := development.ParseNamespace(env.Publication.RepositoryPrefix)
			if err != nil {
				t.Fatal(err)
			}
			env.Signing.Identity = namespace.Identity()
			if explicitFalse {
				no := false
				plan.Definition.Exports[0].Push = &no
			}
			plan = recompileExportFixture(t, root, plan)
			bundle, err := Render(t.Context(), plan, EngineGitHub)
			if err != nil {
				t.Fatal(err)
			}
			if err := ValidateGitHubBundle(t.Context(), plan, bundle); err != nil {
				t.Fatal(err)
			}
			doc := decodeGitHubWorkflow(t, expandedGitHubWorkflow(t, bundle))
			if len(plan.Exports) != 1 || plan.Exports[0].Push || len(doc.Jobs[githubFinalizerJobID].Outputs) != 0 {
				t.Fatal("development lost captures or enabled export push")
			}
			if _, exists := doc.Jobs[githubExportJobID("install")]; exists {
				t.Fatal("development emitted export signing")
			}
			assertFactoryErrorCode(t, AdmitHostedReleaseExport(plan, "install"), e.CodeEngineCapability)
		})
	}
}

func TestReleaseExportCheckRejectsCommittedProviderBundle(t *testing.T) {
	for _, engine := range []string{EngineGitLab, EngineTekton} {
		t.Run(engine, func(t *testing.T) {
			root, plan := publishingExportFixture(t)
			plan.Environment.RunsOn = ""
			if engine == EngineGitLab {
				_, native := gitlabFixture(t, 1)
				plan.Environment.GitLab = native.Environment.GitLab
				plan.Environment.Publication, plan.Environment.Signing = nil, nil
				plan.Definition.CosignTool = ""
			} else {
				native := tektonTestPlan(t)
				plan.Environment.Tekton = native.Environment.Tekton
				plan.Environment.Signing = native.Environment.Signing
				plan.Environment.Publication.Anonymous = true
				plan.Environment.Publication.CredentialRef = ""
				plan.Environment.Runtime.Runtime = "docker"
			}
			plan = recompileExportFixture(t, root, plan)
			if err := plan.Validate(); err != nil {
				t.Fatal(err)
			}
			// Model a committed bundle accepted by the old check path. The native
			// renderers omit exports; only the generation boundary admits them.
			var bundle *GeneratedBundle
			var err error
			if engine == EngineGitLab {
				bundle, err = RenderGitLab(t.Context(), plan)
			} else {
				bundle, err = renderTekton(t.Context(), plan)
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := WriteGeneratedBundle(t.Context(), root, bundle); err != nil {
				t.Fatal(err)
			}
			before := generatedMembersForExportTest(t, root, bundle)
			_, err = Generate(t.Context(), plan, engine, root, true)
			assertFactoryErrorCode(t, err, e.CodeEngineCapability)
			if !maps.EqualFunc(before, generatedMembersForExportTest(t, root, bundle), bytes.Equal) {
				t.Fatal("refused check changed committed provider bundle")
			}
		})
	}
}

func generatedMembersForExportTest(t *testing.T, root string, bundle *GeneratedBundle) map[string][]byte {
	t.Helper()
	result := make(map[string][]byte, len(bundle.Files))
	for path := range bundle.Files {
		raw, err := os.ReadFile(filepath.Join(root, path))
		if err != nil {
			t.Fatal(err)
		}
		result[path] = raw
	}
	return result
}
