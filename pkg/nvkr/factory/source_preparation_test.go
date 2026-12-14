// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/buildgraph"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/sourceinput"
)

func TestNICoPreparedSourcePlans(t *testing.T) {
	cat, err := catalog.LoadContext(t.Context(), catalog.Dir(filepath.Join("..", "..", "..", "inputs/catalogs/nico")))
	if err != nil {
		t.Fatal(err)
	}
	for _, platform := range []string{"linux/amd64", "linux/arm64"} {
		t.Run(platform, func(t *testing.T) {
			resolved, err := buildgraph.Resolve(cat, buildgraph.Selection{Platform: platform, Components: []string{"nico-chart", "nico-core-image", "nico-flow-chart", "nico-flow-image", "nico-prereqs-chart"}})
			if err != nil {
				t.Fatal(err)
			}
			graph, err := buildgraph.Compile(resolved)
			if err != nil {
				t.Fatal(err)
			}
			dependencies := resolvedDependencies(&Plan{Builds: []BuildPlan{{Graph: graph}}})
			for _, name := range []string{"nico", "nico-doca-platform", "nico-csi-external-attacher", "nico-ipxe", "nico-mkosi", "nico-nv-rms"} {
				pin, err := cat.SourcePin(name)
				if err != nil {
					t.Fatal(err)
				}
				found := false
				for _, dependency := range dependencies {
					if dependency.URI == cat.Sources[name].Repo+"@"+pin.Commit && dependency.Digest["gitTree"] == pin.TreeHash {
						found = true
					}
				}
				if !found {
					t.Fatalf("%s pin absent from %s provenance materials", name, platform)
				}
			}
			for _, node := range graph.Nodes {
				if node.Kind == ir.KindFetch && (node.SourcePreparation == nil || len(node.SourcePreparation.Patches) != 0 || len(node.SourcePreparation.Submodules) != 4 || node.SourcePreparationDigest == "") {
					t.Fatal("NICo fetch must preserve upstream bytes and acquire all four pinned children")
				}
			}
		})
	}
}

func TestResolvedDependenciesIncludePreparedSources(t *testing.T) {
	leaf := sourceinput.Material{Path: "nested", Repo: "https://example.test/leaf", Commit: strings.Repeat("c", 40), TreeHash: strings.Repeat("d", 40)}
	child := sourceinput.Material{Path: "deps/child", Repo: "https://example.test/child", Commit: strings.Repeat("a", 40), TreeHash: strings.Repeat("b", 40), Preparation: &sourceinput.Preparation{Submodules: []sourceinput.Material{leaf}}}
	patch := sourceinput.Patch{Name: "source.patch", SHA256: "sha256:" + strings.Repeat("e", 64)}
	fetch := ir.Node{Kind: ir.KindFetch, Repo: "https://example.test/parent", Commit: strings.Repeat("1", 40), TreeHash: strings.Repeat("2", 40),
		SourcePreparation: &sourceinput.Preparation{Submodules: []sourceinput.Material{child}, Patches: []sourceinput.Patch{patch}}}
	dependencies := resolvedDependencies(&Plan{Builds: []BuildPlan{{Graph: &ir.Graph{Nodes: []ir.Node{fetch}}}}})
	for _, expected := range []struct{ uri, key, value string }{
		{child.Repo + "@" + child.Commit, "gitTree", child.TreeHash},
		{leaf.Repo + "@" + leaf.Commit, "gitCommit", leaf.Commit},
		{"nvkr:source-patch/source.patch@" + patch.SHA256, "sha256", strings.Repeat("e", 64)},
	} {
		found := false
		for _, dependency := range dependencies {
			if dependency.URI == expected.uri && dependency.Digest[expected.key] == expected.value {
				found = true
			}
		}
		if !found {
			t.Fatalf("missing exact transitive dependency %s", expected.uri)
		}
	}
}
