// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"context"
	"regexp"
	"slices"
	"strings"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/runir"
	yamlv3 "go.yaml.in/yaml/v3"
)

const githubPartitionReporter = "nvkr-partition-results"

var githubSecretName = regexp.MustCompile(`(?i)^[a-z_][a-z0-9_]*$`)

// renderGitHubPartition keeps original job IDs: shared action selection uses
// github.job to select parameters from the complete, unchanged Plan.
func renderGitHubPartition(ctx context.Context, plan *Plan, raw []byte, partition runir.Partition, model *runir.DAG, exports []githubPartitionExport, name string) ([]byte, error) {
	if err := runir.CheckContext(ctx); err != nil {
		return nil, err
	}
	if plan == nil {
		return nil, e.New(e.CodeUsage, "GitHub partition requires a Plan")
	}
	if len(partition.Jobs) == 0 || len(partition.Jobs) > githubMaximumResultInputs {
		return nil, e.New(e.CodeEngineCapability, "GitHub execution partition has invalid result capacity")
	}
	var document yamlv3.Node
	if err := yamlv3.Unmarshal(raw, &document); err != nil || len(document.Content) != 1 {
		return nil, e.New(e.CodePipelineDrift, "GitHub partition requires a workflow document")
	}
	resolved, err := githubResolveAliases(document.Content[0], map[*yamlv3.Node]bool{})
	if err != nil {
		return nil, err
	}
	jobs := githubYAMLField(resolved, "jobs")
	if jobs == nil || jobs.Kind != yamlv3.MappingNode || githubYAMLField(resolved, "permissions") == nil {
		return nil, e.New(e.CodePipelineDrift, "GitHub partition requires jobs and explicit permissions")
	}
	selected := map[string]bool{}
	for _, id := range partition.Jobs {
		if selected[id] || id == githubPartitionReporter || githubYAMLField(jobs, id) == nil {
			return nil, e.New(e.CodePipelineDrift, "GitHub partition has duplicate, reserved or missing job %q", id)
		}
		selected[id] = true
	}
	dependencies := make(map[string][]string, len(partition.Jobs))
	for _, id := range partition.Jobs {
		if err := runir.CheckContext(ctx); err != nil {
			return nil, err
		}
		parents, err := model.PrerequisiteResults(ctx, id)
		if err != nil {
			return nil, err
		}
		for _, parent := range parents {
			if selected[parent] || githubYAMLField(jobs, parent) == nil {
				return nil, e.New(e.CodePipelineDrift, "GitHub partition is not one admitted dependency layer")
			}
		}
		dependencies[id] = parents
	}
	childJobs := githubYAMLMap()
	for _, id := range partition.Jobs {
		operation, err := model.Job(id)
		if err != nil {
			return nil, err
		}
		job, err := projectGitHubPartitionJob(plan, id, githubYAMLField(jobs, id), dependencies[id], nil, operation.Condition)
		if err != nil {
			return nil, err
		}
		githubYAMLSet(childJobs, id, job)
	}
	reporter := githubResultCollectorYAML(plan, githubPartitionReporter, partition.Jobs)
	reported := githubYAMLField(reporter, "outputs")
	outputNames := []string{"results", "statuses"}
	for _, export := range exports {
		for _, id := range export.Members {
			if !selected[id] {
				return nil, e.New(e.CodePipelineDrift, "GitHub partition cannot export foreign job %q", id)
			}
		}
		if export.Name == "results" || export.Name == "statuses" || githubYAMLField(reported, export.Name) != nil ||
			(export.Statuses && githubYAMLField(reported, export.Name+"-statuses") != nil) {
			return nil, e.New(e.CodePipelineDrift, "GitHub partition export %q collides with another output", export.Name)
		}
		githubYAMLSet(reported, export.Name, githubYAMLString("${{ "+githubPartitionResultsFragment(export.Members)+" }}"))
		outputNames = append(outputNames, export.Name)
		if export.Statuses {
			githubYAMLSet(reported, export.Name+"-statuses", githubYAMLString("${{ "+githubPartitionStatusesFragment(export.Members)+" }}"))
			outputNames = append(outputNames, export.Name+"-statuses")
		}
	}
	githubYAMLSet(childJobs, githubPartitionReporter, reporter)
	outputs := githubYAMLMap()
	for _, name := range outputNames {
		githubYAMLSet(outputs, name, githubYAMLMap("value", githubYAMLString("${{ jobs."+githubPartitionReporter+".outputs."+name+" }}")))
	}
	call := githubYAMLMap("inputs", githubYAMLMap("dependencies", githubYAMLMap(
		"type", githubYAMLString("string"), "required", &yamlv3.Node{Kind: yamlv3.ScalarNode, Tag: "!!bool", Value: "true"})), "outputs", outputs)
	child := githubYAMLMap("name", githubYAMLString(name), "on", githubYAMLMap("workflow_call", call),
		"permissions", githubInterfaceClone(githubYAMLField(resolved, "permissions")), "jobs", childJobs)
	if env := githubYAMLField(resolved, "env"); env != nil {
		githubYAMLSet(child, "env", githubInterfaceClone(env))
	}
	names, err := githubPartitionSecretNames(child)
	if err != nil {
		return nil, err
	}
	secrets := githubYAMLMap()
	for _, name := range names {
		githubYAMLSet(secrets, name, githubYAMLMap("required", &yamlv3.Node{Kind: yamlv3.ScalarNode, Tag: "!!bool", Value: "true"}))
	}
	if len(secrets.Content) != 0 {
		githubYAMLSet(call, "secrets", secrets)
	}
	encoded, err := encodeGitHubYAML(child)
	if err != nil {
		return nil, err
	}
	if err := validateGitHubWorkflowSize(encoded); err != nil {
		return nil, err
	}
	return encoded, runir.CheckContext(ctx)
}

