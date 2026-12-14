// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package validationplan

import (
	"context"
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

// Build compares what a planner reports with the release it was given, so a
// planner that pairs one output's reference with another's version or digest, or
// names bytes or a source the release does not hold, is refused.
func TestBuildHoldsReleaseValuesToTheOutputsTheyName(t *testing.T) {
	hex := func(c string) string { return "sha256:" + strings.Repeat(c, 64) }
	refA, refB := "registry.example.test/a@"+hex("1"), "registry.example.test/b@"+hex("2")
	source := func(tag, commit string) BuiltSource {
		return BuiltSource{Repo: "https://example.test/nvke", Tag: tag, Commit: strings.Repeat(commit, 40), TreeHash: strings.Repeat("d", 40), Components: []string{"x"}}
	}
	sourceAt := func(repo, tag, commit, tree string) BuiltSource {
		return BuiltSource{Repo: repo, Tag: tag, Commit: strings.Repeat(commit, 40), TreeHash: strings.Repeat(tree, 40), Components: []string{"x"}}
	}
	const repoA, repoB = "https://example.test/nvke", "https://other.example.test/nvke"
	release := Release{Reference: reference, Sources: []BuiltSource{
		// A release-level source that records a tag, once at the commit an output
		// records and once at another.
		sourceAt(repoA, "cli/v8.0.0", "f", "d"),
		sourceAt(repoA, "cli/v9.0.0", "e", "d"),
		// One version that two release-level sources record at different commits,
		// with no output recording it.
		sourceAt(repoA, "cli/v10.0.0", "e", "d"),
		sourceAt(repoA, "cli/v10.0.0", "f", "d"),
		// The same, with an output that records the version and carries no sources.
		sourceAt(repoA, "cli/v11.0.0", "e", "d"),
		sourceAt(repoA, "cli/v11.0.0", "f", "d"),
	}, Outputs: []Output{
		{Name: "p1", Reference: "registry.example.test/p1@" + hex("0"), Version: "cli/v11.0.0"},
		{Name: "a", Reference: refA, PayloadDigest: hex("3"), Version: "cli/v1.0.0", Sources: []BuiltSource{source("cli/v1.0.0", "c")}},
		{Name: "b", Reference: refB, PayloadDigest: hex("4"), Version: "cli/v2.0.0", Sources: []BuiltSource{source("cli/v2.0.0", "b")}},
		// Two outputs at one version built from different commits, and two built
		// from one commit.
		{Name: "d1", Reference: "registry.example.test/d1@" + hex("5"), Version: "cli/v3.0.0", Sources: []BuiltSource{source("cli/v3.0.0", "e")}},
		{Name: "d2", Reference: "registry.example.test/d2@" + hex("6"), Version: "cli/v3.0.0", Sources: []BuiltSource{source("cli/v3.0.0", "f")}},
		{Name: "g1", Reference: "registry.example.test/g1@" + hex("7"), Version: "cli/v4.0.0", Sources: []BuiltSource{source("cli/v4.0.0", "e")}},
		{Name: "g2", Reference: "registry.example.test/g2@" + hex("8"), Version: "cli/v4.0.0", Sources: []BuiltSource{source("cli/v4.0.0", "e")}},
		// One commit recorded for two repositories, and for two trees.
		{Name: "i1", Reference: "registry.example.test/i1@" + hex("9"), Version: "cli/v5.0.0", Sources: []BuiltSource{sourceAt(repoA, "cli/v5.0.0", "e", "d")}},
		{Name: "i2", Reference: "registry.example.test/i2@" + hex("a"), Version: "cli/v5.0.0", Sources: []BuiltSource{sourceAt(repoB, "cli/v5.0.0", "e", "d")}},
		{Name: "j1", Reference: "registry.example.test/j1@" + hex("b"), Version: "cli/v6.0.0", Sources: []BuiltSource{sourceAt(repoA, "cli/v6.0.0", "e", "d")}},
		{Name: "j2", Reference: "registry.example.test/j2@" + hex("c"), Version: "cli/v6.0.0", Sources: []BuiltSource{sourceAt(repoA, "cli/v6.0.0", "e", "a")}},
		// One repository spelled two ways, and an output that agrees with the
		// release-level source of its version.
		{Name: "k1", Reference: "registry.example.test/k1@" + hex("d"), Version: "cli/v7.0.0", Sources: []BuiltSource{sourceAt(repoA, "cli/v7.0.0", "e", "d")}},
		{Name: "k2", Reference: "registry.example.test/k2@" + hex("e"), Version: "cli/v7.0.0", Sources: []BuiltSource{sourceAt("HTTPS://Example.test/nvke.git/", "cli/v7.0.0", "e", "d")}},
		{Name: "m1", Reference: "registry.example.test/m1@" + hex("f"), Version: "cli/v8.0.0", Sources: []BuiltSource{sourceAt(repoA, "cli/v8.0.0", "e", "d")}},
		{Name: "n1", Reference: "registry.example.test/n1@sha256:" + strings.Repeat("0", 64), Version: "cli/v9.0.0", Sources: []BuiltSource{sourceAt(repoA, "cli/v9.0.0", "e", "d")}},
	}}
	origin := TestOrigin{Repo: "https://example.test/nvke", Commit: strings.Repeat("c", 40), TreeHash: strings.Repeat("d", 40)}

	tests := []struct {
		name   string
		mutate func(*Target)
		want   e.Code
	}{
		{"a component of one output", func(t *Target) {
			t.Inputs.Components["cli"] = Component{Origin: OriginRelease, Reference: refA, PayloadDigest: hex("3"), Version: "v1.0.0"}
		}, ""},
		{"a url the output's payload digest authenticates", func(t *Target) {
			t.Inputs.Components["cli"] = Component{Origin: OriginRelease, URL: "https://cdn.example.test/blob", PayloadDigest: hex("4")}
		}, ""},
		{"a reference of one output with the payload digest of another", func(t *Target) {
			t.Inputs.Components["cli"] = Component{Origin: OriginRelease, Reference: refA, PayloadDigest: hex("4")}
		}, e.CodeVerifyFailed},
		{"a reference with the payload digest of its output left out", func(t *Target) {
			t.Inputs.Components["cli"] = Component{Origin: OriginRelease, Reference: refA}
		}, e.CodeVerifyFailed},
		{"a reference of one output with the version of another", func(t *Target) {
			t.Inputs.Components["cli"] = Component{Origin: OriginRelease, Reference: refA, PayloadDigest: hex("3"), Version: "v2.0.0"}
		}, e.CodeVerifyFailed},
		{"a reference the release does not hold", func(t *Target) {
			t.Inputs.Components["cli"] = Component{Origin: OriginRelease, Reference: "attacker.example.test/x@" + hex("f")}
		}, e.CodeVerifyFailed},
		{"a payload digest the release does not hold", func(t *Target) {
			t.Inputs.Components["cli"] = Component{Origin: OriginRelease, URL: "https://cdn.example.test/blob", PayloadDigest: hex("f")}
		}, e.CodeVerifyFailed},
		{"a reference that is not from the release is not compared", func(t *Target) {
			t.Inputs.Components["cli"] = Component{Origin: OriginDeclared, Reference: "attacker.example.test/x@" + hex("f")}
		}, ""},
		{"a version the release records, with no reference", func(t *Target) {
			t.Inputs.Components["cli"] = Component{Origin: OriginRelease, Version: "v2.0.0"}
		}, ""},
		{"a version the release does not record, with no reference", func(t *Target) {
			t.Inputs.Components["cli"] = Component{Origin: OriginRelease, Version: "v9.9.9"}
		}, e.CodeVerifyFailed},
		{"a test origin of the output the named component names", func(t *Target) {
			t.Inputs.Components["cli"] = Component{Origin: OriginRelease, Reference: refA, PayloadDigest: hex("3")}
			o := origin
			o.Component = "cli"
			t.Inputs.TestOrigin = &o
		}, ""},
		{"a test origin of another output than the named component's", func(t *Target) {
			t.Inputs.Components["cli"] = Component{Origin: OriginRelease, Reference: refB, PayloadDigest: hex("4")}
			o := origin
			o.Component = "cli"
			t.Inputs.TestOrigin = &o
		}, e.CodeVerifyFailed},
		{"a test origin of the output a version-only component names", func(t *Target) {
			t.Inputs.Components["cli"] = Component{Origin: OriginRelease, Version: "v1.0.0"}
			o := origin
			o.Component = "cli"
			t.Inputs.TestOrigin = &o
		}, ""},
		{"a test origin of another output than a version-only component names", func(t *Target) {
			t.Inputs.Components["cli"] = Component{Origin: OriginRelease, Version: "v2.0.0"}
			o := origin
			o.Component = "cli"
			t.Inputs.TestOrigin = &o
		}, e.CodeVerifyFailed},
		{"a version-only component that unrelated outputs at different commits share", func(t *Target) {
			t.Inputs.Components["cli"] = Component{Origin: OriginRelease, Version: "v3.0.0"}
			o := origin
			o.Commit = strings.Repeat("e", 40)
			o.Component = "cli"
			t.Inputs.TestOrigin = &o
		}, e.CodeVerifyFailed},
		{"a version-only component that outputs built from one source share", func(t *Target) {
			t.Inputs.Components["cli"] = Component{Origin: OriginRelease, Version: "v4.0.0"}
			o := origin
			o.Commit = strings.Repeat("e", 40)
			o.Component = "cli"
			t.Inputs.TestOrigin = &o
		}, ""},
		{"a version-only component recorded for one commit in two repositories", func(t *Target) {
			t.Inputs.Components["cli"] = Component{Origin: OriginRelease, Version: "v5.0.0"}
			o := origin
			o.Commit = strings.Repeat("e", 40)
			o.Component = "cli"
			t.Inputs.TestOrigin = &o
		}, e.CodeVerifyFailed},
		{"a version-only component recorded for one commit at two trees", func(t *Target) {
			t.Inputs.Components["cli"] = Component{Origin: OriginRelease, Version: "v6.0.0"}
			o := origin
			o.Commit = strings.Repeat("e", 40)
			o.Component = "cli"
			t.Inputs.TestOrigin = &o
		}, e.CodeVerifyFailed},
		{"a version-only component recorded for one repository spelled two ways", func(t *Target) {
			t.Inputs.Components["cli"] = Component{Origin: OriginRelease, Version: "v7.0.0"}
			o := origin
			o.Commit = strings.Repeat("e", 40)
			o.Component = "cli"
			t.Inputs.TestOrigin = &o
		}, ""},
		{"a version-only component whose release-level source differs from its output's", func(t *Target) {
			t.Inputs.Components["cli"] = Component{Origin: OriginRelease, Version: "v8.0.0"}
			o := origin
			o.Commit = strings.Repeat("e", 40)
			o.Component = "cli"
			t.Inputs.TestOrigin = &o
		}, e.CodeVerifyFailed},
		{"a version-only component that only release-level sources record at different commits", func(t *Target) {
			t.Inputs.Components["cli"] = Component{Origin: OriginRelease, Version: "v10.0.0"}
			o := origin
			o.Commit = strings.Repeat("e", 40)
			o.Component = "cli"
			t.Inputs.TestOrigin = &o
		}, e.CodeVerifyFailed},
		{"a version-only component whose output carries no sources while release-level sources differ", func(t *Target) {
			t.Inputs.Components["cli"] = Component{Origin: OriginRelease, Version: "v11.0.0"}
			o := origin
			o.Commit = strings.Repeat("e", 40)
			o.Component = "cli"
			t.Inputs.TestOrigin = &o
		}, e.CodeVerifyFailed},
		{"a version-only component whose release-level source agrees with its output's", func(t *Target) {
			t.Inputs.Components["cli"] = Component{Origin: OriginRelease, Version: "v9.0.0"}
			o := origin
			o.Commit = strings.Repeat("e", 40)
			o.Component = "cli"
			t.Inputs.TestOrigin = &o
		}, ""},
		{"a test origin of a release component that names nothing", func(t *Target) {
			t.Inputs.Components["cli"] = Component{Origin: OriginRelease}
			o := origin
			o.Component = "cli"
			t.Inputs.TestOrigin = &o
		}, e.CodeVerifyFailed},
		{"a test origin the release records", func(t *Target) {
			o := origin
			o.Repo = "HTTPS://Example.test/nvke.git/"
			t.Inputs.TestOrigin = &o
		}, ""},
		{"a test origin whose repository carries credentials", func(t *Target) {
			o := origin
			o.Repo = "https://user:token@example.test/nvke.git"
			t.Inputs.TestOrigin = &o
		}, e.CodeUsage},
		{"a test origin whose repository carries a token in its query", func(t *Target) {
			o := origin
			o.Repo = "https://example.test/nvke.git?token=synthetic"
			t.Inputs.TestOrigin = &o
		}, e.CodeUsage},
		{"a test origin whose repository carries a token in its fragment", func(t *Target) {
			o := origin
			o.Repo = "https://example.test/nvke.git#synthetic"
			t.Inputs.TestOrigin = &o
		}, e.CodeUsage},
		{"a test origin whose repository is a URL that does not parse", func(t *Target) {
			o := origin
			o.Repo = "https://user:pa/ss@example.test/nvke.git"
			t.Inputs.TestOrigin = &o
		}, e.CodeUsage},
		{"a test origin whose scp-style repository names a user other than git", func(t *Target) {
			o := origin
			o.Repo = "synthetic-token@example.test:org/nvke.git"
			t.Inputs.TestOrigin = &o
		}, e.CodeUsage},
		{"a test origin whose repository is a network-path reference with userinfo", func(t *Target) {
			o := origin
			o.Repo = "//user:synthetic@example.test/nvke.git"
			t.Inputs.TestOrigin = &o
		}, e.CodeUsage},
		{"a test origin whose repository is a Git remote-helper address with userinfo", func(t *Target) {
			o := origin
			o.Repo = "https::https://user:synthetic@example.test/nvke.git"
			t.Inputs.TestOrigin = &o
		}, e.CodeUsage},
		{"a test origin whose repository is an empty-host URL that Git reads as userinfo", func(t *Target) {
			o := origin
			o.Repo = "http:///user:synthetic@example.test/nvke.git"
			t.Inputs.TestOrigin = &o
		}, e.CodeUsage},
		{"a test origin at a commit the release does not record", func(t *Target) {
			o := origin
			o.Commit = strings.Repeat("9", 40)
			t.Inputs.TestOrigin = &o
		}, e.CodeVerifyFailed},
		{"a test origin in a repository the release does not record", func(t *Target) {
			o := origin
			o.Repo = "https://evil.example.test/repo"
			t.Inputs.TestOrigin = &o
		}, e.CodeVerifyFailed},
	}
	// What a refusal says, for the rows where the reason is the point.
	msgs := map[string]string{
		"a reference of one output with the version of another":                                       "version",
		"a version-only component that unrelated outputs at different commits share":                  "different sources, so no source can be held to the component. Name the output that built it",
		"a version-only component recorded for one commit in two repositories":                        "different sources",
		"a version-only component recorded for one commit at two trees":                               "different sources",
		"a version-only component whose release-level source differs from its output's":               "different sources",
		"a test origin whose repository carries a token in its query":                                 "query",
		"a test origin whose repository carries a token in its fragment":                              "fragment",
		"a test origin whose repository is a URL that does not parse":                                 "parses",
		"a test origin whose scp-style repository names a user other than git":                        "scp-style",
		"a version-only component that only release-level sources record at different commits":        "release's own sources",
		"a test origin whose repository is a network-path reference with userinfo":                    "userinfo",
		"a test origin whose repository is a Git remote-helper address with userinfo":                 "remote-helper",
		"a test origin whose repository is an empty-host URL that Git reads as userinfo":              "must name a host",
		"a version-only component whose output carries no sources while release-level sources differ": "naming an output cannot resolve it",
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			target := runnable("fake", "e2e/a")
			target.Inputs.Components = map[string]Component{"kept": {Origin: OriginDeclared, Version: "1"}}
			tc.mutate(&target)
			planner := &fakePlanner{targets: []Target{target}}
			r := req(writePlanners(t, oneE2E))
			r.Release = release
			_, err := buildFrom(context.Background(), r, map[string]Planner{"fake": planner})
			if tc.want == "" {
				if err != nil {
					t.Fatalf("err = %v, want a plan", err)
				}
				return
			}
			if err == nil || codeOf(t, err) != tc.want {
				t.Fatalf("err = %v, want code %s", err, tc.want)
			}
			if want := msgs[tc.name]; want != "" && !strings.Contains(err.Error(), want) {
				t.Fatalf("err = %v, want it to say %q", err, want)
			}
			// Naming an output by a payload digest can fail where a reference does not,
			// because outputs can share a digest and some record none, so the advice
			// to resolve an ambiguity names the reference only.
			if strings.Contains(msgs[tc.name], "Name the output") && strings.Contains(err.Error(), "payload digest") {
				t.Fatalf("err = %v, which advises naming the output by a payload digest", err)
			}
			if strings.Contains(err.Error(), "synthetic") || strings.Contains(err.Error(), "pa/ss") {
				t.Fatalf("err = %v, which repeats a credential-shaped value", err)
			}
		})
	}
}

func TestRepositoryKey(t *testing.T) {
	same := [][2]string{
		{"https://github.com/o/r", "https://github.com/o/r.git"},
		{"HTTPS://GitHub.com/o/r/", "https://github.com/o/r.git"},
		{"https://user:pw@github.com/o/r.git", "https://github.com/o/r"},
	}
	for _, c := range same {
		if RepositoryKey(c[0]) != RepositoryKey(c[1]) {
			t.Errorf("RepositoryKey(%q) = %q, RepositoryKey(%q) = %q, want equal", c[0], RepositoryKey(c[0]), c[1], RepositoryKey(c[1]))
		}
	}
	if RepositoryKey("https://github.com/o/r") == RepositoryKey("https://github.com/o/R") {
		t.Error("the path is case-sensitive, so these name different repositories")
	}
	if RepositoryKey("/tmp/a") == RepositoryKey("/tmp/a.git") {
		t.Error("a local path is compared as written")
	}
}
