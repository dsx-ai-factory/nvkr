// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package buildgraph

import (
	"slices"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
)

// The mirror must reach the source-authored vendor command: the isolated
// vendoring container does not inherit the outer job's environment.
func TestNVKECalicoVendorMirror(t *testing.T) {
	for _, tc := range []struct {
		data, producer string
		overlays       []string
	}{
		{"../../../inputs/catalogs/node-images", "nvke-cni-calico", nil},
		{"../../../inputs/catalogs/node-images", "nvke-cni-calico-diagnostic", nil},
		{"../../../inputs/experiments/nvsentinel/catalog", "nvke-cni-calico", nil},
		{"../../../inputs/catalogs/node-images", "nvke-cni-calico", []string{"ubuntu24.json"}},
	} {
		name := tc.data + "/" + tc.producer
		if len(tc.overlays) > 0 {
			name += "/" + strings.Join(tc.overlays, "+")
		}
		t.Run(name, func(t *testing.T) {
			cat, err := catalog.LoadContext(t.Context(), catalog.Dir(tc.data))
			if err != nil {
				t.Fatal(err)
			}
			var overlays []catalog.Overlay
			for _, path := range tc.overlays {
				overlay, err := catalog.LoadOverlayContext(t.Context(), tc.data+"/variants/"+path)
				if err != nil {
					t.Fatal(err)
				}
				overlays = append(overlays, overlay)
			}
			if len(overlays) > 0 {
				stack, err := catalog.ApplyStack(cat, overlays...)
				if err != nil {
					t.Fatal(err)
				}
				cat = stack.Catalog
			}
			component, ok := cat.Components[tc.producer]
			if !ok {
				t.Fatal("Calico producer is missing")
			}
			if tc.data == "../../../inputs/catalogs/node-images" && !component.ToolchainFromRun {
				t.Fatal("node-image Calico must use the in-Run runtime")
			}
			for _, arch := range []string{"amd64", "arm64"} {
				t.Run(arch, func(t *testing.T) {
					resolved := &Resolved{
						Platform:   "linux/" + arch,
						Components: []catalog.NamedComponent{{Name: tc.producer, Component: component}},
					}
					var runtimeTools map[string]ir.ProducedToolchain
					producer := ir.ProducedToolchain{BuildDigest: "sha256:" + strings.Repeat("a", 64), Component: "runtime"}
					if component.ToolchainFromRun {
						runtimeTools = map[string]ir.ProducedToolchain{tc.producer: producer}
					}
					graph, err := CompileWithRuntimeTools(resolved, nil, runtimeTools)
					if err != nil {
						t.Fatal(err)
					}
					want := []string{"bash", "-ec", "CNI_DOCKERHUB_MIRROR=mirror.gcr.io make -C os-image/packages/cni-calico bundle nfpm \\\n  ARCH=" + arch + " BIN_DIR=/usr/local/bin NFPM_BIN=/usr/local/bin/nfpm\n"}
					var build *ir.Node
					for i := range graph.Nodes {
						node := &graph.Nodes[i]
						if node.Kind == ir.KindBuild && node.Component == tc.producer {
							if build != nil {
								t.Fatal("multiple Calico Builds")
							}
							build = node
						}
					}
					if build == nil {
						t.Fatal("Calico Build is missing")
					}
					var fetch *ir.Node
					for i := range graph.Nodes {
						node := &graph.Nodes[i]
						if node.Kind == ir.KindFetch && slices.Contains(build.Needs, node.ID) && node.Dest == build.SourceDest {
							if fetch != nil {
								t.Fatal("multiple source Fetches for the Calico Build")
							}
							fetch = node
						}
					}
					if fetch == nil {
						t.Fatal("Calico Build source Fetch is missing")
					}
					if fetch.Network != ir.NetworkDefault || !slices.Equal(fetch.VendorCmd, want) {
						t.Fatalf("Calico fetch must set the mirror inside its native vendor command: network=%s argv=%q", fetch.Network, fetch.VendorCmd)
					}
					image := component.ToolchainImages[arch]
					if image == "" {
						image = component.ToolchainImage
					}
					if component.ToolchainFromRun {
						if fetch.VendorImage != "" || fetch.ProducedToolchain == nil || *fetch.ProducedToolchain != producer ||
							build.ProducedToolchain == nil || *build.ProducedToolchain != producer {
							t.Fatal("Calico fetch and build must bind their selected in-Run runtime producer")
						}
					} else if fetch.VendorImage != image || fetch.ProducedToolchain != nil {
						t.Fatal("Calico fetch must bind the selected pinned toolchain image")
					}
					identity, err := ir.FetchVendorSpecIdentity(*fetch)
					if err != nil {
						t.Fatal(err)
					}
					if fetch.VendorSpecDigest != identity {
						t.Fatal("Calico fetch must bind the selected toolchain and mirrored argv")
					}
					unmirrored := slices.Clone(want)
					unmirrored[2] = strings.TrimPrefix(unmirrored[2], "CNI_DOCKERHUB_MIRROR=mirror.gcr.io ")
					original := *fetch
					original.VendorCmd = unmirrored
					oldIdentity, err := ir.FetchVendorSpecIdentity(original)
					if err != nil {
						t.Fatal(err)
					}
					if fetch.VendorSpecDigest == oldIdentity {
						t.Fatal("mirror selection must change the frozen vendor identity")
					}
					if build.SourceCommit != fetch.Commit || build.SourceTreeHash != fetch.TreeHash ||
						build.VendorSpecDigest != fetch.VendorSpecDigest {
						t.Fatal("Calico Build must consume its exact mirrored fetch identity")
					}
				})
			}
		})
	}
}
