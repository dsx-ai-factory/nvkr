// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ir

import (
	"errors"
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/sourceinput"
)

func preparedGraph(t *testing.T) Graph {
	t.Helper()
	graph := sample()
	preparation := &sourceinput.Preparation{Submodules: []sourceinput.Material{{Path: "deps/child", Repo: "https://example.test/child", Commit: strings.Repeat("c", 40), TreeHash: strings.Repeat("d", 40)}}, Patches: []sourceinput.Patch{sourceinput.Patch(testPatch("source.patch", "pinned bytes"))}}
	digest, err := sourceinput.Digest(preparation)
	if err != nil {
		t.Fatal(err)
	}
	graph.Nodes[1].SourcePreparation = preparation
	graph.Nodes[0].SourcePreparationDigest, graph.Nodes[1].SourcePreparationDigest = digest, digest
	return graph
}

func TestSourcePreparationGraphIdentity(t *testing.T) {
	graph := preparedGraph(t)
	want, err := graph.Digest()
	if err != nil {
		t.Fatal(err)
	}
	for _, scenario := range []string{"transport", "child pin", "patch", "fetch digest mismatch", "consumer digest mismatch"} {
		t.Run(scenario, func(t *testing.T) {
			changed := preparedGraph(t)
			switch scenario {
			case "transport":
				changed.Nodes[1].SourcePreparation.Submodules[0].Repo = "https://mirror.test/child"
			case "child pin":
				changed.Nodes[1].SourcePreparation.Submodules[0].TreeHash = strings.Repeat("e", 40)
			case "patch":
				changed.Nodes[1].SourcePreparation.Patches[0] = sourceinput.Patch(testPatch("source.patch", "other bytes"))
			case "fetch digest mismatch":
				changed.Nodes[1].SourcePreparationDigest = "sha256:" + strings.Repeat("a", 64)
			case "consumer digest mismatch":
				changed.Nodes[0].SourcePreparationDigest = ""
			}
			if scenario == "child pin" || scenario == "patch" {
				digest, err := sourceinput.Digest(changed.Nodes[1].SourcePreparation)
				if err != nil {
					t.Fatal(err)
				}
				changed.Nodes[0].SourcePreparationDigest, changed.Nodes[1].SourcePreparationDigest = digest, digest
			}
			got, err := changed.Digest()
			if strings.HasSuffix(scenario, "mismatch") {
				var coded *e.Error
				wantCode := e.CodeUnpinnedSource
				if scenario == "consumer digest mismatch" {
					wantCode = e.CodeInvalidCatalog
				}
				if !errors.As(err, &coded) || coded.Code != wantCode {
					t.Fatalf("error=%v, want %s", err, wantCode)
				}
				return
			}
			if err != nil || (got == want) != (scenario == "transport") {
				t.Fatalf("identity equality=%t, error=%v", got == want, err)
			}
		})
	}
}
