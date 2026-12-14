// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"bytes"
	"encoding/json"
	"maps"
	"path/filepath"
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
				want := map[string]string{
					"duplicate step digest": `Plan field "catalogDigest" has two owners`,
					"step-only digest":      "differs from reconstructed Plan",
					"missing root digest":   "reading catalogDigest",
					"missing snapshot":      "missing Plan snapshot",
				}[mutation]
				if !strings.Contains(err.Error(), want) {
					t.Fatalf("wrong refusal: %v, want %q", err, want)
				}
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
	var oldRoot, freshRoot struct {
		Builds []struct{ CatalogDigest string }
	}
	if err := json.Unmarshal(old[planPath], &oldRoot); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(fresh[planPath], &freshRoot); err != nil {
		t.Fatal(err)
	}
	if len(oldRoot.Builds) != len(before.Builds) || len(freshRoot.Builds) != len(after.Builds) {
		t.Fatal("root bindings changed build membership")
	}
	moved := false
	for i, build := range before.Builds {
		if oldRoot.Builds[i].CatalogDigest != build.CatalogDigest || freshRoot.Builds[i].CatalogDigest != after.Builds[i].CatalogDigest {
			t.Fatalf("root binding for %s does not match its compiled build", build.Name)
		}
		moved = moved || oldRoot.Builds[i].CatalogDigest != freshRoot.Builds[i].CatalogDigest
		step := treeStepPath(t, planPath, old, i)
		if step != treeStepPath(t, planPath, fresh, i) || !bytes.Equal(old[step], fresh[step]) {
			t.Fatalf("unrelated catalog edit rewrote step %s", build.Name)
		}
	}
	if !moved {
		t.Fatal("catalog edit did not update any root binding")
	}
}

func TestPlanTreePathFormatsRefuseStoredGraphDigest(t *testing.T) {
	plan := githubRuntimePlanFixture(t)
	planPath := githubLayoutFor(plan).planPath
	for _, storage := range []string{pathListPlanTreeStorage, rootCatalogPlanTreeStorage} {
		t.Run(storage, func(t *testing.T) {
			files, err := renderPlanTreeFormat(t.Context(), plan, planPath, storage)
			if err != nil {
				t.Fatal(err)
			}
			var root planFields
			if err := json.Unmarshal(files[planPath], &root); err != nil {
				t.Fatal(err)
			}
			root["graphDigest"] = mustCanonical(t, "sha256:"+strings.Repeat("a", 64))
			files[planPath], err = treeJSON(root)
			if err != nil {
				t.Fatal(err)
			}
			_, _, err = joinPlanTree(t.Context(), planPath, files)
			assertFactoryErrorCode(t, err, e.CodePipelineDrift)
			if want := "Plan storage " + storage + " cannot store graphDigest"; !strings.Contains(err.Error(), want) {
				t.Fatalf("wrong refusal: %v, want %q", err, want)
			}
		})
	}
}

func TestPlanTreeV4UpgradePreservesIdentity(t *testing.T) {
	plan := githubRuntimePlanFixture(t)
	bundle, err := RenderGitHub(t.Context(), plan)
	if err != nil {
		t.Fatal(err)
	}
	legacy := *bundle
	legacy.Files = maps.Clone(bundle.Files)
	oldTree, err := renderPlanTreeFormat(t.Context(), plan, bundle.PlanPath, pathListPlanTreeStorage)
	if err != nil {
		t.Fatal(err)
	}
	maps.Copy(legacy.Files, oldTree)
	root := t.TempDir()
	writePathBundleFixture(t, root, &legacy)
	before, err := LoadPlanContext(t.Context(), filepath.Join(root, bundle.PlanPath))
	if err != nil || !bytes.Equal(mustCanonical(t, before), mustCanonical(t, plan)) {
		t.Fatal("v4 baseline changed canonical Plan", err)
	}
	assertFactoryErrorCode(t, CheckGeneratedBundle(t.Context(), root, bundle), e.CodePipelineDrift)
	if err := WriteGeneratedBundle(t.Context(), root, bundle); err != nil {
		t.Fatal("v4 to v5 upgrade failed", err)
	}
	if err := CheckGeneratedBundle(t.Context(), root, bundle); err != nil {
		t.Fatal("upgraded v5 bundle differs from generation", err)
	}
	after, err := LoadPlanContext(t.Context(), filepath.Join(root, bundle.PlanPath))
	if err != nil || !bytes.Equal(mustCanonical(t, before), mustCanonical(t, after)) {
		t.Fatal("v4 to v5 upgrade changed canonical Plan", err)
	}
}
