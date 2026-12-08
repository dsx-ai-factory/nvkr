// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestPlanStoreMixedLegacyNavigationRetiresOnlyItsOwner(t *testing.T) {
	const script = "printf first\nprintf last"
	scriptPath := testNamedStorePath(t, "scripts/kubelet/build", []byte(script), ".sh")
	oldPlan := recompileGitHubStabilityPlan(t, githubRuntimePlanFixture(t), func(in *githubStabilityInputs) {
		component := in.catalog.Components["kubelet"]
		component.BuildCommand = []string{"sh", "-c", script}
		in.catalog.Components["kubelet"] = component
	})
	old, err := RenderGitHub(t.Context(), oldPlan)
	if err != nil {
		t.Fatal(err)
	}
	jobs, err := githubScriptNavigation(oldPlan, old.Files)
	if err != nil {
		t.Fatal(err)
	}
	// Encode the old command-operand shape explicitly. This descriptive fixture
	// exercises migration through a published manifest, not just the decoder.
	legacyJobs := map[string]any{}
	vendorOnly := false
	for id, job := range jobs {
		operations := []map[string]any{}
		for _, operation := range job.Operations {
			command := []any{"sh", "-c"}
			var vendorCommand []any
			for _, name := range operation.Scripts {
				if name == scriptPath {
					vendorCommand = []any{"sh", "-c", map[string]string{"file": name}}
					vendorOnly = true
				} else {
					command = append(command, map[string]string{"file": name})
				}
			}
			legacyOperation := map[string]any{
				"node": operation.Node, "step": operation.Step, "target": operation.Target,
				"producer": operation.Producer, "record": operation.Record, "command": command,
			}
			if len(vendorCommand) != 0 {
				legacyOperation["vendorCmd"] = vendorCommand
			}
			operations = append(operations, legacyOperation)
		}
		legacyJobs[id] = map[string]any{"workflow": job.Workflow, "operations": operations}
	}
	if !vendorOnly {
		t.Fatal("legacy fixture omitted a vendor-only script operand")
	}
	legacyBytes := mustCanonical(t, map[string]any{"jobs": legacyJobs})
	legacyPath := filepath.ToSlash(filepath.Join(filepath.Dir(old.PlanPath), "script-index.json"))
	legacy := *old
	legacy.Files = maps.Clone(old.Files)
	legacy.Files[legacyPath] = legacyBytes
	root := t.TempDir()
	if err := WriteGeneratedBundle(t.Context(), root, &legacy); err != nil {
		t.Fatal(err)
	}
	neighborPlan := recompileGitHubStabilityPlan(t, oldPlan, func(in *githubStabilityInputs) {
		in.environment.GitHubBundle = "other-project"
	})
	neighbor, err := RenderGitHub(t.Context(), neighborPlan)
	if err != nil {
		t.Fatal(err)
	}
	if err := WriteGeneratedBundle(t.Context(), root, neighbor); err != nil {
		t.Fatal(err)
	}
	if raw, err := os.ReadFile(filepath.Join(root, legacyPath)); err != nil || !bytes.Equal(raw, legacyBytes) {
		t.Fatal("new neighbor retired or changed the live legacy index", err)
	}
	raw, err := ReadPlanStoreIndex(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	var index planStoreIndexDocument
	if err := json.Unmarshal(raw, &index); err != nil {
		t.Fatal(err)
	}
	foundScript := false
	for id, expected := range jobs {
		for _, operation := range expected.Operations {
			foundScript = foundScript || slices.Contains(operation.Scripts, scriptPath)
		}
		found := false
		for _, variant := range index.Jobs[id] {
			for _, workflow := range variant.Workflows {
				if workflow.Bundle == filepath.Base(filepath.Dir(old.PlanPath)) {
					found = true
					if workflow.File != expected.Workflow || !reflect.DeepEqual(variant.Operations, expected.Operations) {
						t.Fatal("legacy migration lost a job or script binding", id)
					}
				}
			}
		}
		if !found {
			t.Fatal("legacy owner disappeared from shared navigation", id)
		}
	}
	if !foundScript {
		t.Fatal("legacy fixture omitted the exact script link")
	}
	if raw, err := os.ReadFile(filepath.Join(root, scriptPath)); err != nil || string(raw) != script {
		t.Fatal("legacy script bytes changed", err)
	}
	if err := WriteGeneratedBundle(t.Context(), root, old); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, legacyPath)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("regenerating the legacy owner did not retire its private index", err)
	}
	for _, bundle := range []*GeneratedBundle{old, neighbor} {
		if err := CheckGeneratedBundle(t.Context(), root, bundle); err != nil {
			t.Fatal(err)
		}
	}
}

