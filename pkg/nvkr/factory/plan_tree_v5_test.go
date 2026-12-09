// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestPlanTreeV5CatalogBinding(t *testing.T) {
	plan := githubRuntimePlanFixture(t)
	planPath := githubLayoutFor(plan).planPath
	for _, mutation := range []string{"none", "duplicate step digest", "step-only digest", "missing root digest", "missing snapshot"} {
		t.Run(mutation, func(t *testing.T) {
			files, err := renderPlanTree(t.Context(), plan, planPath)
			if err != nil {
				t.Fatal(err)
			}
			var root planFields
			if err := json.Unmarshal(files[planPath], &root); err != nil {
				t.Fatal(err)
			}
			if string(root["storage"]) != `"nvkr-plan-tree-v5"` {
				t.Fatal("writer did not emit v5")
			}
			var builds []planFields
			if err := json.Unmarshal(root["builds"], &builds); err != nil {
				t.Fatal(err)
			}
			for i, build := range builds {
				if len(build) != 3 || !bytes.Equal(build["catalogDigest"], mustCanonical(t, plan.Builds[i].CatalogDigest)) {
					t.Fatal("root must own each build's catalog digest, file and name")
				}
				var step planFields
				stepPath := treeStepPath(t, planPath, files, i)
				if err := json.Unmarshal(files[stepPath], &step); err != nil {
					t.Fatal(err)
				}
				if _, stored := step["catalogDigest"]; stored {
					t.Fatal("step retained catalog digest")
				}
				if i != 0 {
					continue
				}
				switch mutation {
				case "duplicate step digest", "step-only digest":
					step["catalogDigest"] = build["catalogDigest"]
					if mutation == "step-only digest" {
						delete(build, "catalogDigest")
					}
					files[stepPath], err = treeJSON(step)
					if err != nil {
						t.Fatal(err)
					}
				case "missing root digest":
					delete(build, "catalogDigest")
				case "missing snapshot":
					build["catalogDigest"] = mustCanonical(t, "sha256:"+strings.Repeat("0", 64))
				}
			}
			root["builds"] = mustCanonical(t, builds)
			files[planPath], err = treeJSON(root)
			if err != nil {
				t.Fatal(err)
			}
			joined, raw, err := joinPlanTree(t.Context(), planPath, files)
			if mutation != "none" {
				assertFactoryErrorCode(t, err, e.CodePipelineDrift)
				return
			}
			if err != nil || !bytes.Equal(raw, mustCanonical(t, plan)) {
				t.Fatal("v5 changed canonical Plan bytes", err)
			}
			before, err := plan.Digest()
			if err != nil {
				t.Fatal(err)
			}
			after, err := joined.Digest()
			if err != nil || before != after {
				t.Fatal("v5 changed Plan identity", err)
			}
			for i, build := range plan.Builds {
				if build.BuildDigest != joined.Builds[i].BuildDigest {
					t.Fatalf("v5 changed Build identity for %s", build.Name)
				}
			}
		})
	}
}

func TestPlanTreeV5UnrelatedCatalogEditPreservesSteps(t *testing.T) {
	before := githubTestPlan(t)
	after := recompileGitHubStabilityPlan(t, before, func(in *githubStabilityInputs) {
		component, exists := in.catalog.Components["kubeadm"]
		if !exists {
			t.Fatal("fixture has no unselected kubeadm producer")
		}
		component.BuildCommand = []string{"sh", "-c", "printf unrelated-update"}
		in.catalog.Components["kubeadm"] = component
	})
	if before.CatalogDigest == after.CatalogDigest {
		t.Fatal("fixture did not change the catalog digest")
	}
	planPath := githubLayoutFor(before).planPath
	old, err := renderPlanTree(t.Context(), before, planPath)
	if err != nil {
		t.Fatal(err)
	}
	fresh, err := renderPlanTree(t.Context(), after, planPath)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(old[planPath], fresh[planPath]) {
		t.Fatal("catalog edit did not update root bindings")
	}
	for i, build := range before.Builds {
		step := treeStepPath(t, planPath, old, i)
		if step != treeStepPath(t, planPath, fresh, i) || !bytes.Equal(old[step], fresh[step]) {
			t.Fatalf("unrelated catalog edit rewrote step %s", build.Name)
		}
	}
}
