// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nvkequalify

import (
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/dsx-ai-factory/nvke/release/pkg/qualification"
	"github.com/dsx-ai-factory/nvke/release/pkg/resolve"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/validationplan"
)

// Strategy names a registry uses for components the authenticated release
// supplies.
const (
	// StrategyVersion resolves a version to the version of one output of the
	// release, which is the tag of the source that built it, or to the
	// release's own digest when no output is named.
	StrategyVersion = "nvkrReleaseVersion"

	// StrategyLocation resolves a location to the reference of one output.
	StrategyLocation = "nvkrReleaseLocation"

	// StrategyDeclared resolves a version to what the subject declares for it,
	// either a constraint or a value. It reads nothing, so it cannot say whether
	// the declaration matches what the release contains.
	StrategyDeclared = "nvkrDeclared"

	// StrategySourceRef resolves a version to the tag of the source that built
	// one component of a release output, and the ref to that source's commit.
	// NVKE's strategies that read files at a ref take it from this, so they read
	// what the release was built from.
	StrategySourceRef = "nvkrSourceRef"
)

const (
	// withOutput names a release output. The version, location and source ref
	// strategies take it.
	withOutput = "output"

	// withPlatform requires that the output contain the requested native child.
	// The location remains the aggregate reference for an index.
	withPlatform = "platform"

	// withVersionComponent names the component of the output whose source tag is
	// the version the suite takes for it. Only the location strategy takes it,
	// for an output such as a node image whose components come from sources at
	// different tags. A location answers no version, so the planner reads the
	// tag from the release itself.
	withVersionComponent = "versionComponent"

	// withBase and withPath place the output on the artifact CDN. NVKE's loader
	// replaces a source the entry names with its base.
	withBase = "base"
	withPath = "path"

	// withComponent names the build component of the output the source ref
	// strategy reads the source of.
	withComponent = "component"
)

// strategies returns the two strategies, built over one authenticated release.
func strategies(release validationplan.Release) qualification.Strategies {
	return qualification.Strategies{
		Version: map[string]qualification.VersionFactory{
			StrategyDeclared: func(with map[string]string, _ string) (resolve.Resolver, error) {
				if err := checkDeclaredTable(with); err != nil {
					return nil, err
				}
				return declaredResolver{table: with}, nil
			},
			StrategySourceRef: func(with map[string]string, _ string) (resolve.Resolver, error) {
				output, component, err := sourceRefWith(with)
				if err != nil {
					return nil, err
				}
				found, err := release.Output(output)
				if err != nil {
					return nil, err
				}
				if !slices.Contains(found.Components, component) {
					return nil, fmt.Errorf("output %q has no component %q", output, component)
				}
				return sourceRefResolver{sources: found.Sources, component: component}, nil
			},
			StrategyVersion: func(with map[string]string, _ string) (resolve.Resolver, error) {
				output, err := outputOf(with)
				if err != nil {
					return nil, err
				}
				if output != "" {
					if _, err := release.Output(output); err != nil {
						return nil, err
					}
				}
				return versionResolver{release: release, output: output}, nil
			},
		},
		Location: map[string]qualification.LocationFactory{
			StrategyLocation: func(with map[string]string, _ resolve.Options) (resolve.Resolver, error) {
				cfg, err := locationWith(with)
				if err != nil {
					return nil, err
				}
				if cfg.output == "" {
					return nil, fmt.Errorf("strategy %s needs %q in with", StrategyLocation, withOutput)
				}
				found, err := release.Output(cfg.output)
				if err != nil {
					return nil, err
				}
				if cfg.platform != "" && (found.Platform != "" && len(found.Platforms) != 0 || found.Platform != cfg.platform && !slices.Contains(found.Platforms, cfg.platform)) {
					return nil, fmt.Errorf("output %q does not contain requested platform %q", cfg.output, cfg.platform)
				}
				if cfg.versionComponent != "" && found.ComponentVersions[cfg.versionComponent] == "" {
					return nil, fmt.Errorf("output %q has no component %q built from a tagged source", cfg.output, cfg.versionComponent)
				}
				if cfg.path != "" && cfg.base == "" {
					return nil, fmt.Errorf("strategy %s takes %q only with a CDN source", StrategyLocation, withPath)
				}
				var cdn string
				if cfg.base != "" {
					if cdn, err = cdnURL(cfg, found); err != nil {
						return nil, err
					}
				}
				return locationResolver{release: release, output: cfg.output, cdn: cdn}, nil
			},
		},
	}
}