func TestPlanStoreLegacyOwnerWithoutSharedRecords(t *testing.T) {
	plans, bundles := sharedPlanStoreFixtures(t)
	legacy := *bundles[0]
	legacyPath := filepath.ToSlash(filepath.Join(filepath.Dir(legacy.PlanPath), "script-index.json"))
	legacy.Files = map[string][]byte{
		legacy.PlanPath:     mustCanonical(t, plans[0]),
		legacy.WorkflowPath: bundles[0].Files[legacy.WorkflowPath],
		legacyPath: mustCanonical(t, map[string]any{"jobs": map[string]any{
			"legacy-fixture": map[string]any{"workflow": legacy.WorkflowPath, "operations": []any{}},
		}}),
	}
	root := t.TempDir()
	for _, bundle := range []*GeneratedBundle{&legacy, bundles[1]} {
		if err := WriteGeneratedBundle(t.Context(), root, bundle); err != nil {
			t.Fatal(err)
		}
		if err := CheckGeneratedBundle(t.Context(), root, bundle); err != nil {
			t.Fatal("generated bundle failed its exact check", err)
		}
	}
	if err := CheckGeneratedBundle(t.Context(), root, bundles[1]); err != nil {
		t.Fatal("generated index rejected its retained legacy owner", err)
	}
	raw, err := ReadPlanStoreIndex(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	var index planStoreIndexDocument
	if err := decodeTreeJSON(raw, &index); err != nil {
		t.Fatal(err)
	}
	variants := index.Jobs["legacy-fixture"]
	if len(variants) != 1 || len(variants[0].Workflows) != 1 ||
		variants[0].Workflows[0].Bundle != filepath.Base(filepath.Dir(legacy.ManifestPath)) {
		t.Fatal("index omitted the legacy owner without shared records")
	}
	if _, err := os.Lstat(filepath.Join(root, PlanStoreIndexPath)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("navigation inspection wrote the retired index", err)
	}
}

func TestPlanStoreRetiresLegacyIndex(t *testing.T) {
	_, bundles := sharedPlanStoreFixtures(t)
	for _, content := range []string{"{}\n", "malformed retired navigation"} {
		t.Run(content, func(t *testing.T) {
			root := t.TempDir()
			if err := WriteGeneratedBundles(t.Context(), root, bundles); err != nil {
				t.Fatal(err)
			}
			filename := filepath.Join(root, PlanStoreIndexPath)
			if _, err := os.Lstat(filename); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("generation emitted the retired index", err)
			}
			before, err := ReadPlanStoreIndex(t.Context(), root)
			if err != nil {
				t.Fatal(err)
			}
			writeGeneratedFixture(t, filename, []byte(content))
			err = CheckGeneratedBundle(t.Context(), root, bundles[0])
			assertFactoryErrorCode(t, err, e.CodePipelineDrift)
			if !strings.Contains(err.Error(), "unreferenced shared Plan members") {
				t.Fatal("retired index did not fail the store inventory check", err)
			}
			if raw, err := os.ReadFile(filename); err != nil || string(raw) != content {
				t.Fatal("drift check changed the retired index", err)
			}
			if err := WriteGeneratedBundle(t.Context(), root, bundles[0]); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Lstat(filename); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("regeneration did not sweep the retired index", err)
			}
			for _, bundle := range bundles {
				if err := CheckGeneratedBundle(t.Context(), root, bundle); err != nil {
					t.Fatal(err)
				}
			}
			after, err := ReadPlanStoreIndex(t.Context(), root)
			if err != nil || !bytes.Equal(before, after) {
				t.Fatal("index retirement changed reconstructed navigation", err)
			}
		})
	}
}