func githubPartitionSecretNames(workflow *yamlv3.Node) ([]string, error) {
	names, err := githubPartitionScalarSecretNames(workflow)
	if err != nil {
		return nil, err
	}
	// GitHub evaluates job and step if values as expressions even without
	// ${{ }}; other keys named if, such as env.if, remain data.
	var conditions []*yamlv3.Node
	if jobs := githubYAMLField(workflow, "jobs"); jobs != nil && jobs.Kind == yamlv3.MappingNode {
		for index := 1; index < len(jobs.Content); index += 2 {
			job := jobs.Content[index]
			conditions = append(conditions, githubYAMLField(job, "if"))
			if steps := githubYAMLField(job, "steps"); steps != nil && steps.Kind == yamlv3.SequenceNode {
				for _, step := range steps.Content {
					conditions = append(conditions, githubYAMLField(step, "if"))
				}
			}
		}
	}
	for _, condition := range conditions {
		if condition == nil || condition.Kind != yamlv3.ScalarNode || strings.Contains(condition.Value, "${{") {
			continue
		}
		conditionNames, err := githubPartitionExpressionSecretNames(condition.Value)
		if err != nil {
			return nil, err
		}
		names = append(names, conditionNames...)
	}
	return uniqueSorted(names), nil
}

func githubPartitionScalarSecretNames(node *yamlv3.Node) ([]string, error) {
	var names []string
	if node.Kind == yamlv3.ScalarNode {
		expressions, err := githubExpressions(node.Value)
		if err != nil {
			return nil, err
		}
		for _, expression := range expressions {
			expressionNames, err := githubPartitionExpressionSecretNames(expression)
			if err != nil {
				return nil, err
			}
			names = append(names, expressionNames...)
		}
	}
	for _, child := range node.Content {
		childNames, err := githubPartitionScalarSecretNames(child)
		if err != nil {
			return nil, err
		}
		names = append(names, childNames...)
	}
	return names, nil
}

// githubPartitionExpressionSecretNames lexes one expression: it skips string
// literals and property identifiers, so only the root secrets context counts,
// and it requires each root reference to name one static secret.
func githubPartitionExpressionSecretNames(expression string) ([]string, error) {
	var names []string
	afterDot := false
	for index := 0; index < len(expression); {
		switch character := expression[index]; {
		case character == '\'':
			index = githubExpressionStringEnd(expression, index)
			afterDot = false
		case githubIdentifierStart(character):
			end := githubIdentifierEnd(expression, index)
			root := !afterDot && strings.EqualFold(expression[index:end], "secrets")
			afterDot = false
			index = end
			if !root {
				continue
			}
			name, next, ok := githubPartitionStaticSecret(expression, end)
			if !ok {
				return nil, e.New(e.CodeEngineCapability, "GitHub partition requires statically named secret references")
			}
			if name = strings.ToUpper(name); name != "GITHUB_TOKEN" {
				names = append(names, name)
			}
			index = next
		case character == ' ' || character == '\t' || character == '\n' || character == '\r':
			index++
		default:
			afterDot = character == '.'
			index++
		}
	}
	return names, nil
}

// githubPartitionStaticSecret reads .NAME or ['NAME'] after a root secrets
// identifier and returns the name and the index after it.
func githubPartitionStaticSecret(expression string, index int) (string, int, bool) {
	index = githubSkipSpace(expression, index)
	if index < len(expression) && expression[index] == '.' {
		start := githubSkipSpace(expression, index+1)
		if start == len(expression) || !githubIdentifierStart(expression[start]) {
			return "", 0, false
		}
		end := githubIdentifierEnd(expression, start)
		return expression[start:end], end, githubSecretName.MatchString(expression[start:end])
	}
	if index < len(expression) && expression[index] == '[' {
		start := githubSkipSpace(expression, index+1)
		if start == len(expression) || expression[start] != '\'' {
			return "", 0, false
		}
		end := githubExpressionStringEnd(expression, start)
		if end <= start+1 || expression[end-1] != '\'' {
			return "", 0, false
		}
		name := expression[start+1 : end-1]
		bracket := githubSkipSpace(expression, end)
		if bracket == len(expression) || expression[bracket] != ']' || !githubSecretName.MatchString(name) {
			return "", 0, false
		}
		return name, bracket + 1, true
	}
	return "", 0, false
}

