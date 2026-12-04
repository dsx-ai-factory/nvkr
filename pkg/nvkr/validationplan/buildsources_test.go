// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package validationplan

import (
	"slices"
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/lifecycle"
)

// recorded is the source an output's SBOM records for one component.
func recorded(component, repo, tag, commit, tree string) lifecycle.PublishedSource {
	return lifecycle.PublishedSource{Component: component, Repo: repo, Tag: tag, Commit: commit, TreeHash: tree}
}

// publishedFrom is an output that records the given sources.
func publishedFrom(name string, sources ...lifecycle.PublishedSource) lifecycle.PublishedOutput {
	return lifecycle.PublishedOutput{Name: name, Sources: sources}
}

func TestPlanSourcesGroupsComponentsByTheTagCommitAndTreeEachOutputRecords(t *testing.T) {
	commit := strings.Repeat("a", 40)
	tree := strings.Repeat("e", 40)
	outputs := []lifecycle.PublishedOutput{
		publishedFrom("ctl",
			// A monorepo's modules are tagged separately at one commit.
			recorded("controller", "https://example.test/nvke", "v0.23.0", commit, tree),
			recorded("chart", "https://example.test/nvke", "v0.23.0", commit, tree),
			recorded("nvkectl", "https://example.test/nvke", "cli/v0.23.0", commit, tree)),
		publishedFrom("image",
			recorded("cni", "https://example.test/ovn", "", strings.Repeat("b", 40), tree),
			recorded("chart", "https://example.test/nvke", "v0.23.0", commit, tree),
			recorded("os-image", "https://example.test/nvke", "v0.23.0", commit, tree)),
	}
	got, err := planSources(outputs)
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

func TestPlanSourcesRefusesAReleaseWithNothingToRead(t *testing.T) {
	for name, outputs := range map[string][]lifecycle.PublishedOutput{
		"no outputs":                    nil,
		"no output built from a source": {publishedFrom("a"), publishedFrom("b")},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := planSources(outputs)
			if err == nil || codeOf(t, err) != e.CodeProvenanceMissing {
				t.Fatalf("err = %v, want a missing-provenance error", err)
			}
		})
	}
}

func TestSourcesRefuseTwoTreesForOneCommit(t *testing.T) {
	commit := strings.Repeat("a", 40)
	one := recorded("one", "https://example.test/nvke", "v1", commit, strings.Repeat("1", 40))
	two := recorded("two", "https://example.test/nvke", "v1", commit, strings.Repeat("2", 40))
	tests := map[string][]lifecycle.PublishedOutput{
		"within one output": {publishedFrom("a", one, two)},
		"across outputs":    {publishedFrom("a", one), publishedFrom("b", two)},
	}
	for name, outputs := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := planSources(outputs)
			if err == nil || codeOf(t, err) != e.CodeVerifyFailed {
				t.Fatalf("err = %v, want two tree hashes for one commit refused", err)
			}
		})
	}
	// A per-output read refuses it within an output, and a sibling that records
	// the other tree for the same commit is a release defect planSources reports.
	if _, err := outputSources([]lifecycle.PublishedOutput{publishedFrom("a", one, two)}); err == nil || codeOf(t, err) != e.CodeVerifyFailed {
		t.Fatalf("err = %v, want two tree hashes for one commit refused", err)
	}
}

func TestOutputSourcesKeepsASiblingVariantsPinApart(t *testing.T) {
	commitA, commitB := strings.Repeat("a", 40), strings.Repeat("b", 40)
	tree := strings.Repeat("e", 40)
	outputs := []lifecycle.PublishedOutput{
		publishedFrom("ordinary",
			recorded("os-image", "https://example.test/nvke", "v0.23.0", commitA, tree),
			recorded("cni", "https://example.test/ovn", "v2.4.2", commitA, tree)),
		// A sibling variant overlays another pin for the same component name.
		publishedFrom("variant", recorded("os-image", "https://example.test/nvke", "v0.99.0", commitB, tree)),
		publishedFrom("no-source"),
	}
	union, err := planSources(outputs)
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
	got, err := outputSources(outputs)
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
	if s, ok := got["no-source"]; !ok || len(s) != 0 {
		t.Errorf("an output built from no source = %+v, %v, want an entry with no sources", s, ok)
	}
	if _, ok := got["not-in-the-release"]; ok {
		t.Error("an output the release does not list has an entry")
	}
}

// An image index whose platform children were built from different revisions
// keeps each child's source, and its output has no single version.
func TestSourcesKeepAnImageIndexsPlatformChildrenApart(t *testing.T) {
	tree := strings.Repeat("e", 40)
	amd64 := lifecycle.PublishedSource{Component: "svc", Platform: "linux/amd64", Repo: "https://example.test/nvke", Tag: "v1.0.1", Commit: strings.Repeat("1", 40), TreeHash: tree}
	arm64 := lifecycle.PublishedSource{Component: "svc", Platform: "linux/arm64", Repo: "https://example.test/nvke", Tag: "v1.0.2", Commit: strings.Repeat("2", 40), TreeHash: tree}
	outputs := []lifecycle.PublishedOutput{{Name: "index", Components: []string{"svc"}, Sources: []lifecycle.PublishedSource{amd64, arm64}}}
	got, err := outputSources(outputs)
	if err != nil {
		t.Fatal(err)
	}
	if len(got["index"]) != 2 || got["index"][0].Platform != "linux/amd64" || got["index"][1].Platform != "linux/arm64" {
		t.Fatalf("sources = %+v, want one for each platform child", got["index"])
	}
	if v := outputVersion([]string{"svc"}, got["index"]); v != "" {
		t.Fatalf("version = %q, want none for two revisions", v)
	}
	// One revision across both children is one source for both platforms.
	arm64.Tag, arm64.Commit = amd64.Tag, amd64.Commit
	same, err := outputSources([]lifecycle.PublishedOutput{{Name: "index", Components: []string{"svc"}, Sources: []lifecycle.PublishedSource{amd64, arm64}}})
	if err != nil || len(same["index"]) != 2 {
		t.Fatalf("sources = %+v, %v", same["index"], err)
	}
}
