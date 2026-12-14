// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package validationplan

import (
	"slices"
	"sort"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/lifecycle"
)

// planSources lists every source the release's outputs were built from, grouped
// by the repository, tag, commit and tree hash each component resolved to. It
// fails when no output was built from a source, and when one repository and
// commit has two tree hashes anywhere in the release.
func planSources(outputs []lifecycle.PublishedOutput) ([]BuiltSource, error) {
	var all []lifecycle.PublishedSource
	for _, o := range outputs {
		all = append(all, o.Sources...)
	}
	sources, err := groupSources(all)
	if err != nil {
		return nil, err
	}
	if len(sources) == 0 {
		return nil, e.New(e.CodeProvenanceMissing, "the release built no component from a pinned source")
	}
	return sources, nil
}

// outputSources lists, for each output, the sources its own SBOMs record. The
// same component can resolve to another source in a sibling output, such as a
// variant that overlays a different pin, so a caller that wants the source of an
// output's component has to read it from that output and not from the union.
// Every output has an entry, and an output built from no source has an empty
// one, so a caller can tell an output the release does not list from one built
// from nothing.
func outputSources(outputs []lifecycle.PublishedOutput) (map[string][]BuiltSource, error) {
	out := make(map[string][]BuiltSource, len(outputs))
	for _, o := range outputs {
		sources, err := groupSources(o.Sources)
		if err != nil {
			return nil, err
		}
		out[o.Name] = sources
	}
	return out, nil
}

// groupSources groups components by the platform, repository, tag, commit and
// tree hash each resolved to, sorted by repository, commit, tag and platform. It fails on two tree
// hashes for one repository and commit.
func groupSources(listed []lifecycle.PublishedSource) ([]BuiltSource, error) {
	type key struct{ platform, repo, tag, commit, tree string }
	found := map[key]*BuiltSource{}
	treeFor := map[[2]string]string{}
	for _, s := range listed {
		if previous, ok := treeFor[[2]string{s.Repo, s.Commit}]; ok && previous != s.TreeHash {
			return nil, e.New(e.CodeVerifyFailed, "the release records %s at %s with two tree hashes", s.Repo, s.Commit)
		}
		treeFor[[2]string{s.Repo, s.Commit}] = s.TreeHash
		k := key{s.Platform, s.Repo, s.Tag, s.Commit, s.TreeHash}
		entry, ok := found[k]
		if !ok {
			entry = &BuiltSource{Platform: s.Platform, Repo: s.Repo, Tag: s.Tag, Commit: s.Commit, TreeHash: s.TreeHash}
			found[k] = entry
		}
		if !slices.Contains(entry.Components, s.Component) {
			entry.Components = append(entry.Components, s.Component)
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
		if a.Tag != b.Tag {
			return a.Tag < b.Tag
		}
		return a.Platform < b.Platform
	})
	return sources, nil
}
