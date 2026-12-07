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
		{"../../../inputs/catalogs/node-images", "nvke-cni-calico", []string{"native-toolchains.yaml"}},
		{"../../../inputs/catalogs/node-images", "nvke-cni-calico", []string{"native-toolchains.yaml", "ubuntu24.json"}},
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
			baseComponent := cat.Components[tc.producer]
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
			for _, arch := range []string{"amd64", "arm64"} {
				t.Run(arch, func(t *testing.T) {
					graph := mustCompile(t, &Resolved{
						Platform:   "linux/" + arch,
						Components: []catalog.NamedComponent{{Name: tc.producer, Component: component}},
					})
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
					identity, err := ir.VendorSpecIdentity(want, image)
					if err != nil {
						t.Fatal(err)
					}
					if fetch.VendorImage != image || fetch.VendorSpecDigest != identity {
						t.Fatal("Calico fetch must bind the selected toolchain image and mirrored argv")
					}
					if len(tc.overlays) > 0 {
						baseImage := baseComponent.ToolchainImages[arch]
						if baseImage == "" {
							baseImage = baseComponent.ToolchainImage
						}
						baseIdentity, err := ir.VendorSpecIdentity(want, baseImage)
						if err != nil {
							t.Fatal(err)
						}
						switch arch {
						case "amd64":
							if fetch.VendorImage == baseImage || fetch.VendorSpecDigest == baseIdentity {
								t.Fatal("AMD64 release overlay must select a distinct image and vendor identity")
							}
						case "arm64":
							if fetch.VendorImage != baseImage || fetch.VendorSpecDigest != baseIdentity {
								t.Fatal("ARM64 release overlay must retain the base image and mirrored vendor identity")
							}
						}
					}
					unmirrored := slices.Clone(want)
					unmirrored[2] = strings.TrimPrefix(unmirrored[2], "CNI_DOCKERHUB_MIRROR=mirror.gcr.io ")
					oldIdentity, err := ir.VendorSpecIdentity(unmirrored, fetch.VendorImage)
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
