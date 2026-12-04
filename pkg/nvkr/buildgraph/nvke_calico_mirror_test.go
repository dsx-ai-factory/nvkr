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
		data, producer, overlay string
	}{
		{"../../../inputs/catalogs/node-images", "nvke-cni-calico", ""},
		{"../../../inputs/catalogs/node-images", "nvke-cni-calico-diagnostic", ""},
		{"../../../inputs/experiments/nvsentinel/catalog", "nvke-cni-calico", ""},
		{"../../../inputs/catalogs/node-images", "nvke-cni-calico", "native-toolchains.yaml"},
	} {
		name := tc.data + "/" + tc.producer
		if tc.overlay != "" {
			name += "/" + tc.overlay
		}
		t.Run(name, func(t *testing.T) {
			cat, err := catalog.LoadContext(t.Context(), catalog.Dir(tc.data))
			if err != nil {
				t.Fatal(err)
			}
			baseComponent := cat.Components[tc.producer]
			if tc.overlay != "" {
				overlay, err := catalog.LoadOverlayContext(t.Context(), tc.data+"/variants/"+tc.overlay)
				if err != nil {
					t.Fatal(err)
				}
				stack, err := catalog.ApplyStack(cat, overlay)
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
					found := false
					var fetch ir.Node
					for _, node := range graph.Nodes {
						if node.Kind != ir.KindFetch {
							continue
						}
						found = true
						fetch = node
						if node.Network != ir.NetworkDefault || !slices.Equal(node.VendorCmd, want) {
							t.Fatalf("Calico fetch must set the mirror inside its native vendor command: network=%s argv=%q", node.Network, node.VendorCmd)
						}
						image := component.ToolchainImages[arch]
						if image == "" {
							image = component.ToolchainImage
						}
						identity, err := ir.VendorSpecIdentity(want, image)
						if err != nil {
							t.Fatal(err)
						}
						if node.VendorImage != image || node.VendorSpecDigest != identity {
							t.Fatal("Calico fetch must bind the selected toolchain image and mirrored argv")
						}
						if tc.overlay != "" {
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
								if node.VendorImage == baseImage || node.VendorSpecDigest == baseIdentity {
									t.Fatal("AMD64 release overlay must select a distinct image and vendor identity")
								}
							case "arm64":
								if node.VendorImage != baseImage || node.VendorSpecDigest != baseIdentity {
									t.Fatal("ARM64 release overlay must retain the base image and mirrored vendor identity")
								}
							}
						}
						unmirrored := slices.Clone(want)
						unmirrored[2] = strings.TrimPrefix(unmirrored[2], "CNI_DOCKERHUB_MIRROR=mirror.gcr.io ")
						oldIdentity, err := ir.VendorSpecIdentity(unmirrored, node.VendorImage)
						if err != nil {
							t.Fatal(err)
						}
						if node.VendorSpecDigest == oldIdentity {
							t.Fatal("mirror selection must change the frozen vendor identity")
						}
					}
					if !found {
						t.Fatal("Calico fetch is missing")
					}
					foundBuild := false
					for _, node := range graph.Nodes {
						if node.Kind != ir.KindBuild || node.Component != tc.producer {
							continue
						}
						foundBuild = true
						if !slices.Contains(node.Needs, fetch.ID) || node.SourceDest != fetch.Dest ||
							node.SourceCommit != fetch.Commit || node.SourceTreeHash != fetch.TreeHash ||
							node.VendorSpecDigest != fetch.VendorSpecDigest {
							t.Fatal("Calico Build must consume its exact mirrored fetch identity")
						}
					}
					if !foundBuild {
						t.Fatal("Calico Build is missing")
					}
				})
			}
		})
	}
}
