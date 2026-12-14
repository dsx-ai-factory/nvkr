// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package buildgraph

import (
	"crypto/sha256"
	"fmt"
	"os"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
)

func TestManagementControllerPatchReachesBuild(t *testing.T) {
	const patchName = "patches/controller-tests-toggle.patch"
	cat, err := catalog.LoadContext(t.Context(), catalog.Dir("../../../inputs/catalogs/nvke"))
	if err != nil {
		t.Fatal(err)
	}
	patch, err := os.ReadFile("../../../inputs/catalogs/nvke/" + patchName)
	if err != nil {
		t.Fatal(err)
	}
	wantDigest := fmt.Sprintf("sha256:%x", sha256.Sum256(patch))
	for _, platform := range []string{"linux/amd64", "linux/arm64"} {
		t.Run(platform, func(t *testing.T) {
			resolved, err := Resolve(cat, Selection{Components: []string{"nvke-controller-chart"}, Platform: platform})
			if err != nil {
				t.Fatal(err)
			}
			graph, err := Compile(resolved)
			if err != nil {
				t.Fatal(err)
			}
			found := false
			for _, node := range graph.Nodes {
				if node.Kind != ir.KindBuild || node.Component != "nvke-controller-chart" {
					continue
				}
				found = true
				if len(node.Patches) != 1 || node.Patches[0].Name != patchName || node.Patches[0].SHA256 != wantDigest || node.Patches[0].Content != string(patch) {
					t.Fatalf("compiled controller must carry exact catalog patch bytes: %+v", node.Patches)
				}
			}
			if !found {
				t.Fatal("controller chart build missing")
			}
		})
	}
}
