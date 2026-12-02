// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package validationplan

import (
	"slices"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/factory"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/validationplan/internal/planfixture"
)

func TestPlanSourcesGroupsComponentsByTheTagCommitAndTreeEachBuildResolved(t *testing.T) {
	commit := strings.Repeat("a", 40)
	tree := strings.Repeat("e", 40)
	plan := planfixture.Plan(map[string][]planfixture.Source{
		"ctl": {
			// A monorepo's modules are tagged separately at one commit.
			{Repo: "https://example.test/nvke", Commit: commit, TreeHash: tree, Tag: "v0.23.0", Components: []string{"controller", "chart"}},
			{Repo: "https://example.test/nvke", Commit: commit, TreeHash: tree, Tag: "cli/v0.23.0", Components: []string{"nvkectl"}},
		},
		"image": {
			{Repo: "https://example.test/ovn", Commit: strings.Repeat("b", 40), TreeHash: tree, Components: []string{"cni"}},
			{Repo: "https://example.test/nvke", Commit: commit, TreeHash: tree, Tag: "v0.23.0", Components: []string{"chart", "os-image"}},
		},
	})
	got, err := planSources(plan)
	if err != nil {
		t.Fatal(err)
	}
	want := []BuiltSource{
		{Repo: "https://example.test/nvke", Commit: commit, TreeHash: tree, Tag: "cli/v0.23.0", Components: []string{"nvkectl"}},
		{Repo: "https://example.test/nvke", Commit: commit, TreeHash: tree, Tag: "v0.23.0", Components: []string{"chart", "controller", "os-image"}},
		{Repo: "https://example.test/ovn", Commit: strings.Repeat("b", 40), TreeHash: tree, Components: []string{"cni"}},
	}
	if len(got) != len(want) {
		t.Fatalf("sources = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i].Repo != want[i].Repo || got[i].Commit != want[i].Commit || got[i].TreeHash != want[i].TreeHash || got[i].Tag != want[i].Tag || !slices.Equal(got[i].Components, want[i].Components) {
			t.Errorf("source %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestPlanSourcesRefusesAPlanWithNothingToRead(t *testing.T) {
	for name, plan := range map[string]*factory.Plan{
		"no builds":                      {},
		"no component built from source": planfixture.Plan(map[string][]planfixture.Source{"a": {{Repo: "r", Components: []string{"x"}}}}),
		"no plan":                        nil,
	} {
		t.Run(name, func(t *testing.T) {
			_, err := planSources(plan)
			if err == nil || codeOf(t, err) != e.CodeProvenanceMissing {
				t.Fatalf("err = %v, want a missing-provenance error", err)
			}
		})
	}
}

func TestPlanSourcesRefusesTwoTreesForOneCommit(t *testing.T) {
	commit := strings.Repeat("a", 40)
	plan := planfixture.Plan(map[string][]planfixture.Source{
		"a": {
			{Repo: "https://example.test/nvke", Commit: commit, TreeHash: strings.Repeat("1", 40), Tag: "v1", Components: []string{"one"}},
			{Repo: "https://example.test/nvke", Commit: commit, TreeHash: strings.Repeat("2", 40), Tag: "v1", Components: []string{"two"}},
		},
	})
	_, err := planSources(plan)
	if err == nil || codeOf(t, err) != e.CodeVerifyFailed {
		t.Fatalf("err = %v, want two tree hashes for one commit refused", err)
	}
}

// namedSourceComponent is a component a build resolved from source.
func namedSourceComponent(name, repo, tag, commit string) catalog.NamedComponent {
	c := catalog.Component{FromSource: true, Repo: repo, Tag: tag, Commit: commit, TreeHash: strings.Repeat("e", 40)}
	return catalog.NamedComponent{Name: name, Component: c}
}

func TestOutputSourcesKeepsASiblingVariantsPinApart(t *testing.T) {
	commitA, commitB := strings.Repeat("a", 40), strings.Repeat("b", 40)
	plan := &factory.Plan{
		Builds: []factory.BuildPlan{
			{BuildDigest: "sha256:" + strings.Repeat("1", 64), ResolvedComponents: []catalog.NamedComponent{
				namedSourceComponent("os-image", "https://example.test/nvke", "v0.23.0", commitA),
				namedSourceComponent("cni", "https://example.test/ovn", "v2.4.2", commitA),
			}},
			// A sibling variant overlays another pin for the same component name.
			{BuildDigest: "sha256:" + strings.Repeat("2", 64), ResolvedComponents: []catalog.NamedComponent{
				namedSourceComponent("os-image", "https://example.test/nvke", "v0.99.0", commitB),
			}},
			{BuildDigest: "sha256:" + strings.Repeat("3", 64)},
			// An image index has no build of its own, so its builds are its
			// children's, one for each platform.
			{BuildDigest: "sha256:" + strings.Repeat("5", 64), ResolvedComponents: []catalog.NamedComponent{
				namedSourceComponent("indexed-amd64", "https://example.test/nvke", "v0.23.0", commitA),
			}},
			{BuildDigest: "sha256:" + strings.Repeat("6", 64), ResolvedComponents: []catalog.NamedComponent{
				namedSourceComponent("indexed-arm64", "https://example.test/nvke", "v0.23.0", commitA),
			}},
		},
		LifecycleOutputs: []factory.LifecycleOutputPlan{
			{Name: "ordinary", BuildDigest: "sha256:" + strings.Repeat("1", 64)},
			{Name: "variant", BuildDigest: "sha256:" + strings.Repeat("2", 64)},
			{Name: "no-source", BuildDigest: "sha256:" + strings.Repeat("3", 64)},
			{Name: "indexed", BuildDigest: "sha256:" + strings.Repeat("7", 64), ImageIndex: &factory.ImageIndexPlan{Children: []factory.ImageIndexChildPlan{
				{Platform: "linux/amd64", BuildDigest: "sha256:" + strings.Repeat("5", 64)},
				{Platform: "linux/arm64", BuildDigest: "sha256:" + strings.Repeat("6", 64)},
			}}},
		},
	}
	union, err := planSources(plan)
	if err != nil {
		t.Fatal(err)
	}
	tags := map[string]bool{}
	for _, s := range union {
		if slices.Contains(s.Components, "os-image") {
			tags[s.Tag] = true
		}
	}
	if len(tags) != 2 {
		t.Fatalf("the union records os-image at tags %v, want both pins, which is the ambiguity a per-output read avoids", tags)
	}
	got, err := outputSources(plan)
	if err != nil {
		t.Fatal(err)
	}
	pins := func(output string) []string {
		var out []string
		for _, s := range got[output] {
			if slices.Contains(s.Components, "os-image") {
				out = append(out, s.Tag)
			}
		}
		return out
	}
	if p := pins("ordinary"); len(p) != 1 || p[0] != "v0.23.0" {
		t.Errorf("ordinary os-image pins = %v, want v0.23.0 only", p)
	}
	if p := pins("variant"); len(p) != 1 || p[0] != "v0.99.0" {
		t.Errorf("variant os-image pins = %v, want v0.99.0 only", p)
	}
	// Each platform build names its own component at the shared pin, so dropping
	// either build loses a marker, and the two merge into one source group.
	if s := got["indexed"]; len(s) != 1 || s[0].Tag != "v0.23.0" || !slices.Contains(s[0].Components, "indexed-amd64") || !slices.Contains(s[0].Components, "indexed-arm64") {
		t.Errorf("an image index's sources = %+v, want the one its platform builds resolved", s)
	}
	if s, ok := got["no-source"]; !ok || len(s) != 0 {
		t.Errorf("an output built from no source = %+v, %v, want an entry with no sources", s, ok)
	}
	if _, ok := got["not-in-the-plan"]; ok {
		t.Error("an output the Plan does not list has an entry")
	}
}

func TestOutputSourcesRefusesAnOutputWhoseBuildThePlanLacks(t *testing.T) {
	built := factory.BuildPlan{BuildDigest: "sha256:" + strings.Repeat("1", 64), ResolvedComponents: []catalog.NamedComponent{
		namedSourceComponent("c", "https://example.test/nvke", "v1", strings.Repeat("a", 40)),
	}}
	missing := "sha256:" + strings.Repeat("9", 64)
	tests := map[string]factory.LifecycleOutputPlan{
		"an ordinary output with no build in the Plan": {Name: "o", BuildDigest: missing},
		"an image index child with no build in the Plan": {Name: "o", ImageIndex: &factory.ImageIndexPlan{Children: []factory.ImageIndexChildPlan{
			{Platform: "linux/amd64", BuildDigest: built.BuildDigest},
			{Platform: "linux/arm64", BuildDigest: missing},
		}}},
		"an image index with no children": {Name: "o", ImageIndex: &factory.ImageIndexPlan{}},
	}
	for name, output := range tests {
		t.Run(name, func(t *testing.T) {
			plan := &factory.Plan{Builds: []factory.BuildPlan{built}, LifecycleOutputs: []factory.LifecycleOutputPlan{output}}
			got, err := outputSources(plan)
			if err == nil || codeOf(t, err) != e.CodeVerifyFailed {
				t.Fatalf("outputSources() = %+v, %v, want a verify failure", got, err)
			}
		})
	}
}

func TestOutputSourcesRefusesBuildsThatShareADigestAndResolveDifferentSources(t *testing.T) {
	commit := strings.Repeat("a", 40)
	digest := "sha256:" + strings.Repeat("1", 64)
	build := func(tag string) factory.BuildPlan {
		return factory.BuildPlan{BuildDigest: digest, ResolvedComponents: []catalog.NamedComponent{
			namedSourceComponent("os-image", "https://example.test/nvke", tag, commit),
		}}
	}
	tests := []struct {
		name    string
		builds  []factory.BuildPlan
		wantErr bool
	}{
		{"same digest and different tags", []factory.BuildPlan{build("v0.23.0"), build("v0.99.0")}, true},
		{"same digest and the same source", []factory.BuildPlan{build("v0.23.0"), build("v0.23.0")}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			plan := &factory.Plan{
				Builds:           tt.builds,
				LifecycleOutputs: []factory.LifecycleOutputPlan{{Name: "first", BuildDigest: digest}},
			}
			got, err := outputSources(plan)
			if !tt.wantErr {
				if err != nil {
					t.Fatalf("outputSources() error = %v, want none", err)
				}
				if len(got["first"]) != 1 {
					t.Fatalf("outputSources() = %+v, want one source", got)
				}
				return
			}
			if err == nil {
				t.Fatalf("outputSources() = %+v, want an error", got)
			}
			if codeOf(t, err) != e.CodeVerifyFailed {
				t.Fatalf("code = %v, want %v", codeOf(t, err), e.CodeVerifyFailed)
			}
		})
	}
}