func TestPlanStorePartitionedNavigationVariants(t *testing.T) {
	previous := githubForcePartitionFallback
	githubForcePartitionFallback = true
	t.Cleanup(func() { githubForcePartitionFallback = previous })
	first := recompileGitHubStabilityPlan(t, githubRuntimePlanFixture(t), func(in *githubStabilityInputs) {
		in.environment.GitHubExecutionPartitions = true
	})
	second := recompileGitHubStabilityPlan(t, first, func(in *githubStabilityInputs) {
		in.environment.GitHubBundle = "other-project"
		in.definition.Metadata.Name = "other-selection"
	})
	root := t.TempDir()
	expected := map[string]map[string]githubScriptJob{}
	for _, plan := range []*Plan{first, freshGitHubRuntimePins(t, second)} {
		bundle, err := RenderGitHub(t.Context(), plan)
		if err != nil {
			t.Fatal(err)
		}
		jobs, err := githubScriptNavigation(plan, bundle.Files)
		if err != nil {
			t.Fatal(err)
		}
		worker := false
		for _, job := range jobs {
			if len(bundle.Files[job.Workflow]) == 0 {
				t.Fatal("navigation names a missing workflow", job.Workflow)
			}
			worker = worker || job.Workflow != bundle.WorkflowPath
		}
		if !worker {
			t.Fatal("fixture omitted partition worker routing")
		}
		expected[filepath.Base(filepath.Dir(bundle.ManifestPath))] = jobs
		if err := WriteGeneratedBundle(t.Context(), root, bundle); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := ReadPlanStoreIndex(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	var index planStoreIndexDocument
	if err := json.Unmarshal(raw, &index); err != nil {
		t.Fatal(err)
	}
	shared, divergent := false, false
	seen := map[string]map[string]bool{}
	for id, variants := range index.Jobs {
		shared = shared || len(variants) == 1 && len(variants[0].Workflows) == 2
		divergent = divergent || len(variants) == 2
		for _, variant := range variants {
			if len(variant.Workflows) == 0 {
				t.Fatal("job variant has no owner", id)
			}
			for _, workflow := range variant.Workflows {
				job, ok := expected[workflow.Bundle][id]
				if !ok || job.Workflow != workflow.File || !reflect.DeepEqual(job.Operations, variant.Operations) {
					t.Fatal("partitioned variant lost its exact job or owner binding", id, workflow)
				}
				if seen[workflow.Bundle] == nil {
					seen[workflow.Bundle] = map[string]bool{}
				}
				if seen[workflow.Bundle][id] {
					t.Fatal("partitioned variant repeats an owner", id, workflow)
				}
				seen[workflow.Bundle][id] = true
			}
		}
	}
	if !shared || !divergent {
		t.Fatal("fixture needs shared and divergent partitioned jobs")
	}
	for owner, jobs := range expected {
		if len(seen[owner]) != len(jobs) {
			t.Fatal("partitioned navigation omitted owner jobs", owner)
		}
	}
}

func TestPlanStoreNavigationFailureDoesNotBlockIndependentGeneration(t *testing.T) {
	plans, bundles := sharedPlanStoreFixtures(t)
	root := t.TempDir()
	for _, bundle := range bundles {
		if err := WriteGeneratedBundle(t.Context(), root, bundle); err != nil {
			t.Fatal(err)
		}
	}
	incoming, err := RenderGitHub(t.Context(), recompileGitHubStabilityPlan(t, plans[0], func(in *githubStabilityInputs) { in.environment.Metadata.Description = "own environment update" }))
	if err != nil {
		t.Fatal(err)
	}
	neighbor := bundles[1]
	writeGeneratedFixture(t, filepath.Join(root, neighbor.WorkflowPath), []byte("not: [valid yaml\n"))
	before := githubRuntimeTree(t, root)
	assertFactoryErrorCode(t, CheckGeneratedBundle(t.Context(), root, neighbor), e.CodePipelineDrift)
	if err := CheckGeneratedBundle(t.Context(), root, bundles[0]); err != nil {
		t.Fatal("neighbor workflow damage blocked an independent check", err)
	}
	_, err = ReadPlanStoreIndex(t.Context(), root)
	assertFactoryErrorCode(t, err, e.CodePipelineDrift)
	if !strings.Contains(err.Error(), "reading workflow for script navigation") {
		t.Fatal("corrupt path-owned workflow was not rejected at the YAML boundary", err)
	}
	if !reflect.DeepEqual(before, githubRuntimeTree(t, root)) {
		t.Fatal("refused navigation inspection changed files")
	}
	if _, err := LoadPlanContext(t.Context(), filepath.Join(root, bundles[0].PlanPath)); err != nil {
		t.Fatal("neighbor workflow damage blocked own Plan load", err)
	}
	if err := WriteGeneratedBundle(t.Context(), root, incoming); err != nil {
		t.Fatal("navigation failure blocked independent generation", err)
	}
	if err := CheckGeneratedBundle(t.Context(), root, incoming); err != nil {
		t.Fatal("first independent generation did not publish the update", err)
	}
	after := githubRuntimeTree(t, root)
	for name := range neighbor.Files {
		filename := filepath.Join(root, name)
		if after[filename] != before[filename] {
			t.Fatal("independent generation changed a neighbor member", name)
		}
	}
	manifest := filepath.Join(root, neighbor.ManifestPath)
	if after[manifest] != before[manifest] {
		t.Fatal("independent generation changed the neighbor manifest")
	}
	assertFactoryErrorCode(t, CheckGeneratedBundle(t.Context(), root, neighbor), e.CodePipelineDrift)
	writeGeneratedFixture(t, filepath.Join(root, neighbor.WorkflowPath), neighbor.Files[neighbor.WorkflowPath])
	if err := WriteGeneratedBundle(t.Context(), root, incoming); err != nil {
		t.Fatal(err)
	}
	for _, bundle := range []*GeneratedBundle{incoming, neighbor} {
		if err := CheckGeneratedBundle(t.Context(), root, bundle); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := ReadPlanStoreIndex(t.Context(), root); err != nil {
		t.Fatal("restored neighbor did not restore navigation", err)
	}
}
