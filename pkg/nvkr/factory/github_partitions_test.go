// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"path/filepath"
	"testing"
)

// Partition bounds must be the timeouts the rendered jobs actually declare.
func TestGitHubExecutionBoundsMatchRenderedTimeouts(t *testing.T) {
	repo, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(repo)
	kinds := map[string]bool{}
	for _, path := range []string{maintainedNVKEPlanPath, ".github/nvkr-run-nvke-nightly/plan.json"} {
		plan, err := LoadPlanContext(t.Context(), path)
		if err != nil {
			t.Fatal(err)
		}
		projection, err := githubNeedsForPlan(t.Context(), plan)
		if err != nil {
			t.Fatal(err)
		}
		_, layout, err := githubExecutionModel(t.Context(), plan, projection)
		if err != nil {
			t.Fatal(err)
		}
		if layout.Gap != 30 {
			t.Fatalf("%s: partition gap = %d, want 30 minutes", path, layout.Gap)
		}
		stages, _, err := githubStages(plan)
		if err != nil {
			t.Fatal(err)
		}
		bundle, err := RenderGitHub(t.Context(), plan)
		if err != nil {
			t.Fatal(err)
		}
		jobs := decodeGitHubWorkflow(t, expandedGitHubWorkflow(t, githubFlatReference(t, plan, bundle))).Jobs
		for _, id := range sortedKeys(layout.Bounds) {
			job, ok := jobs[id]
			if !ok || job.TimeoutMinutes != layout.Bounds[id] {
				t.Fatalf("%s: %s bound %d, rendered timeout %d (present %t)", path, id, layout.Bounds[id], job.TimeoutMinutes, ok)
			}
			kind := "bootstrap"
			if stage, ok := byNodeForJob(stages, id); ok {
				kind = map[bool]string{true: "disk", false: "ordinary"}[stage.DiskOutput != ""]
			}
			kinds[kind] = true
		}
	}
	if len(kinds) != 3 {
		t.Fatalf("bound kinds covered = %v, want bootstrap, disk and ordinary", kinds)
	}
}
