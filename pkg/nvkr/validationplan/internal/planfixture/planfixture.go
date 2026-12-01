// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package planfixture builds the smallest build Plan that resolves given
// sources, so a test can describe a release by what built it without compiling
// a Definition.
package planfixture

import (
	"fmt"
	"sort"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/factory"
)

// Source is one repository at an exact commit, with the components built from it.
type Source struct {
	Repo       string
	Commit     string
	TreeHash   string
	Tag        string
	Components []string
}

// Plan returns a Plan with one build for each named output, resolving exactly
// that output's sources, and one build with no output for each extra source. The
// outputs are published in name order, and each build has its own digest.
func Plan(outputs map[string][]Source, extra ...Source) *factory.Plan {
	names := make([]string, 0, len(outputs))
	for name := range outputs {
		names = append(names, name)
	}
	sort.Strings(names)
	plan := &factory.Plan{}
	add := func(sources []Source) string {
		digest := fmt.Sprintf("sha256:%064x", len(plan.Builds)+1)
		build := factory.BuildPlan{BuildDigest: digest}
		for _, s := range sources {
			for _, name := range s.Components {
				build.ResolvedComponents = append(build.ResolvedComponents, catalog.NamedComponent{
					Name: name,
					Component: catalog.Component{
						FromSource: true, Repo: s.Repo, Tag: s.Tag, Commit: s.Commit, TreeHash: s.TreeHash,
					},
				})
			}
		}
		plan.Builds = append(plan.Builds, build)
		return digest
	}
	for _, name := range names {
		plan.LifecycleOutputs = append(plan.LifecycleOutputs, factory.LifecycleOutputPlan{Name: name, BuildDigest: add(outputs[name])})
	}
	for _, s := range extra {
		add([]Source{s})
	}
	return plan
}
