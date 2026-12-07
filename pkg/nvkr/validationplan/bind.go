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
		return nil
	}
	var matches []Output
	for _, out := range release.Outputs {
		switch {
		case c.Reference != "" && out.Reference == c.Reference:
			matches = append(matches, out)
		case c.Reference == "" && c.PayloadDigest != "" && out.PayloadDigest == c.PayloadDigest:
			matches = append(matches, out)
		}
	}
	if len(matches) != 1 {
		return e.New(e.CodeVerifyFailed, "validation target %q component %q takes its reference or payload digest from the release, but %d outputs of the release match it", target, name, len(matches))
	}
	out := matches[0]
	if c.PayloadDigest != "" && c.PayloadDigest != out.PayloadDigest {
		return e.New(e.CodeVerifyFailed, "validation target %q component %q carries payload digest %s, and output %q of the release has %q", target, name, c.PayloadDigest, out.Name, out.PayloadDigest)
	}
	if c.Version != "" && !slices.Contains(outputVersions(out), c.Version) {
		return e.New(e.CodeVerifyFailed, "validation target %q component %q carries version %q, which the sources of output %q do not record", target, name, c.Version, out.Name)
	}
	return nil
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
	for _, s := range sources {
		if s.Commit == o.Commit && s.TreeHash == o.TreeHash && RepositoryKey(s.Repo) == RepositoryKey(o.Repo) && (o.Tag == "" || o.Tag == s.Tag) {
			return nil
		}
	}
	return e.New(e.CodeVerifyFailed, "validation target %q takes its tests from commit %s of %s, which no source the release records matches", t.ID, o.Commit, RepositoryKey(o.Repo))
}

func sortedKeys(m map[string]Component) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