// sourceRefWith reads the keys the source ref strategy takes and rejects any
// other, and requires both.
func sourceRefWith(with map[string]string) (output, component string, err error) {
	for k := range with {
		if k != withOutput && k != withComponent {
			return "", "", fmt.Errorf("strategy %s takes only %q and %q in with, not %q", StrategySourceRef, withOutput, withComponent, k)
		}
	}
	if with[withOutput] == "" || with[withComponent] == "" {
		return "", "", fmt.Errorf("strategy %s needs %q and %q in with", StrategySourceRef, withOutput, withComponent)
	}
	return with[withOutput], with[withComponent], nil
}

// locationConfig is what a registry entry's with block says about a location.
type locationConfig struct {
	output           string
	platform         string
	versionComponent string

	// base and path place a node image on the artifact CDN. base is the
	// registry source the entry names, which NVKE's loader copies into with.
	base string
	path string
}

// locationWith reads the keys the location strategy takes and rejects any other.
func locationWith(with map[string]string) (locationConfig, error) {
	var unknown []string
	for k := range with {
		switch k {
		case withOutput, withPlatform, withVersionComponent, withBase, withPath:
		default:
			unknown = append(unknown, k)
		}
	}
	if len(unknown) > 0 {
		sort.Strings(unknown)
		return locationConfig{}, fmt.Errorf("strategy %s takes only %q, %q, %q, %q and %q in with, not %s", StrategyLocation, withOutput, withPlatform, withVersionComponent, withBase, withPath, strings.Join(unknown, ", "))
	}
	if platform, present := with[withPlatform]; present && platform != "linux/amd64" && platform != "linux/arm64" {
		return locationConfig{}, fmt.Errorf("strategy %s requires an explicit supported Linux platform", StrategyLocation)
	}
	return locationConfig{output: with[withOutput], platform: with[withPlatform], versionComponent: with[withVersionComponent], base: with[withBase], path: with[withPath]}, nil
}

// cdnURL is where the artifact CDN is assumed to hold a node image. It is the
// base, an optional path, and the raw payload digest of the bytes under
// blobs/sha256, which is the key object-store publication gives a payload. It
// asserts only that the image was published at that key. It checks no object,
// and the sha256 a plan carries is what authenticates the bytes a job fetches.
func cdnURL(cfg locationConfig, output validationplan.Output) (string, error) {
	hex, ok := strings.CutPrefix(output.PayloadDigest, "sha256:")
	if !ok || len(hex) != 64 {
		return "", fmt.Errorf("output %q carries no raw payload digest, so its CDN key cannot be derived", output.Name)
	}
	parts := []string{strings.TrimSuffix(cfg.base, "/")}
	if p := strings.Trim(cfg.path, "/"); p != "" {
		for _, segment := range strings.Split(p, "/") {
			decoded, err := url.PathUnescape(segment)
			if err != nil || segment == "" || decoded == "." || decoded == ".." || strings.Contains(decoded, "/") {
				return "", fmt.Errorf("the CDN path of %q has a segment that is empty, a dot segment or an encoded separator", output.Name)
			}
		}
		parts = append(parts, p)
	}
	parts = append(parts, "blobs", "sha256", hex)
	built := strings.Join(parts, "/")
	if !servedURL(built) {
		return "", fmt.Errorf("the CDN location %q is not an https URL", built)
	}
	return built, nil
}

// outputOf rejects any key but withOutput, so a misspelling cannot read as an
// omission. An output the entry names with an empty value is refused as well,
// because it would read as the release itself while the entry means an output.
func outputOf(with map[string]string) (string, error) {
	if value, named := with[withOutput]; named && value == "" {
		return "", fmt.Errorf("%q is named in with and is empty, which names no output", withOutput)
	}
	var unknown []string
	for k := range with {
		if k != withOutput {
			unknown = append(unknown, k)
		}
	}
	if len(unknown) > 0 {
		sort.Strings(unknown)
		return "", fmt.Errorf("the release strategies take only %q in with, not %s", withOutput, strings.Join(unknown, ", "))
	}
	return with[withOutput], nil
}

