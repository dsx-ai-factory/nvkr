// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ir

import (
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/execution"
)

func TestNestedBuildIdentityBindsRequestAndGrant(t *testing.T) {
	graph := sample()
	node := &graph.Nodes[0]
	node.Component = "qcow-imager-amd64"
	node.ID = "build-" + node.Component
	graph.Nodes[2].Needs = []string{node.ID}
	node.BuilderType, node.Network, node.OutputType = BuilderBuildKit, NetworkDefault, "oci-image"
	ordinary, err := graph.Digest()
	if err != nil {
		t.Fatal(err)
	}
	node.BuildKitProfile, node.OutputType = execution.RootlessNestedBuildProfile, "host-package"
	requested, err := graph.Digest()
	if err != nil {
		t.Fatal(err)
	}
	node.BuildKitProfileGrant = node.BuildKitProfile
	granted, err := graph.Digest()
	if err != nil {
		t.Fatal(err)
	}
	if ordinary == requested || requested == granted {
		t.Fatal("nested-build request/grant omitted from logical identity")
	}
}
