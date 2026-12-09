// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cicontract

import (
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

// The quick E2E runs on branch pushes and manual dispatch. Merge queue
// branches already run the queue's required checks, so they are skipped.
func TestE2EQuickSkipsOnlyMergeQueueBranches(t *testing.T) {
	raw, err := os.ReadFile("../../.github/workflows/e2e-quick.yml")
	if err != nil {
		t.Fatal(err)
	}
	// YAML 1.2 reads the unquoted on key as a string, not a boolean.
	var workflow struct {
		On map[string]*struct {
			Branches       []string `yaml:"branches"`
			BranchesIgnore []string `yaml:"branches-ignore"`
			Tags           []string `yaml:"tags"`
			TagsIgnore     []string `yaml:"tags-ignore"`
			Paths          []string `yaml:"paths"`
			PathsIgnore    []string `yaml:"paths-ignore"`
		} `yaml:"on"`
	}
	if err := yaml.Unmarshal(raw, &workflow); err != nil {
		t.Fatal(err)
	}
	events := slices.Sorted(maps.Keys(workflow.On))
	if !slices.Equal(events, []string{"push", "workflow_dispatch"}) {
		t.Fatalf("quick E2E events = %v, want push and workflow_dispatch", events)
	}
	push := workflow.On["push"]
	if push == nil || !slices.Equal(push.BranchesIgnore, []string{"gh-readonly-queue/**"}) ||
		len(push.Branches)+len(push.Tags)+len(push.TagsIgnore)+len(push.Paths)+len(push.PathsIgnore) != 0 {
		t.Fatal("quick E2E push trigger must ignore only gh-readonly-queue/** branches")
	}
	for branch, want := range map[string]bool{
		"main":                                  true,
		"fix/766-e2e-quick-merge-queue":         true,
		"feature/nested/deep-branch":            true,
		"gh-readonly-queue":                     true,
		"not-gh-readonly-queue/main/pr-1":       true,
		"gh-readonly-queue/main/pr-776-60088ee": false,
	} {
		if got := !slices.ContainsFunc(push.BranchesIgnore, func(pattern string) bool { return githubBranchGlob(pattern).MatchString(branch) }); got != want {
			t.Errorf("push to %q runs quick E2E = %t, want %t", branch, got, want)
		}
	}
}

// githubBranchGlob covers the filter characters these workflows use:
// "**" matches any characters and "*" matches any except "/".
func githubBranchGlob(pattern string) *regexp.Regexp {
	var expression strings.Builder
	expression.WriteString("^")
	for index := 0; index < len(pattern); index++ {
		switch {
		case strings.HasPrefix(pattern[index:], "**"):
			expression.WriteString(".*")
			index++
		case pattern[index] == '*':
			expression.WriteString("[^/]*")
		default:
			expression.WriteString(regexp.QuoteMeta(pattern[index : index+1]))
		}
	}
	expression.WriteString("$")
	return regexp.MustCompile(expression.String())
}
