// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"bytes"
	"context"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
)

func TestGeneratedIndependentTextMergeEqualsRegeneration(t *testing.T) {
	testGeneratedTextMerge(t, func(inputs *githubStabilityInputs) {
		inputs.environment.Publication.RepositoryPrefix = "ghcr.io/example/other"
	}, false)
}

func TestGeneratedStaleTextMergeFailsRegeneration(t *testing.T) {
	testGeneratedTextMerge(t, func(inputs *githubStabilityInputs) {
		output := inputs.definition.Outputs[0]
		output.Name, output.Platform = "worker-arm64", "linux/arm64"
		inputs.definition.Outputs = append(inputs.definition.Outputs, output)
	}, true)
}

// Changing the generator version updates existing bootstrap actions. Adding a
// platform independently introduces an action with the old generator version:
// Git merges it cleanly, but regeneration must reject that stale action.
func testGeneratedTextMerge(t *testing.T, change func(*githubStabilityInputs), wantStale bool) {
	t.Helper()
	basePlan := recompileGitHubStabilityPlan(t, githubTestPlan(t), func(inputs *githubStabilityInputs) {
		inputs.environment.RunsOn = ""
		inputs.environment.GitHubRunners = map[string]string{
			"linux/amd64": "ubuntu-24.04", "linux/arm64": "ubuntu-24.04-arm",
		}
	})
	versionChange := func(inputs *githubStabilityInputs) {
		inputs.generatorVersion = "v1.2.4 (cafefeed)"
	}
	leftPlan := recompileGitHubStabilityPlan(t, basePlan, versionChange)
	rightPlan := recompileGitHubStabilityPlan(t, basePlan, change)
	combinedPlan := recompileGitHubStabilityPlan(t, basePlan, func(inputs *githubStabilityInputs) {
		versionChange(inputs)
		change(inputs)
	})
	base, left := mergeProfileBundle(t, basePlan), mergeProfileBundle(t, leftPlan)
	right, combined := mergeProfileBundle(t, rightPlan), mergeProfileBundle(t, combinedPlan)
	baseFiles, leftFiles := mergeProfileFiles(t, base), mergeProfileFiles(t, left)
	rightFiles, combinedFiles := mergeProfileFiles(t, right), mergeProfileFiles(t, combined)
	if maps.EqualFunc(baseFiles, leftFiles, bytes.Equal) || maps.EqualFunc(baseFiles, rightFiles, bytes.Equal) {
		t.Fatal("both independent changes must alter the generated inventory")
	}
	if base.PlanPath == "" || base.PlanPath != left.PlanPath || base.PlanPath != right.PlanPath ||
		len(baseFiles[base.PlanPath]) == 0 || len(leftFiles[left.PlanPath]) == 0 || len(rightFiles[right.PlanPath]) == 0 ||
		bytes.Equal(baseFiles[base.PlanPath], leftFiles[left.PlanPath]) || bytes.Equal(baseFiles[base.PlanPath], rightFiles[right.PlanPath]) {
		t.Fatal("both independent changes must alter the same Plan root")
	}
	for _, order := range []struct {
		name         string
		ours, theirs map[string][]byte
	}{
		{"version then inputs", leftFiles, rightFiles},
		{"inputs then version", rightFiles, leftFiles},
	} {
		t.Run(order.name, func(t *testing.T) {
			merged := mergeGeneratedText(t, baseFiles, order.ours, order.theirs)
			if len(merged) != len(combinedFiles) {
				t.Fatal("text merge and regeneration have different inventories")
			}
			for name := range combinedFiles {
				if _, exists := merged[name]; !exists {
					t.Fatalf("text merge omitted regenerated member: %s", name)
				}
			}
			if !bytes.Equal(merged[combined.ManifestPath], combinedFiles[combined.ManifestPath]) {
				t.Fatal("text merge and regeneration have different manifests")
			}
			if !maps.EqualFunc(merged, combinedFiles, bytes.Equal) && !wantStale {
				for _, name := range sortedKeys(combinedFiles) {
					if !bytes.Equal(merged[name], combinedFiles[name]) {
						t.Errorf("text merge differs from regeneration: %s", name)
					}
				}
				t.Fatal("merged inventory differs from coordinated regeneration")
			}
			stalePath := ""
			if wantStale {
				for _, name := range sortedKeys(combined.Files) {
					if !bytes.Equal(merged[name], combined.Files[name]) {
						if _, existed := base.Files[name]; existed || !strings.Contains(name, "bootstrap-linux-arm64") ||
							!bytes.Equal(merged[name], right.Files[name]) ||
							!bytes.Contains(merged[name], []byte("-X main.version=v1.2.3 -X main.commit=deadbeef")) ||
							!bytes.Contains(combined.Files[name], []byte("-X main.version=v1.2.4 -X main.commit=cafefeed")) {
							t.Fatalf("unexpected stale member: %s", name)
						}
						stalePath = name
					}
				}
				if stalePath == "" {
					t.Fatal("fixture no longer produces a stale bootstrap action")
				}
			}
			root := t.TempDir()
			for name, raw := range merged {
				writeGeneratedFixture(t, filepath.Join(root, name), raw)
			}
			loaded, err := LoadPlanContext(t.Context(), filepath.Join(root, combined.PlanPath))
			if err != nil || !bytes.Equal(mustCanonical(t, loaded), mustCanonical(t, combinedPlan)) {
				t.Fatal("clean merge did not reconstruct the combined canonical Plan", err)
			}
			checkMergedPayload(t, root, merged, combined, stalePath)
		})
	}
}

