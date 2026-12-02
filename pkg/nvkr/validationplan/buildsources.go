// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package validationplan

import (
	"reflect"
	"slices"
	"sort"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/factory"
)

// planSources lists the sources the Plan built from, read from each build's
// resolved components. A component built from source records the repository,
// tag, commit and tree hash its pin resolved, and the Plan carries them.
func planSources(plan *factory.Plan) ([]BuiltSource, error) {
	if plan == nil {
		return nil, e.New(e.CodeProvenanceMissing, "the release build carries no Plan")
	}
	sources, err := sourcesOfBuilds(plan.Builds)
	if err != nil {
		return nil, err
	}
	if len(sources) == 0 {
		return nil, e.New(e.CodeProvenanceMissing, "the release Plan built no component from a pinned source")
	}
	return sources, nil
}

// outputSources lists, for each output, the sources its own build resolved. The
// same component can resolve to another source in a sibling output's build, such
// as a variant that overlays a different pin, so a caller that wants the source
// of an output's component has to read it from that output's build and not from
// the union. Every output the Plan lists has an entry, and an output built from
// no source has an empty one, so a caller can tell an output the Plan does not
// list from one built from nothing. It fails when an output names a build the
// Plan does not contain.
func outputSources(plan *factory.Plan) (map[string][]BuiltSource, error) {
	if plan == nil {
		return nil, e.New(e.CodeProvenanceMissing, "the release build carries no Plan")
	}
	byDigest := make(map[string]factory.BuildPlan, len(plan.Builds))
	for _, build := range plan.Builds {
		if prior, ok := byDigest[build.BuildDigest]; ok {
			same, err := samePlanSources(prior, build)
			if err != nil {
				return nil, err
			}
			if !same {
				return nil, e.New(e.CodeVerifyFailed, "the release Plan has two builds with digest %s that resolve different sources", build.BuildDigest)
			}
		}
		byDigest[build.BuildDigest] = build
	}
	out := make(map[string][]BuiltSource, len(plan.LifecycleOutputs))
	for _, output := range plan.LifecycleOutputs {
		// An ordinary output has one build, named by its build digest. An image
		// index is an aggregate whose own digest names no build, so its builds
		// are its children's, one for each platform.
		var digests []string
		if output.ImageIndex != nil {
			for _, child := range output.ImageIndex.Children {
				digests = append(digests, child.BuildDigest)
			}
		} else {
			digests = append(digests, output.BuildDigest)
		}
		if len(digests) == 0 {
			return nil, e.New(e.CodeVerifyFailed, "the release Plan lists output %q with no build", output.Name)
		}
		builds := make([]factory.BuildPlan, 0, len(digests))
		for _, digest := range digests {
			build, ok := byDigest[digest]
			if !ok {
				return nil, e.New(e.CodeVerifyFailed, "the release Plan lists output %q with build %s, which it does not contain", output.Name, digest)
			}
			builds = append(builds, build)
		}
		sources, err := sourcesOfBuilds(builds)
		if err != nil {
			return nil, err
		}
		out[output.Name] = sources
	}
	return out, nil
}

// samePlanSources reports whether two builds resolve the same sources. A build
// digest covers a source's commit and tree and not its tag, so two builds can
// share a digest and still record different tags.
func samePlanSources(a, b factory.BuildPlan) (bool, error) {
	sourcesA, err := sourcesOfBuilds([]factory.BuildPlan{a})
	if err != nil {
		return false, err
	}
	sourcesB, err := sourcesOfBuilds([]factory.BuildPlan{b})
	if err != nil {
		return false, err
	}
	return reflect.DeepEqual(sourcesA, sourcesB), nil
}

// sourcesOfBuilds groups the components the builds resolved from source by the
// repository, tag, commit and tree hash each resolved to. It fails on two tree
// hashes for one repository and commit.
func sourcesOfBuilds(builds []factory.BuildPlan) ([]BuiltSource, error) {
	type key struct{ repo, tag, commit, tree string }
	found := map[key]*BuiltSource{}
	treeFor := map[[2]string]string{}
	for _, build := range builds {
		for _, named := range build.ResolvedComponents {
			c := named.Component
			if !c.FromSource || c.Repo == "" || c.Commit == "" {
				continue
			}
			if previous, ok := treeFor[[2]string{c.Repo, c.Commit}]; ok && previous != c.TreeHash {
				return nil, e.New(e.CodeVerifyFailed, "the release Plan pins %s at %s with two tree hashes", c.Repo, c.Commit)
			}
			treeFor[[2]string{c.Repo, c.Commit}] = c.TreeHash
			k := key{c.Repo, c.Tag, c.Commit, c.TreeHash}
			entry, ok := found[k]
			if !ok {
				entry = &BuiltSource{Repo: c.Repo, Tag: c.Tag, Commit: c.Commit, TreeHash: c.TreeHash}
				found[k] = entry
			}
			if !slices.Contains(entry.Components, named.Name) {
				entry.Components = append(entry.Components, named.Name)
			}
		}
	}
	sources := make([]BuiltSource, 0, len(found))
	for _, entry := range found {
		sort.Strings(entry.Components)
		sources = append(sources, *entry)
	}
	sort.Slice(sources, func(i, j int) bool {
		a, b := sources[i], sources[j]
		if a.Repo != b.Repo {
			return a.Repo < b.Repo
		}
		if a.Commit != b.Commit {
			return a.Commit < b.Commit
		}
		return a.Tag < b.Tag
	})
	return sources, nil
}
