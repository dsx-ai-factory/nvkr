// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ir

import (
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/derivedoutput"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func inventoryGraph(platform string) Graph {
	return Graph{SchemaVersion: SchemaVersion, Platform: platform, Nodes: []Node{
		{ID: "build-inventory", Kind: KindBuild, Component: "inventory", BuilderType: BuilderReleaseInventory, Platform: platform, Network: NetworkNone, OutputType: OutputFile, ArtifactPath: "inventory.yaml", Inventory: &derivedoutput.ProducerBinding{Schema: derivedoutput.InventoryV1, RepositoryPrefix: "registry.example.com/nvke", Inputs: []derivedoutput.ProducerInput{{Name: "chart", Output: "spire", Kind: "helm-oci", BuildDigest: "sha256:" + strings.Repeat("a", 64)}}}},
		{ID: "verify", Kind: KindVerify, Needs: []string{"build-inventory"}},
	}}
}

func TestInventoryProducerIdentity(t *testing.T) {
	for _, platform := range []string{"linux/amd64", "linux/arm64"} {
		t.Run(platform, func(t *testing.T) {
			original := inventoryGraph(platform)
			digest, err := original.Digest()
			if err != nil {
				t.Fatal(err)
			}
			for _, tc := range []struct {
				name string
				edit func(*derivedoutput.ProducerBinding)
			}{
				{"prefix", func(b *derivedoutput.ProducerBinding) { b.RepositoryPrefix = "registry.example.com/other" }},
				{"inventory name", func(b *derivedoutput.ProducerBinding) { b.Inputs[0].Name = "crds" }},
				{"equal digest named sibling", func(b *derivedoutput.ProducerBinding) { b.Inputs[0].Output = "spire-crds" }},
				{"kind", func(b *derivedoutput.ProducerBinding) { b.Inputs[0].Kind = "oci" }},
				{"build", func(b *derivedoutput.ProducerBinding) { b.Inputs[0].BuildDigest = "sha256:" + strings.Repeat("b", 64) }},
			} {
				t.Run(tc.name, func(t *testing.T) {
					graph := inventoryGraph(platform)
					tc.edit(graph.Nodes[0].Inventory)
					changed, err := graph.Digest()
					if err != nil {
						t.Fatal(err)
					}
					if changed == digest {
						t.Fatal("inventory input absent from Build identity")
					}
				})
			}
		})
	}
}

func TestInventoryProducerNodeAdmission(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*Node)
		code e.Code
	}{
		{"schema", func(n *Node) { n.Inventory.Schema = "other" }, e.CodeInvalidCatalog},
		{"source", func(n *Node) { n.SourceDest = "source" }, e.CodeInvalidCatalog},
		{"tool", func(n *Node) { n.Tool = "aicr" }, e.CodeInvalidCatalog},
		{"network", func(n *Node) { n.Network = NetworkDefault }, e.CodeInvalidCatalog},
		{"duplicate target", func(n *Node) {
			i := n.Inventory.Inputs[0]
			i.Name = "second"
			n.Inventory.Inputs = append(n.Inventory.Inputs, i)
		}, e.CodeInvalidCatalog},
		{"unsupported material", func(n *Node) { n.Inventory.Inputs[0].Kind = "bundle-oci" }, e.CodeVerifyFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			graph := inventoryGraph("linux/amd64")
			tc.edit(&graph.Nodes[0])
			if err := graph.Validate(); pinnedToolCode(err) != tc.code {
				t.Fatalf("got %v, want %s", err, tc.code)
			}
		})
	}
}
