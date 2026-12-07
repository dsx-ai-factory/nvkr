// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestGitHubScriptIndexConnectsJobsToExactCommands(t *testing.T) {
	const script = "printf 'first\n'\nprintf 'last'" // Deliberately no final newline.
	base := recompileGitHubStabilityPlan(t, githubRuntimePlanFixture(t), func(in *githubStabilityInputs) {
		component := in.catalog.Components["kubelet"]
		component.BuildCommand = []string{"sh", "-c", script}
		in.catalog.Components["kubelet"] = component
	})
	for _, partitioned := range []bool{false, true} {
		t.Run(map[bool]string{false: "flat", true: "partitioned"}[partitioned], func(t *testing.T) {
			plan := recompileGitHubStabilityPlan(t, base, func(in *githubStabilityInputs) { in.environment.GitHubExecutionPartitions = partitioned })
			previous := githubForcePartitionFallback
			githubForcePartitionFallback = partitioned
			t.Cleanup(func() { githubForcePartitionFallback = previous })
			before := mustCanonical(t, plan)
			bundle, err := RenderGitHub(t.Context(), plan)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(before, mustCanonical(t, plan)) {
				t.Fatal("navigation changed Plan identity")
			}
			workflows := 0
			for name, raw := range bundle.Files {
				if !strings.HasPrefix(name, ".github/workflows/") || !strings.HasSuffix(name, ".yml") {
					continue
				}
				workflows++
				_, afterFirst, found := strings.Cut(string(raw), "\n")
				if !found || !strings.HasPrefix(afterFirst, githubNavigationHeader+"\n") ||
					strings.Count(string(raw), githubNavigationHeader+"\n") != 1 ||
					bytes.Contains(raw, []byte("# Producer commands:")) || bytes.Contains(raw, []byte(PlanStoreIndexPath)) {
					t.Fatal("every emitted workflow must have one second-line navigation header", name)
				}
			}
			if workflows == 0 || (partitioned && workflows < 2) {
				t.Fatal("fixture omitted the entry or partition workflows")
			}
			jobs, err := githubScriptNavigation(plan, bundle.Files)
			if err != nil {
				t.Fatal(err)
			}
			scriptPath := testNamedStorePath(t, "scripts/kubelet/build", []byte(script), ".sh")
			found, worker := false, false
			for _, job := range jobs {
				worker = worker || job.Workflow != bundle.WorkflowPath
				for _, operation := range job.Operations {
					if !slices.Contains(operation.Scripts, scriptPath) {
						continue
					}
					found = true
					if operation.Producer == "" || operation.Step == "" || !bytes.Contains(bundle.Files[operation.Record], []byte(scriptPath)) || string(bundle.Files[scriptPath]) != script {
						t.Fatal("job lost exact producer/script binding", operation)
					}
				}
			}
			if !found || worker != partitioned {
				t.Fatal("fixture omitted script or partition routing", found, worker)
			}
			root := t.TempDir()
			if err := WriteGeneratedBundle(t.Context(), root, bundle); err != nil {
				t.Fatal(err)
			}
			raw, err := ReadPlanStoreIndex(t.Context(), root)
			if err != nil {
				t.Fatal(err)
			}
			var index planStoreIndexDocument
			if err := json.Unmarshal(raw, &index); err != nil {
				t.Fatal(err)
			}
			for jobID, job := range jobs {
				variants := index.Jobs[jobID]
				if len(variants) != 1 || !reflect.DeepEqual(variants[0].Operations, job.Operations) || len(variants[0].Workflows) != 1 || variants[0].Workflows[0].File != job.Workflow {
					t.Fatal("shared navigation differs from the emitted job", jobID)
				}
			}
			if len(index.Jobs) != len(jobs) {
				t.Fatal("shared navigation changed job membership")
			}
			matched := false
			for _, variant := range index.Objects["scripts/kubelet/build"] {
				if PlanStoreDirectory+"/"+variant.File == scriptPath && len(variant.Bundles) == 1 && variant.Bundles[0] == filepath.Base(filepath.Dir(bundle.PlanPath)) {
					matched = true
				}
			}
			if !matched {
				t.Fatal("script has no bundle-user link")
			}
		})
	}
}

func TestGitHubNavigationHeaderPosition(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
	}{
		{"missing", "jobs: {}\n"},
		{"already second", githubNavigationHeader + "\njobs: {}\n"},
		{"header text in body", "jobs:\n  example:\n    run: |\n      " + githubNavigationHeader + "\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const first = "# Generated workflow\n"
			files := map[string][]byte{GitHubWorkflowPath: []byte(first + tc.body)}
			want := first + tc.body
			if tc.name != "already second" {
				want = first + githubNavigationHeader + "\n" + tc.body
			}
			for range 2 {
				addGitHubNavigationHeader(files)
				if string(files[GitHubWorkflowPath]) != want {
					t.Fatal("header was misplaced, duplicated, or changed workflow body")
				}
			}
		})
	}
}
