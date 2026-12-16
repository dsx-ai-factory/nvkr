// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cicontract

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"
)

type storageWorkflowStep struct {
	ID              string            `json:"id"`
	Name            string            `json:"name"`
	Run             string            `json:"run"`
	Uses            string            `json:"uses"`
	If              string            `json:"if"`
	ContinueOnError any               `json:"continue-on-error"`
	With            map[string]any    `json:"with"`
	Env             map[string]string `json:"env"`
}

type workflowSteps struct {
	Filename string `json:"-"`
	Jobs     map[string]struct {
		Uses  string                `json:"uses"`
		Steps []storageWorkflowStep `json:"steps"`
	} `json:"jobs"`
}

func workflowPaths(t *testing.T) []string {
	t.Helper()
	const directory = "../../.github/workflows"
	files, err := os.ReadDir(directory)
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, file := range files {
		if file.IsDir() || !strings.HasSuffix(file.Name(), ".yml") && !strings.HasSuffix(file.Name(), ".yaml") {
			continue
		}
		paths = append(paths, filepath.Join(directory, file.Name()))
	}
	return paths
}

// Decode only job references and steps so unrelated fields like permissions
// can use any supported workflow syntax.
func readWorkflowSteps(t *testing.T) []workflowSteps {
	t.Helper()
	var workflows []workflowSteps
	for _, filename := range workflowPaths(t) {
		raw, err := os.ReadFile(filename)
		if err != nil {
			t.Fatal(err)
		}
		workflow := workflowSteps{Filename: filepath.Base(filename)}
		if err := yaml.Unmarshal(raw, &workflow); err != nil {
			t.Fatalf("%s: %v", filename, err)
		}
		workflows = append(workflows, workflow)
	}
	return workflows
}