func githubExpressionStringEnd(expression string, index int) int {
	for index++; index < len(expression); index++ {
		if expression[index] == '\'' {
			if index+1 < len(expression) && expression[index+1] == '\'' {
				index++
				continue
			}
			return index + 1
		}
	}
	return len(expression)
}

func githubIdentifierStart(character byte) bool {
	return character == '_' || ('a' <= character && character <= 'z') || ('A' <= character && character <= 'Z')
}

func githubIdentifierEnd(expression string, index int) int {
	for index < len(expression) && (githubIdentifierStart(expression[index]) || expression[index] == '-' ||
		('0' <= expression[index] && expression[index] <= '9')) {
		index++
	}
	return index
}

func githubSkipSpace(expression string, index int) int {
	for index < len(expression) && strings.ContainsRune(" \t\n\r", rune(expression[index])) {
		index++
	}
	return index
}

// githubExpressions returns the bodies of ${{ }} spans. A closing }} inside a
// single-quoted string literal does not end the span; an unterminated span is
// refused rather than treated as literal text.
func githubExpressions(value string) ([]string, error) {
	var expressions []string
	for {
		start := strings.Index(value, "${{")
		if start < 0 {
			return expressions, nil
		}
		value = value[start+3:]
		quoted, end := false, -1
		for index := 0; index < len(value) && end < 0; index++ {
			switch {
			case value[index] == '\'':
				quoted = !quoted
			case !quoted && strings.HasPrefix(value[index:], "}}"):
				end = index
			}
		}
		if end < 0 {
			return nil, e.New(e.CodeEngineCapability, "GitHub partition found an unterminated expression")
		}
		expressions = append(expressions, value[:end])
		value = value[end+2:]
	}
}

// Locate only the generated runner output. Other needs expressions still
// have to pass the ordinary partition admission check.
func partitionGitHubRunnerPin(job *yamlv3.Node, parents []string) (*yamlv3.Node, string) {
	owner := githubBootstrapID(githubYAMLValue(job, "runs-on"))
	steps := githubYAMLField(job, "steps")
	if steps != nil && slices.Contains(parents, owner) {
		for _, step := range steps.Content {
			pin := githubYAMLField(githubYAMLField(step, "env"), githubRunnerPinEnv)
			if pin != nil && pin.Value == githubRunnerPinExpression("needs"+githubIndex(owner)) {
				return pin, owner
			}
		}
	}
	return nil, ""
}

func projectGitHubPartitionJob(plan *Plan, id string, source *yamlv3.Node, parents []string, owners map[string]string, scheduling runir.Condition) (*yamlv3.Node, error) {
	job := githubInterfaceClone(source)
	githubYAMLRemove(job, "needs")
	condition := githubYAMLValue(job, "if")
	var preflightJobs []string
	ordinary := "${{ " + githubDispatchCondition(plan) + " }}"
	expectedCondition := ordinary
	if scheduling == runir.AfterCompletion {
		// Ordinary workers use their supplied prerequisites. Only completion
		// workers need the separate preflight-success predicate.
		var err error
		preflightJobs, err = githubImagePreflightJobs(plan)
		if err != nil {
			return nil, err
		}
		expectedCondition = githubCompletionCondition(plan, preflightJobs)
	}
	if (scheduling != runir.AfterSuccess && scheduling != runir.AfterCompletion) || condition != expectedCondition {
		return nil, e.New(e.CodeEngineCapability, "GitHub partition job %q has an unsupported scheduling condition", id)
	}
	// The exact generated scheduling expression is projected below; all other
	// needs-observing expressions still require rejection.
	githubYAMLRemove(job, "if")
	pin, owner := partitionGitHubRunnerPin(job, parents)
	if pin != nil {
		pin.Value = ""
	}
	// Needs-observing authored expressions need an exact context projection;
	// never silently evaluate them against the worker's empty local needs.
	encoded, err := encodeGitHubYAML(job)
	if err != nil {
		return nil, err
	}
	if githubNeedsWord.Match(encoded) {
		return nil, e.New(e.CodeEngineCapability, "GitHub partition job %q observes an unprojected needs context", id)
	}
	if pin != nil {
		source := "fromJSON(inputs.dependencies)" + githubIndex(owner)
		if owners != nil {
			source = githubPartitionResultExpression(owner, owners)
		}
		pin.Value = githubRunnerPinExpression(source)
	}
	guard := "always() && " + githubDispatchCondition(plan)
	required := preflightJobs
	if scheduling == runir.AfterSuccess {
		guard = "!cancelled() && " + githubDispatchCondition(plan)
		required = parents
	}
	for _, parent := range required {
		result := "fromJSON(inputs.dependencies)" + githubIndex(parent)
		if owners != nil {
			result = githubPartitionResultExpression(parent, owners)
		}
		guard += " && " + result + ".result == 'success'"
	}
	githubYAMLSet(job, "if", githubYAMLString("${{ "+guard+" }}"))
	return job, nil
}
