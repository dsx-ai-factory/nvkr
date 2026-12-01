// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package validationplan

import (
	"slices"
)

// outputVersion is the tag of the one source that built the output's
// components. Components built from no source are ignored. It is empty when no
// component has a tagged source or when the tags differ, because the output
// then has no single version.
func outputVersion(components []string, sources []BuiltSource) string {
	tags := map[string]bool{}
	for _, name := range components {
		for _, source := range sources {
			if slices.Contains(source.Components, name) {
				tags[source.Tag] = true
			}
		}
	}
	if len(tags) != 1 {
		return ""
	}
	for tag := range tags {
		return tag
	}
	return ""
}

// componentVersions maps each component to the tag of the source that built it.
// A component built from no source, from an untagged one, or from sources that
// do not all carry the same tag is absent, the same rule outputVersion holds an
// output to.
func componentVersions(components []string, sources []BuiltSource) map[string]string {
	versions := map[string]string{}
	conflicted := map[string]bool{}
	for _, name := range components {
		for _, source := range sources {
			if !slices.Contains(source.Components, name) {
				continue
			}
			if source.Tag == "" {
				conflicted[name] = true
				continue
			}
			if prior, seen := versions[name]; seen && prior != source.Tag {
				conflicted[name] = true
			}
			versions[name] = source.Tag
		}
	}
	for name := range conflicted {
		delete(versions, name)
	}
	if len(versions) == 0 {
		return nil
	}
	return versions
}
