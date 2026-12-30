// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
)

func stageGitHubRuntimeInputs(t *testing.T, root string, plan *Plan) *GeneratedBundle {
	t.Helper()
	bundle, err := RenderGitHub(t.Context(), plan)
	if err != nil {
		t.Fatal(err)
	}
	_, manifest, err := ManifestFor(bundle)
	if err != nil {
		t.Fatal(err)
	}
	directory := filepath.Join(root, githubRuntimeInputDirectory)
	if err := os.MkdirAll(directory, 0755); err != nil {
		t.Fatal(err)
	}
	for name, raw := range map[string][]byte{"plan.json": mustCanonical(t, plan), "manifest.json": manifest} {
		if err := os.WriteFile(filepath.Join(directory, name), raw, 0644); err != nil {
			t.Fatal(err)
		}
	}
	return bundle
}

func freshGitHubRuntimePins(t *testing.T, before *Plan) *Plan {
	t.Helper()
	return recompileGitHubStabilityPlan(t, before, func(in *githubStabilityInputs) {
		for name, component := range in.catalog.Components {
			if component.FromSource {
				prior := component.Commit
				component.Commit = nextGitHubStabilityPin(t, component.Commit)
				component.TreeHash = nextGitHubStabilityPin(t, component.TreeHash)
				component.SourceDate++
				for key, value := range component.VersionStamp {
					component.VersionStamp[key] = strings.ReplaceAll(value, prior, component.Commit)
				}
				in.catalog.Components[name] = component
			}
		}
	})
}

type runtimeInputInstaller func(context.Context, *Plan, string) error

func testRuntimeInstallers(t *testing.T, test func(*testing.T, runtimeInputInstaller)) {
	t.Helper()
	for _, installer := range []struct {
		name string
		run  runtimeInputInstaller
	}{{"bootstrap", InstallGitHubRuntimeInputs}, {"stage", InstallGitHubStageRuntimeInputs}} {
		t.Run(installer.name, func(t *testing.T) { test(t, installer.run) })
	}
}

func TestInstallGitHubRuntimeInputsUsesGeneratedFileOwner(t *testing.T) {
	testRuntimeInstallers(t, testInstallGitHubRuntimeInputsUsesGeneratedFileOwner)
}

func TestInstallGitHubRuntimeInputsPreservesPlanValidationCode(t *testing.T) {
	testRuntimeInstallers(t, func(t *testing.T, install runtimeInputInstaller) {
		plan, _, root := runtimeInputsFixture(t)
		stageGitHubRuntimeInputs(t, root, plan)
		fresh := *plan
		fresh.CatalogDigest = "sha256:" + strings.Repeat("f", 64)
		writeGeneratedFixture(t, filepath.Join(root, githubRuntimeInputDirectory, "plan.json"), mustCanonical(t, &fresh))
		before := githubRuntimeTree(t, root)
		assertFactoryErrorCode(t, install(t.Context(), plan, root), e.CodeUnverifiedRef)
		if !reflect.DeepEqual(before, githubRuntimeTree(t, root)) {
			t.Fatal("invalid Plan changed published bytes")
		}
	})
}

func TestInstallGitHubStageInputsComparesSavedWorkflowWithoutBaselineRender(t *testing.T) {
	plan, baseline, root := runtimeInputsFixture(t)
	stageGitHubRuntimeInputs(t, root, freshGitHubRuntimePins(t, plan))
	baseline.Files[baseline.WorkflowPath] = append(baseline.Files[baseline.WorkflowPath], []byte("# different renderer\n")...)
	baseline.WorkflowDigest = pipeline.FileDigest(baseline.Files[baseline.WorkflowPath])
	if err := WriteGeneratedBundle(t.Context(), root, baseline); err != nil {
		t.Fatal(err)
	}
	before := githubRuntimeTree(t, root)
	err := InstallGitHubStageRuntimeInputs(t.Context(), plan, root)
	assertFactoryErrorCode(t, err, e.CodePipelineDrift)
	if !strings.Contains(err.Error(), "cannot change workflow or action "+baseline.WorkflowPath) {
		t.Fatal("stage must compare saved fixed members, not rerender its baseline", err)
	}
	if !reflect.DeepEqual(before, githubRuntimeTree(t, root)) {
		t.Fatal("fixed-member refusal changed published bytes")
	}
}

