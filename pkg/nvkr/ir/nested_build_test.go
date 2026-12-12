// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ir

import (
	"fmt"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/execution"
)

func TestBuildKitCommandAdmission(t *testing.T) {
	for _, state := range []struct{ name, request, grant string }{
		{"ordinary", "", ""},
		{"granted", execution.RootlessNestedBuildProfile, execution.RootlessNestedBuildProfile},
		{"request-only", execution.RootlessNestedBuildProfile, ""},
	} {
		for _, token := range []string{"security.insecure", "--allow-insecure-entitlement", "BUILDKITD"} {
			t.Run(state.name+"/"+token, func(t *testing.T) {
				node := sample().Nodes[0]
				node.Component, node.ID = "qcow-imager-amd64", "build-qcow-imager-amd64"
				node.BuilderType, node.Network, node.OutputType = BuilderBuildKit, NetworkDefault, "oci-image"
				node.BuildKitProfile, node.BuildKitProfileGrant = state.request, state.grant
				if state.request != "" {
					node.OutputType = "host-package"
				}
				if err := node.Validate(); err != nil {
					t.Fatal(err)
				}
				node.Command = []string{"buildctl", "build", "--allow", token}
				err := node.Validate()
				if token == "security.insecure" && state.name == "granted" {
					if err != nil {
						t.Fatal(err)
					}
					return
				}
				want := fmt.Sprintf("[NVKR-E-INVALID-CATALOG] rootless BuildKit command for %q contains forbidden token %q", node.ID, token)
				assertIRCode(t, err, e.CodeInvalidCatalog)
				if err.Error() != want {
					t.Fatalf("command refusal = %v, want %s", err, want)
				}
			})
		}
	}
}

func TestNestedBuildIdentityBindsRequestAndGrant(t *testing.T) {
	graph := sample()
	node := &graph.Nodes[0]
	node.Component = "qcow-imager-amd64"
	node.ID = "build-" + node.Component
	graph.Nodes[2].Needs = []string{node.ID}
	node.BuilderType, node.Network, node.OutputType = BuilderBuildKit, NetworkDefault, "host-package"
	node.BuildKitProfile, node.BuildKitProfileGrant = execution.RootlessNestedBuildProfile, execution.RootlessNestedBuildProfile
	granted, err := graph.Digest()
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"request", "grant"} {
		t.Run(field, func(t *testing.T) {
			changed := graph
			changed.Nodes = append([]Node(nil), graph.Nodes...)
			if field == "request" {
				changed.Nodes[0].BuildKitProfile = ""
			} else {
				changed.Nodes[0].BuildKitProfileGrant = ""
			}
			// Exercise the identity projection in isolation: removing a request
			// alone makes an invalid executable graph, tested separately below.
			digest, err := canonical.Digest(canonical.KindBuild, changed.logicalGraph())
			if err != nil || digest == granted {
				t.Fatalf("%s omitted from logical identity: %v", field, err)
			}
		})
	}
}

func TestNestedBuildHostPackageRequiresProfile(t *testing.T) {
	node := sample().Nodes[0]
	node.BuilderType, node.Network = BuilderBuildKit, NetworkDefault
	assertIRCode(t, node.Validate(), e.CodeInvalidCatalog)
}
