// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package validationplan

import (
	"context"
	"sort"
	"strings"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

// Output is one output the release lists. Its reference and digest come from the
// release root for a published release, and from a diagnostic capture for a
// local Run.
type Output struct {
	Name      string
	Kind      string
	Reference string
	Digest    string
	Platform  string

	// Version is what a suite takes as the output's version, such as the tag
	// of the source it was built from. It is empty when the output has none.
	Version string

	// Components names what the output was built from, so a caller can find the
	// sources that built it.
	Components []string

	// PayloadDigest is the digest of the raw bytes of a disk output.
	PayloadDigest string

	// Sources are the sources this output's own build resolved. A sibling
	// output can resolve the same component name to another source, so a caller
	// that wants an output's source reads it here and not from Release.Sources.
	Sources []BuiltSource

	// ComponentVersions maps a component of the output to the tag of the source
	// that built it, for an output whose own components come from sources at
	// different tags.
	ComponentVersions map[string]string
}

// Release is the release metadata a planner reads. For a published release the
// caller has authenticated the signed root under its policy and checked the
// producing attempt's handoff, and no output's own signature or evidence has
// been verified. For a captured local Run it is a diagnostic observation:
// nothing was authenticated, its references are `local/...` names that cannot
// be fetched, and it lists no sources.
type Release struct {
	Reference string
	Outputs   []Output

	// Sources are all the sources the release was built from, as its build Plan
	// recorded them. A local Run lists none. An output's own sources are on the
	// output.
	Sources []BuiltSource
}

// BuiltSource is one source repository a release was built from, at the exact
// commit its pin resolved, with the components built from it.
type BuiltSource struct {
	Repo       string
	Commit     string
	TreeHash   string
	Tag        string
	Components []string
}

// Output returns the one output with the given name. A name that matches none
// or more than one is a coded error.
func (r Release) Output(name string) (Output, error) {
	var found []Output
	for _, o := range r.Outputs {
		if o.Name == name {
			found = append(found, o)
		}
	}
	switch len(found) {
	case 1:
		return found[0], nil
	case 0:
		return Output{}, e.New(e.CodeNoMatch, "the release has no output named %q", name)
	default:
		return Output{}, e.New(e.CodeAmbiguous, "the release has %d outputs named %q", len(found), name)
	}
}

// Input is what a planner receives.
type Input struct {
	Release Release

	// Config is the path of the planner's own configuration file. Relative
	// paths inside it resolve beside it.
	Config string

	// Root is the planners directory. Every authored file a planner reads has
	// to lie inside it, whatever links the directories between hold. Empty means
	// the directory Config is in.
	Root string

	// Vars holds the run-scoped values passed for this planner only.
	Vars map[string]string
}

// Result is what a planner returns. The builder fills each target's executor.
type Result struct {
	Targets []Target
	Plans   []PlannerPlan
}

// Planner turns a release, published or a captured local Run, and its own configuration into
// targets. It runs nothing, claims no authority, and is a deterministic
// function of its input.
type Planner interface {
	Plan(ctx context.Context, in Input) (Result, error)
}

// RejectUnknownVars fails when vars holds a key outside allowed, so a misspelled
// key cannot read as an omission.
func RejectUnknownVars(planner string, vars map[string]string, allowed ...string) error {
	var unknown []string
	for k := range vars {
		known := false
		for _, a := range allowed {
			if k == a {
				known = true
				break
			}
		}
		if !known {
			unknown = append(unknown, k)
		}
	}
	if len(unknown) == 0 {
		return nil
	}
	sort.Strings(unknown)
	return e.New(e.CodeUsage, "planner %q does not take %s", planner, strings.Join(unknown, ", "))
}