// servedURL reports whether an override is the https URL a copy of an output is
// served at.
func servedURL(override string) bool {
	parsed, err := url.Parse(override)
	// A copy of an image is fetched from a host, and an object URL carries no
	// credentials, query or fragment. A query could hold a signed token, which a
	// plan would then print.
	return err == nil && parsed.Scheme == "https" && parsed.Hostname() != "" &&
		parsed.User == nil && parsed.RawQuery == "" && parsed.Fragment == ""
}

// versionResolver answers a version from the authenticated release. The release
// is the source of truth, so a person's override is refused and never
// substituted for what was authenticated.
type versionResolver struct {
	release validationplan.Release
	output  string
}

// moduleTag is the version a suite is given for a release component: the source
// tag with the module prefix of a monorepo removed and the leading v kept, such
// as v0.23.0 for cli/v0.23.0. It is the rendering NVKR stamps into a build as
// the component's own version, and a suite that compares what a component
// reports with what it was given needs that spelling and not the normalized one
// that drops the v. The test origin keeps the exact tag.
func moduleTag(tag string) string { return catalog.StripTagPrefix(tag) }

func (r versionResolver) Resolve(inputs map[string]string) (map[string]string, error) {
	if inputs[resolve.InputOverrideKey] != "" {
		return nil, fmt.Errorf("the release is authenticated, so a version it supplies cannot be overridden")
	}
	if r.output == "" {
		_, digest, _ := strings.Cut(r.release.Reference, "@")
		if digest == "" {
			return nil, fmt.Errorf("the release reference %q carries no digest", r.release.Reference)
		}
		return map[string]string{resolve.ResultVersionKey: digest}, nil
	}
	output, err := r.release.Output(r.output)
	if err != nil {
		return nil, err
	}
	if output.Version == "" {
		return nil, fmt.Errorf("output %q has no single source version, so the suite has no version to take for it", r.output)
	}
	return map[string]string{resolve.ResultVersionKey: moduleTag(output.Version)}, nil
}

// locationResolver answers where an output of the release is. An override
// names the https URL a copy of that output is served at, such as the node
// image a run publishes where hardware can boot it, and nothing else. NVKE
// hands an override to the version half when an entry has both, so only an
// entry with no version half can be served this way.
type locationResolver struct {
	release validationplan.Release
	output  string

	// cdn is where the artifact CDN is assumed to hold the output. It is empty
	// when the entry names no CDN source, and the location is then the output's
	// reference.
	cdn string
}

func (r locationResolver) Resolve(inputs map[string]string) (map[string]string, error) {
	if served := inputs[resolve.InputOverrideKey]; served != "" {
		if !servedURL(served) {
			// The value is not echoed, because a rejected one may hold credentials.
			return nil, fmt.Errorf("a location override for %s must be an https URL with a host and no credentials, query or fragment", r.output)
		}
		return map[string]string{resolve.ResultURLKey: served}, nil
	}
	if r.cdn != "" {
		return map[string]string{resolve.ResultURLKey: r.cdn}, nil
	}
	output, err := r.release.Output(r.output)
	if err != nil {
		return nil, err
	}
	return map[string]string{resolve.ResultURLKey: output.Reference}, nil
}

// sourceRefResolver answers the tag and commit of the one source that built a
// component, from the SBOMs the release records. A person's override is refused,
// as it is for any value the release supplies.
type sourceRefResolver struct {
	// sources are the ones the output's own build resolved.
	sources   []validationplan.BuiltSource
	component string
}

func (r sourceRefResolver) Resolve(inputs map[string]string) (map[string]string, error) {
	if inputs[resolve.InputOverrideKey] != "" {
		return nil, fmt.Errorf("the release is authenticated, so a source it records cannot be overridden")
	}
	found := map[[3]string]validationplan.BuiltSource{}
	for _, source := range r.sources {
		if slices.Contains(source.Components, r.component) {
			found[[3]string{repoKey(source.Repo), source.Commit, source.Tag}] = source
		}
	}
	if len(found) != 1 {
		return nil, fmt.Errorf("component %q was built from %d sources, and a ref needs exactly one", r.component, len(found))
	}
	for _, source := range found {
		if source.Tag == "" || source.Commit == "" {
			return nil, fmt.Errorf("the source of component %q records no tag and commit", r.component)
		}
		return map[string]string{resolve.ResultVersionKey: moduleTag(source.Tag), resolve.ResultRefKey: source.Commit}, nil
	}
	return nil, nil
}

