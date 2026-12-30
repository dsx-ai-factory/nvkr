// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"bytes"
	"slices"
	"strings"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	yamlv3 "go.yaml.in/yaml/v3"
)

const (
	githubRunnerPinEnv    = "NVKR_RUNNER_PIN"
	githubRunnerPinOutput = "${{ steps.nvkr-runner.outputs.runner-pin }}"
)

// The job output, not the registry or an artifact search, selects both the
// immutable carrier and the executable. Forward it through the existing
// bootstrap composite (multi-source bootstraps call ci-upload directly).
func projectGitHubRunnerPins(plan *Plan, documents map[string]*yamlv3.Node, reverse bool) error {
	root := documents[githubLayoutFor(plan).workflowPath].Content[0]
	jobs := githubYAMLField(root, "jobs")
	worker := githubYAMLField(githubYAMLField(root, "on"), "workflow_call") != nil
	if jobs == nil || jobs.Kind != yamlv3.MappingNode {
		return e.New(e.CodeEngineCapability, "runner pins require a job mapping")
	}
	for i := 0; i < len(jobs.Content); i += 2 {
		id, job := jobs.Content[i].Value, jobs.Content[i+1]
		steps := githubYAMLField(job, "steps")
		if steps == nil || steps.Kind != yamlv3.SequenceNode {
			return e.New(e.CodeEngineCapability, "runner pins require job steps")
		}
		if strings.HasPrefix(id, "build-runner-") {
			outputs := githubYAMLMap("runner-pin", githubYAMLString(githubRunnerPinOutput))
			if err := githubRunnerPinField(job, "outputs", outputs, reverse); err != nil {
				return err
			}
			for _, step := range steps.Content {
				if githubYAMLValue(step, "name") == "Upload NVKR runner" ||
					strings.HasPrefix(githubYAMLValue(step, "uses"), "./"+githubActionsDirectoryFor(plan)+"bootstrap-") {
					if err := githubRunnerPinField(step, "id", githubYAMLString("nvkr-runner"), reverse); err != nil {
						return err
					}
				}
			}
			continue
		}
		for _, step := range steps.Content {
			if githubYAMLValue(step, "id") != githubContextStepID &&
				!strings.HasPrefix(githubYAMLValue(step, "uses"), "./"+githubActionsDirectoryFor(plan)+"jobs/preflight-images-") {
				continue
			}
			owner := githubBootstrapID(githubYAMLValue(job, "runs-on"))
			source, err := githubRunnerPinSource(jobs, id, owner, worker, githubYAMLValue(githubYAMLField(step, "env"), githubRunnerPinEnv))
			if err != nil {
				return err
			}
			env := githubYAMLMap(githubRunnerPinEnv, githubYAMLString(githubRunnerPinExpression(source)))
			if err := githubRunnerPinField(step, "env", env, reverse); err != nil {
				return err
			}
		}
	}
	for path, document := range documents {
		if !strings.HasPrefix(path, githubActionsDirectoryFor(plan)+"bootstrap-") {
			continue
		}
		action := document.Content[0]
		outputs := githubYAMLMap("runner-pin", githubYAMLMap("description", githubYAMLString("Same-Run carrier and executable SHA-256"), "value", githubYAMLString(githubRunnerPinOutput)))
		if err := githubRunnerPinField(action, "outputs", outputs, reverse); err != nil {
			return err
		}
		steps := githubYAMLField(githubYAMLField(action, "runs"), "steps")
		if steps == nil || steps.Kind != yamlv3.SequenceNode {
			return e.New(e.CodeEngineCapability, "runner pins require bootstrap steps")
		}
		for _, step := range steps.Content {
			if githubYAMLValue(step, "name") == "Upload NVKR runner" {
				if err := githubRunnerPinField(step, "id", githubYAMLString("nvkr-runner"), reverse); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// Large finalizers already receive the exact bootstrap result through a
// collector. Adding another need would alter completeness accounting.
func githubRunnerPinSource(jobs *yamlv3.Node, id, owner string, worker bool, binding string) (string, error) {
	if worker {
		return "fromJSON(inputs.dependencies)" + githubIndex(owner), nil
	}
	parents, err := githubNeedsValues(githubYAMLField(githubYAMLField(jobs, id), "needs"))
	if err != nil {
		return "", err
	}
	if slices.Contains(parents, owner) {
		return "needs" + githubIndex(owner), nil
	}
	// Inline signers and small finalizers read the worker's result export.
	// Exact bundle regeneration authenticates partition membership.
	for _, parent := range parents {
		if strings.HasPrefix(parent, "w-") {
			result := githubPartitionResultExpression(owner, map[string]string{owner: parent})
			if binding == githubRunnerPinExpression(result) {
				return result, nil
			}
		}
	}
	if id == githubFinalizerJobID {
		for _, parent := range parents {
			if !strings.HasPrefix(parent, "nvkr-results-") {
				continue
			}
			members, err := githubNeedsValues(githubYAMLField(githubYAMLField(jobs, parent), "needs"))
			if err != nil {
				return "", err
			}
			source := "fromJSON(needs" + githubIndex(parent) + ".outputs.results)" + githubIndex(owner)
			// In a partitioned caller the collector needs workers instead of
			// individual members, but still exports the original job results.
			if slices.Contains(members, owner) || (binding == githubRunnerPinExpression(source) &&
				slices.ContainsFunc(members, func(id string) bool { return strings.HasPrefix(id, "w-") })) {
				return source, nil
			}
		}
	}
	return "", e.New(e.CodeInvalidCatalog, "GitHub job %q has no runner output from %q", id, owner)
}

func githubRunnerPinExpression(source string) string {
	return "${{ " + source + ".outputs.runner-pin }}"
}

func githubRunnerPinField(node *yamlv3.Node, field string, expected *yamlv3.Node, reverse bool) error {
	actual := githubYAMLField(node, field)
	if !reverse && actual == nil {
		githubYAMLSet(node, field, expected)
		return nil
	}
	if reverse && actual != nil {
		want, err := encodeGitHubYAML(expected)
		if err != nil {
			return err
		}
		got, err := encodeGitHubYAML(actual)
		if err != nil {
			return err
		}
		if bytes.Equal(want, got) {
			githubYAMLRemove(node, field)
			return nil
		}
	}
	return e.New(e.CodeEngineCapability, "GitHub runner changes its fixed %s binding", field)
}