func TestInstallGitHubStageInputsPreservesLegacyHashChecks(t *testing.T) {
	plan, baseline, original := runtimeInputsFixture(t)
	for _, changed := range []bool{false, true} {
		t.Run(map[bool]string{false: "legacy migration", true: "legacy workflow edit"}[changed], func(t *testing.T) {
			root := copyGitHubRuntimeRoot(t, original)
			stageGitHubRuntimeInputs(t, root, freshGitHubRuntimePins(t, plan))
			writeGeneratedFixture(t, filepath.Join(root, baseline.ManifestPath), legacyManifestFixture(t, baseline))
			if changed {
				raw := append(bytes.Clone(baseline.Files[baseline.WorkflowPath]), []byte("# edited\n")...)
				writeGeneratedFixture(t, filepath.Join(root, baseline.WorkflowPath), raw)
			}
			before := githubRuntimeTree(t, root)
			err := InstallGitHubStageRuntimeInputs(t.Context(), plan, root)
			if !changed {
				if err != nil {
					t.Fatal("stage could not migrate a valid legacy baseline", err)
				}
				return
			}
			assertFactoryErrorCode(t, err, e.CodePipelineDrift)
			if !strings.Contains(err.Error(), "differs from its manifest") || !reflect.DeepEqual(before, githubRuntimeTree(t, root)) {
				t.Fatal("legacy hash refusal changed or admitted edited bytes", err)
			}
		})
	}
}