// declaredResolver answers a version from what the subject declares. With no
// table, a constraint or a value is the answer as written. With a table, the
// subject's constraint is looked up in it, which turns a minor into the exact
// version a reviewer wrote beside it. One of them is required, because a version
// nobody declared would be a guess. A person's override replaces the answer, as
// it does for a pin read from a file.
type declaredResolver struct {
	// table maps a constraint to the exact version declared for it.
	table map[string]string
}

var (
	constraintPattern = regexp.MustCompile(`^[0-9]+(\.[0-9]+){0,2}$`)
	exactPattern      = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)
)

// checkDeclaredTable rejects a table whose key is not a version prefix, whose
// value is not an exact version without a leading v, or whose value is not under
// its own key. A table that disagrees with itself would plan a version for a
// constraint it does not match.
func checkDeclaredTable(table map[string]string) error {
	for constraint, version := range table {
		if !constraintPattern.MatchString(constraint) {
			return fmt.Errorf("%s declares %q for %q, but a key must be a version prefix such as 1.36", StrategyDeclared, version, constraint)
		}
		if !exactPattern.MatchString(version) {
			return fmt.Errorf("%s declares %q for %q, but a value must be an exact version such as 1.36.3 with no leading v", StrategyDeclared, version, constraint)
		}
		if version != constraint && !strings.HasPrefix(version, constraint+".") {
			return fmt.Errorf("%s declares %q for %q, which does not match", StrategyDeclared, version, constraint)
		}
	}
	return nil
}

func (r declaredResolver) Resolve(inputs map[string]string) (map[string]string, error) {
	if override := inputs[resolve.InputOverrideKey]; override != "" {
		return map[string]string{resolve.ResultVersionKey: override}, nil
	}
	if err := r.Validate(inputs); err != nil {
		return nil, err
	}
	if len(r.table) > 0 {
		constraint := inputs[resolve.InputConstraintKey]
		version, ok := r.table[constraint]
		if !ok {
			return nil, fmt.Errorf("%s declares no version for %s, only %s", StrategyDeclared, constraint, declaredKeys(r.table))
		}
		return map[string]string{resolve.ResultVersionKey: version}, nil
	}
	declared := inputs[resolve.InputConstraintKey]
	if declared == "" {
		declared = inputs[resolve.InputValueKey]
	}
	return map[string]string{resolve.ResultVersionKey: declared}, nil
}

// Validate rejects a declaration this strategy cannot answer, before any plan is
// made. With a table it takes a constraint and no value. Without one it takes a
// constraint or a value, and exactly one.
func (r declaredResolver) Validate(inputs map[string]string) error {
	if inputs[resolve.InputReleasesKey] != "" {
		return fmt.Errorf("%s takes no %s", StrategyDeclared, resolve.InputReleasesKey)
	}
	constraint, value := inputs[resolve.InputConstraintKey], inputs[resolve.InputValueKey]
	if len(r.table) > 0 {
		if value != "" {
			return fmt.Errorf("%s with a table takes a %s, not a %s", StrategyDeclared, resolve.InputConstraintKey, resolve.InputValueKey)
		}
		if constraint == "" {
			return fmt.Errorf("%s with a table needs a %s declared", StrategyDeclared, resolve.InputConstraintKey)
		}
		return nil
	}
	switch {
	case constraint != "" && value != "":
		return fmt.Errorf("%s takes a %s or a %s, not both", StrategyDeclared, resolve.InputConstraintKey, resolve.InputValueKey)
	case constraint == "" && value == "":
		return fmt.Errorf("%s needs a %s or a %s declared", StrategyDeclared, resolve.InputConstraintKey, resolve.InputValueKey)
	}
	return nil
}

func declaredKeys(table map[string]string) string {
	keys := make([]string, 0, len(table))
	for k := range table {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return strings.Join(keys, ", ")
}
