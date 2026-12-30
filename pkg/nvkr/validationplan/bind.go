// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package validationplan

import (
	"net/url"
	"slices"
	"strings"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

// RepositoryKey names a repository so that its equivalent spellings compare
// equal. A release records the same repository with and without a trailing
// ".git" across its outputs, so the key drops that suffix, any trailing slash,
// and the case of the scheme and host. Credentials are dropped as well, because
// they do not identify a repository. A local path is compared as written.
func RepositoryKey(repo string) string {
	parsed, err := url.Parse(repo)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return repo
	}
	parsed.User = nil
	parsed.Scheme = strings.ToLower(parsed.Scheme)
	parsed.Host = strings.ToLower(parsed.Host)
	parsed.Path = strings.TrimSuffix(strings.TrimRight(parsed.Path, "/"), ".git")
	return parsed.String()
}

// checkReleaseBinding compares what a planner reports against the release it was
// given. A component marked as taken from the release must name one output of
// that release by reference or by payload digest, carry that output's payload
// digest and carry a version the output's sources record. A test origin must be
// a source the release records. A planner that pairs one output's reference with
// another's version or digest, or names bytes the release does not hold, fails.
// A URL stays allowed, because the payload digest it is checked against is the
// output's.
func checkReleaseBinding(release Release, t Target) error {
	for _, name := range sortedKeys(t.Inputs.Components) {
		c := t.Inputs.Components[name]
		if c.Origin != OriginRelease {
			continue
		}
		if err := checkReleaseComponent(release, t.ID, name, c); err != nil {
			return err
		}
	}
	return checkReleaseOrigin(release, t)
}

func checkReleaseComponent(release Release, target, name string, c Component) error {
	if c.Reference == "" && c.PayloadDigest == "" {
		// Nothing names an output, such as a version read from a source's tag.
		// The version must still be one the release records.
		if c.Version == "" || releaseRecordsVersion(release, c.Version) {
			return nil
		}
		return e.New(e.CodeVerifyFailed, "validation target %q component %q carries version %q, which no output or source of the release records", target, name, c.Version)
	}
	out, count := matchingOutput(release, c)
	if count != 1 {
		return e.New(e.CodeVerifyFailed, "validation target %q component %q takes its reference or payload digest from the release, but %d outputs of the release match it", target, name, count)
	}
	// The component carries the output's payload digest, or none when the output
	// records none, so a component cannot leave out the check on the bytes.
	if c.PayloadDigest != out.PayloadDigest {
		return e.New(e.CodeVerifyFailed, "validation target %q component %q carries payload digest %s, and output %q of the release has %q", target, name, c.PayloadDigest, out.Name, out.PayloadDigest)
	}
	if c.Version != "" && !slices.Contains(outputVersions(out), c.Version) {
		return e.New(e.CodeVerifyFailed, "validation target %q component %q carries version %q, which the sources of output %q do not record", target, name, c.Version, out.Name)
	}
	return nil
}

// matchingOutput returns the output of the release that the component's
// reference, or its payload digest when it has no reference, names, and how many
// outputs match.
func matchingOutput(release Release, c Component) (match Output, count int) {
	for _, out := range release.Outputs {
		switch {
		case c.Reference != "" && out.Reference == c.Reference,
			c.Reference == "" && c.PayloadDigest != "" && out.PayloadDigest == c.PayloadDigest:
			match = out
			count++
		}
	}
	return match, count
}

// releaseRecordsVersion reports whether any output or source of the release
// records the version.
func releaseRecordsVersion(release Release, version string) bool {
	for _, out := range release.Outputs {
		if slices.Contains(outputVersions(out), version) {
			return true
		}
	}
	for _, source := range release.Sources {
		if source.Tag != "" && catalog.StripTagPrefix(source.Tag) == version {
			return true
		}
	}
	return false
}

// outputVersions are the versions a suite can take for an output: the module tag
// of each source that built it.
func outputVersions(out Output) []string {
	var versions []string
	add := func(tag string) {
		if tag != "" {
			versions = append(versions, catalog.StripTagPrefix(tag))
		}
	}
	add(out.Version)
	for _, source := range out.Sources {
		add(source.Tag)
	}
	for _, tag := range out.ComponentVersions {
		add(tag)
	}
	return versions
}

func checkReleaseOrigin(release Release, t Target) error {
	o := t.Inputs.TestOrigin
	if o == nil {
		return nil
	}
	sources := slices.Clone(release.Sources)
	for _, out := range release.Outputs {
		sources = append(sources, out.Sources...)
	}
	// A named release component limits the sources to those that built it, so a
	// planner cannot pair one component with the source of another.
	if c, ok := t.Inputs.Components[o.Component]; ok && o.Component != "" && c.Origin == OriginRelease {
		var ambiguous bool
		if sources, ambiguous = componentSources(release, c); ambiguous {
			return e.New(e.CodeVerifyFailed, "validation target %q takes its tests from component %q, whose version %q the release records with different sources, so no source can be held to the component%s", t.ID, o.Component, c.Version, ambiguityAdvice(release, c.Version))
		}
	}
	for _, s := range sources {
		if s.Commit == o.Commit && s.TreeHash == o.TreeHash && RepositoryKey(s.Repo) == RepositoryKey(o.Repo) && (o.Tag == "" || o.Tag == s.Tag) {
			return nil
		}
	}
	return e.New(e.CodeVerifyFailed, "validation target %q takes its tests from commit %s of %s, which no source the release records for %s matches", t.ID, o.Commit, RepositoryKey(o.Repo), originScope(o))
}

// componentSources returns the sources that built what a release component
// names: the output its reference or payload digest names, or else the sources
// of the outputs and the release that record its version. A version alone does
// not say which output built the component, so when what records it holds
// sources that differ, the result is ambiguous and carries none. A component
// that names nothing has no source either.
func componentSources(release Release, c Component) (sources []BuiltSource, ambiguous bool) {
	if c.Reference != "" || c.PayloadDigest != "" {
		if out, count := matchingOutput(release, c); count == 1 {
			return out.Sources, false
		}
		return nil, false
	}
	if c.Version == "" {
		return nil, false
	}
	for _, out := range release.Outputs {
		if slices.Contains(outputVersions(out), c.Version) {
			sources = append(sources, out.Sources...)
		}
	}
	for _, source := range release.Sources {
		if source.Tag != "" && catalog.StripTagPrefix(source.Tag) == c.Version {
			sources = append(sources, source)
		}
	}
	type identity struct{ repo, commit, tree string }
	distinct := map[identity]bool{}
	for _, source := range sources {
		distinct[identity{RepositoryKey(source.Repo), source.Commit, source.TreeHash}] = true
	}
	if len(distinct) > 1 {
		return nil, true
	}
	return sources, false
}

// ambiguityAdvice says how a planner can resolve a version whose recorded
// sources differ. Naming an output helps only when an output that records the
// version carries sources to bind, and naming it by reference always names one
// output where a payload digest that outputs share may not. An output with none leaves nothing to bind,
// so when only the release's own sources can supply one, they conflict with each
// other and no output can be named.
func ambiguityAdvice(release Release, version string) string {
	for _, out := range release.Outputs {
		if len(out.Sources) > 0 && slices.Contains(outputVersions(out), version) {
			return ". Name the output that built it by reference"
		}
	}
	return ", and no output that records it carries sources, so the release's own sources conflict with each other and naming an output cannot resolve it"
}

func originScope(o *TestOrigin) string {
	if o.Component != "" {
		return "component " + o.Component
	}
	return "the release"
}

func sortedKeys(m map[string]Component) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