func TestReadGitHubRuntimeBaselineChecksOwnedScriptContentAddress(t *testing.T) {
	plan, baseline, original := runtimeInputsFixture(t)
	script := []byte("#!/bin/sh\nprintf '%s\\n' baseline\n")
	name, err := namedPlanStorePath("scripts/baseline-only", script, ".sh")
	if err != nil {
		t.Fatal(err)
	}
	// A packed baseline admits the Plan without joining its companion scripts.
	// This isolates baseline content-address admission from tree reconstruction.
	baseline.Files[baseline.PlanPath] = mustCanonical(t, plan)
	writeGeneratedFixture(t, filepath.Join(original, baseline.PlanPath), baseline.Files[baseline.PlanPath])
	baseline.Files[name] = script
	writeGeneratedFixture(t, filepath.Join(original, name), script)
	writeGeneratedFixture(t, filepath.Join(original, baseline.ManifestPath), pathManifestFixture(t, baseline))
	for _, changed := range []bool{false, true} {
		t.Run(map[bool]string{false: "valid address", true: "changed bytes"}[changed], func(t *testing.T) {
			root := copyGitHubRuntimeRoot(t, original)
			if changed {
				writeGeneratedFixture(t, filepath.Join(root, name), append(bytes.Clone(script), []byte("# edited\n")...))
			}
			if _, err := LoadPlanContext(t.Context(), filepath.Join(root, baseline.PlanPath)); err != nil {
				t.Fatal("fixture must reach the baseline content-address check", err)
			}
			before := githubRuntimeTree(t, root)
			_, err := readGitHubRuntimeBaseline(t.Context(), plan, root)
			if changed {
				assertFactoryErrorCode(t, err, e.CodePipelineDrift)
				if !strings.Contains(err.Error(), "runtime baseline member") || !strings.Contains(err.Error(), name) {
					t.Fatal("wrong admission boundary rejected the script", err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(before, githubRuntimeTree(t, root)) {
				t.Fatal("baseline admission changed generated bytes")
			}
		})
	}
}

func testInstallGitHubRuntimeInputsUsesGeneratedFileOwner(t *testing.T, install runtimeInputInstaller) {
	before, baseline, original := runtimeInputsFixture(t)
	for _, refreshed := range []bool{false, true} {
		t.Run(map[bool]string{false: "unchanged", true: "updated source pins"}[refreshed], func(t *testing.T) {
			root := copyGitHubRuntimeRoot(t, original)
			fresh := before
			if refreshed {
				fresh = freshGitHubRuntimePins(t, before)
			}
			bundle := stageGitHubRuntimeInputs(t, root, fresh)
			if refreshed && bundle.PlanDigest == baseline.PlanDigest {
				t.Fatal("fixture did not refresh the Plan")
			}
			staged := githubRuntimeTree(t, filepath.Join(root, githubRuntimeInputDirectory))
			if err := install(t.Context(), before, root); err != nil {
				t.Fatal(err)
			}
			if err := CheckGitHubRuntimeInputs(t.Context(), fresh, root); err != nil {
				t.Fatal(err)
			}
			for name, prior := range baseline.Files {
				step := isPlanStoreRecord(name)
				if name == baseline.PlanPath || step {
					continue
				}
				raw, err := os.ReadFile(filepath.Join(root, name))
				if err != nil || !bytes.Equal(raw, prior) {
					t.Fatalf("runtime install changed static member %s: %v", name, err)
				}
			}
			if !reflect.DeepEqual(staged, githubRuntimeTree(t, filepath.Join(root, githubRuntimeInputDirectory))) {
				t.Fatal("runtime installation moved or changed the authenticated staging files")
			}
		})
	}
}

func TestInstallGitHubRuntimeInputsRejectsIncompleteOrMixedHandoff(t *testing.T) {
	testRuntimeInstallers(t, testInstallGitHubRuntimeInputsRejectsIncompleteOrMixedHandoff)
}

func testInstallGitHubRuntimeInputsRejectsIncompleteOrMixedHandoff(t *testing.T, install runtimeInputInstaller) {
	before, baseline, original := runtimeInputsFixture(t)
	fresh := freshGitHubRuntimePins(t, before)
	stageGitHubRuntimeInputs(t, original, fresh)
	// Old bytes exercise every same-Run binding. Missing/type admission is a
	// common directory reader; corrupt Plan bytes additionally cover decoding.
	for _, test := range []struct{ member, damage string }{
		{"plan.json", "old bytes"}, {"manifest.json", "old bytes"},
		{"plan.json", "corrupt"}, {"manifest.json", "missing"}, {"manifest.json", "symlink"},
	} {
		member, damage := test.member, test.damage
		t.Run(member+"/"+damage, func(t *testing.T) {
			root := copyGitHubRuntimeRoot(t, original)
			filename := filepath.Join(root, githubRuntimeInputDirectory, member)
			switch damage {
			case "missing":
				if err := os.Remove(filename); err != nil {
					t.Fatal(err)
				}
			case "corrupt":
				if err := os.WriteFile(filename, []byte("{}"), 0644); err != nil {
					t.Fatal(err)
				}
			case "symlink":
				target := filepath.Join(t.TempDir(), "member")
				if err := os.Rename(filename, target); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(target, filename); err != nil {
					t.Fatal(err)
				}
			case "old bytes":
				name := baseline.PlanPath
				switch member {
				case "manifest.json":
					name = baseline.ManifestPath
				}
				raw, err := os.ReadFile(filepath.Join(root, name))
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filename, raw, 0644); err != nil {
					t.Fatal(err)
				}
			}
			prior := githubRuntimeTree(t, root)
			assertFactoryErrorCode(t, install(t.Context(), before, root), e.CodePipelineDrift)
			if !reflect.DeepEqual(prior, githubRuntimeTree(t, root)) {
				t.Fatal("rejected handoff changed existing files")
			}
		})
	}
}

func TestInstallGitHubRuntimeInputsRejectsChangedAuthority(t *testing.T) {
	testRuntimeInstallers(t, testInstallGitHubRuntimeInputsRejectsChangedAuthority)
}

func testInstallGitHubRuntimeInputsRejectsChangedAuthority(t *testing.T, install runtimeInputInstaller) {
	before, baseline, original := runtimeInputsFixture(t)
	updated := freshGitHubRuntimePins(t, before)
	stageGitHubRuntimeInputs(t, original, updated)
	for _, kind := range []string{"Environment", "namespace", "input path", "workflow", "authored input", "baseline drift", "extra staged member", "oversized Plan"} {
		t.Run(kind, func(t *testing.T) {
			root := copyGitHubRuntimeRoot(t, original)
			switch kind {
			case "Environment", "namespace", "workflow":
				fresh := recompileGitHubStabilityPlan(t, before, func(in *githubStabilityInputs) {
					switch kind {
					case "Environment":
						in.environment.Publication.RepositoryPrefix = "ghcr.io/example/other-tools"
					case "namespace":
						in.environment.GitHubBundle = "other-runtime"
					case "workflow":
						pin := in.catalog.Actions["upload-artifact"]
						pin.SHA = nextGitHubStabilityPin(t, pin.SHA)
						in.catalog.Actions["upload-artifact"] = pin
					}
				})
				stageGitHubRuntimeInputs(t, root, fresh)
			case "input path":
				fresh := *updated
				fresh.DefinitionPath = "other/definition.yaml"
				stageGitHubRuntimeInputs(t, root, &fresh)
			case "authored input":
				definition := before.Definition.Clone()
				definition.Metadata.Name = "other-project"
				writeRuntimeTrustedInput(t, root, before.DefinitionPath, definition)
			case "baseline drift":
				if err := os.WriteFile(filepath.Join(root, baseline.WorkflowPath), []byte("changed"), 0644); err != nil {
					t.Fatal(err)
				}
			}
			switch kind {
			case "extra staged member":
				if err := os.WriteFile(filepath.Join(root, githubRuntimeInputDirectory, "extra.json"), []byte("{}"), 0644); err != nil {
					t.Fatal(err)
				}
			case "oversized Plan":
				if err := os.Truncate(filepath.Join(root, githubRuntimeInputDirectory, "plan.json"), MaxPlanBytes+1); err != nil {
					t.Fatal(err)
				}
			}
			prior := githubRuntimeTree(t, root)
			assertFactoryErrorCode(t, install(t.Context(), before, root), e.CodePipelineDrift)
			if !reflect.DeepEqual(prior, githubRuntimeTree(t, root)) {
				t.Fatal("rejected authority change modified the checkout")
			}
		})
	}
}

func TestInstallGitHubRuntimeInputsRejectsLinkedStagingDirectory(t *testing.T) {
	testRuntimeInstallers(t, testInstallGitHubRuntimeInputsRejectsLinkedStagingDirectory)
}

func testInstallGitHubRuntimeInputsRejectsLinkedStagingDirectory(t *testing.T, install runtimeInputInstaller) {
	plan, baseline, root := runtimeInputsFixture(t)
	stageGitHubRuntimeInputs(t, root, plan)
	name := filepath.Join(root, githubRuntimeInputDirectory)
	target := filepath.Join(t.TempDir(), "staging")
	if err := os.Rename(name, target); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, name); err != nil {
		t.Fatal(err)
	}
	prior := githubRuntimeTree(t, target)
	assertFactoryErrorCode(t, install(t.Context(), plan, root), e.CodePipelineDrift)
	if err := CheckGeneratedBundle(t.Context(), root, baseline); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(prior, githubRuntimeTree(t, target)) {
		t.Fatal("linked staging target changed")
	}
}

func TestInstallGitHubRuntimeInputsAdmitsBeforeIO(t *testing.T) {
	testRuntimeInstallers(t, testInstallGitHubRuntimeInputsAdmitsBeforeIO)
}

func testInstallGitHubRuntimeInputsAdmitsBeforeIO(t *testing.T, install runtimeInputInstaller) {
	baseline := githubRuntimePlanFixture(t)
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	for _, test := range []struct {
		name   string
		ctx    context.Context
		change func(*Plan)
		code   e.Code
	}{
		{"missing context", nil, func(*Plan) {}, e.CodeUsage},
		{"canceled", canceled, func(*Plan) {}, e.CodeTimeout},
		{"not opted in", t.Context(), func(p *Plan) { p.Environment.GitHubRuntimePlan = false }, e.CodeEngineCapability},
		{"default namespace", t.Context(), func(p *Plan) { p.Environment.GitHubBundle = "" }, e.CodeEngineCapability},
		{"development", t.Context(), func(p *Plan) { p.Environment.GitHubDevelopment = true }, e.CodeEngineCapability},
	} {
		t.Run(test.name, func(t *testing.T) {
			plan, root := *baseline, t.TempDir()
			test.change(&plan)
			assertFactoryErrorCode(t, install(test.ctx, &plan, root), test.code)
			if len(githubRuntimeTree(t, root)) != 0 {
				t.Fatal("runtime installer wrote before capability admission")
			}
		})
	}
}