// Exercise the admitted future storage profile without changing writer defaults.
// The conversion helper is independent of the v4 reader's re-rendering path.
func mergeProfileBundle(t *testing.T, plan *Plan) *GeneratedBundle {
	t.Helper()
	bundle, err := RenderGitHub(t.Context(), plan)
	if err != nil {
		t.Fatal(err)
	}
	return pathTreeFixture(t, bundle)
}

func mergeProfileFiles(t *testing.T, bundle *GeneratedBundle) map[string][]byte {
	t.Helper()
	files := maps.Clone(bundle.Files)
	files[bundle.ManifestPath] = pathManifestFixture(t, bundle)
	return files
}

// Merge each tracked file as Git text, including the manifest and Plan root.
// Presence checks model ordinary additions/deletions; divergent changes must
// pass git merge-file without conflict-resolution preferences.
func mergeGeneratedText(t *testing.T, base, ours, theirs map[string][]byte) map[string][]byte {
	t.Helper()
	names := maps.Clone(base)
	maps.Copy(names, ours)
	maps.Copy(names, theirs)
	merged := make(map[string][]byte, len(names))
	scratch := t.TempDir()
	for _, name := range sortedKeys(names) {
		b, bOK := base[name]
		o, oOK := ours[name]
		th, thOK := theirs[name]
		switch {
		case oOK == thOK && bytes.Equal(o, th):
			if oOK {
				merged[name] = o
			}
		case oOK == bOK && bytes.Equal(o, b):
			if thOK {
				merged[name] = th
			}
		case thOK == bOK && bytes.Equal(th, b):
			if oOK {
				merged[name] = o
			}
		default:
			if !bOK || !oOK || !thOK {
				t.Fatalf("add/add or modify/delete conflict: %s", name)
			}
			paths := []string{filepath.Join(scratch, "ours"), filepath.Join(scratch, "base"), filepath.Join(scratch, "theirs")}
			for i, raw := range [][]byte{o, b, th} {
				if err := os.WriteFile(paths[i], raw, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			cmd := exec.CommandContext(ctx, "git", "merge-file", "-p", "--", paths[0], paths[1], paths[2])
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			raw, err := cmd.Output()
			cancel()
			if err != nil {
				t.Fatalf("text merge conflicted for %s: %v\n%s\n%s", name, err, stderr.String(), raw)
			}
			merged[name] = raw
		}
	}
	return merged
}

// The production checker still expects the current v1 manifest. Materialize
// that description and the navigation index from the actual merged payload,
// without regenerating or repairing any payload bytes. This lets the existing
// exact-regeneration gate check v4 fixture payloads before the writer cutover.
func checkMergedPayload(t *testing.T, root string, merged map[string][]byte, expected *GeneratedBundle, stalePath string) {
	t.Helper()
	actual := *expected
	actual.Files = maps.Clone(merged)
	delete(actual.Files, actual.ManifestPath)
	actual.WorkflowDigest = pipeline.FileDigest(actual.Files[actual.WorkflowPath])
	if err := WriteGeneratedBundle(t.Context(), root, &actual); err != nil {
		t.Fatal(err)
	}
	for name, want := range actual.Files {
		raw, err := os.ReadFile(filepath.Join(root, name))
		if err != nil || !bytes.Equal(raw, want) {
			t.Fatalf("materializing current metadata changed merged payload %s: %v", name, err)
		}
	}
	err := CheckGeneratedBundle(t.Context(), root, expected)
	if stalePath == "" {
		if err != nil {
			t.Fatal("independent text merge failed exact regeneration", err)
		}
		return
	}
	assertFactoryErrorCode(t, err, e.CodePipelineDrift)
	if !strings.Contains(err.Error(), stalePath+" differs; regenerate it") {
		t.Fatalf("drift must identify the stale payload, not a manifest-format mismatch: %v", err)
	}
}