func readActionSteps(t *testing.T, repo fs.FS) map[string][]storageWorkflowStep {
	t.Helper()
	actions := make(map[string][]storageWorkflowStep)
	err := fs.WalkDir(repo, ".github", func(filename string, file fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if file.IsDir() || file.Name() != "action.yml" && file.Name() != "action.yaml" {
			return nil
		}
		raw, err := fs.ReadFile(repo, filename)
		if err != nil {
			return err
		}
		var action struct {
			Runs struct {
				Steps []storageWorkflowStep `json:"steps"`
			} `json:"runs"`
		}
		if err := yaml.Unmarshal(raw, &action); err != nil {
			t.Fatalf("%s: %v", filename, err)
		}
		actions[filename] = action.Runs.Steps
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return actions
}

// The sole shared cache is the public file proxy, outside the runner's
// GOMODCACHE. Never widen this to extracted sources or the Go build cache.
func moduleProxyCache(filename string, step storageWorkflowStep) bool {
	action, _, _ := strings.Cut(step.Uses, "@")
	_, fallback := step.With["restore-keys"]
	return filename == "merge-gate.yaml" && pinnedActionRef.MatchString(step.Uses) &&
		(action == "actions/cache/restore" || action == "actions/cache/save") &&
		step.With["path"] == "${{ runner.temp }}/go-proxy/cache/download" &&
		step.With["key"] == "nvkr-go-proxy-v1-${{ hashFiles('.go-version', 'go.mod', 'go.sum') }}" &&
		!fallback
}

func allowedModuleCache(filename, job string, step storageWorkflowStep) bool {
	return moduleProxyCache(filename, step) &&
		(job == "check-paths" || strings.HasPrefix(step.Uses, "actions/cache/restore@"))
}

func TestModuleProxyCacheScope(t *testing.T) {
	const (
		workflow = "merge-gate.yaml"
		path     = "${{ runner.temp }}/go-proxy/cache/download"
		key      = "nvkr-go-proxy-v1-${{ hashFiles('.go-version', 'go.mod', 'go.sum') }}"
		pin      = "@0123456789abcdef0123456789abcdef01234567"
		restore  = "actions/cache/restore" + pin
		save     = "actions/cache/save" + pin
	)
	for _, tc := range []struct {
		name, file, job, uses, path, key string
		fallback, want                   bool
	}{
		{"producer", workflow, "check-paths", save, path, key, false, true},
		{"consumer", workflow, "tests", restore, path, key, false, true},
		{"second writer", workflow, "tests", save, path, key, false, false},
		{"other workflow", "other.yml", "check-paths", save, path, key, false, false},
		{"implicit save", workflow, "check-paths", "actions/cache" + pin, path, key, false, false},
		{"tag", workflow, "tests", "actions/cache/restore@v6", path, key, false, false},
		{"extra path", workflow, "check-paths", save, path + "\n~/.cache/go-build", key, false, false},
		{"other key", workflow, "tests", restore, path, "other", false, false},
		{"prefix fallback", workflow, "tests", restore, path, key, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			step := storageWorkflowStep{Uses: tc.uses, With: map[string]any{"path": tc.path, "key": tc.key}}
			if tc.fallback {
				step.With["restore-keys"] = "nvkr-go-proxy-"
			}
			if allowedModuleCache(tc.file, tc.job, step) != tc.want {
				t.Fatalf("unexpected cache policy for %s/%s: %+v", tc.file, tc.job, step)
			}
		})
	}
}

func TestWorkflowsDoNotRetainCompiledCaches(t *testing.T) {
	codeQLInitializers, codeQLAnalyzers := 0, 0
	for _, workflow := range readWorkflowSteps(t) {
		t.Run(workflow.Filename, func(t *testing.T) {
			for jobID, job := range workflow.Jobs {
				codeQLAdmitted := false
				for _, step := range job.Steps {
					if step.Name == "Admit CodeQL without database artifact uploads" {
						if step.If != "" || step.ContinueOnError != nil && step.ContinueOnError != false {
							t.Fatalf("%s can bypass CodeQL debug admission", jobID)
						}
						assertCodeQLDebugAdmission(t, step.Run)
						codeQLAdmitted = true
					}
					switch {
					case strings.HasPrefix(step.Uses, "actions/cache"):
						if !allowedModuleCache(workflow.Filename, jobID, step) {
							t.Fatalf("%s permits an unreviewed Actions cache", jobID)
						}
					case strings.HasPrefix(step.Uses, "actions/setup-go@"):
						if step.With["cache"] != false && step.With["cache"] != "false" {
							t.Fatalf("%s permits setup-go compiled caches", jobID)
						}
					case strings.HasPrefix(step.Uses, "actions/setup-node@"):
						if step.With["package-manager-cache"] != false && step.With["package-manager-cache"] != "false" {
							t.Fatalf("%s leaves implicit package manager caches enabled", jobID)
						}
					case strings.HasPrefix(step.Uses, "golangci/golangci-lint-action@"):
						if step.With["skip-cache"] != true && step.With["skip-cache"] != "true" {
							t.Fatalf("%s permits compiled analysis caches", jobID)
						}
					case strings.HasPrefix(step.Uses, "github/codeql-action/init@"):
						codeQLInitializers++
						if !codeQLAdmitted || step.If != "" || step.Env["CODEQL_OVERLAY_DATABASE_MODE"] != "none" {
							t.Fatalf("%s permits CodeQL debug artifacts or overlay database caches", jobID)
						}
						for _, input := range []string{"debug", "trap-caching", "dependency-caching"} {
							if step.With[input] != false && step.With[input] != "false" {
								t.Fatalf("%s does not disable CodeQL %s", jobID, input)
							}
						}
					case strings.HasPrefix(step.Uses, "github/codeql-action/analyze@"):
						codeQLAnalyzers++
						if step.With["upload-database"] != false && step.With["upload-database"] != "false" {
							t.Fatalf("%s uploads compiled CodeQL databases", jobID)
						}
					}
				}
			}
		})
	}
	if codeQLInitializers == 0 || codeQLAnalyzers != codeQLInitializers {
		t.Fatal("private storage protections must preserve complete CodeQL analysis")
	}
}

func assertCodeQLDebugAdmission(t *testing.T, script string) {
	t.Helper()
	for _, debug := range []string{"0", "1"} {
		command := exec.CommandContext(t.Context(), "bash", "-eu", "-c", script)
		command.Env = append(os.Environ(), "RUNNER_DEBUG="+debug)
		output, err := command.CombinedOutput()
		if (err != nil) != (debug == "1") || debug == "1" && !strings.Contains(string(output), "NVKR-E-ENGINE-CAPABILITY") {
			t.Fatalf("CodeQL debug admission (%s): err=%v output=%s", debug, err, output)
		}
	}
}
