// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"io"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/execution"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
)

func TestNestedBuildPlanAdmission(t *testing.T) {
	for _, scenario := range []string{"allowed", "not allowed", "unknown", "wrong producer", "wrong architecture"} {
		t.Run(scenario, func(t *testing.T) {
			base, err := catalog.LoadContext(t.Context(), testCatalogProvider(t))
			if err != nil {
				t.Fatal(err)
			}
			name := "qcow-imager-amd64"
			producer := base.Components["kubectl"]
			producer.BuilderType = catalog.BuilderBuildKit
			producer.BuildKitProfile = execution.RootlessNestedBuildProfile
			producer.Platforms = []string{"linux/amd64"}
			producer.VendorCommand = nil
			doc, environment := fixtureInputs("imager", name, "")
			environment.Runtime.BuildKitProfiles = []string{execution.RootlessNestedBuildProfile}
			switch scenario {
			case "not allowed":
				environment.Runtime.BuildKitProfiles = nil
			case "unknown":
				environment.Runtime.BuildKitProfiles = []string{"unknown"}
			case "wrong producer":
				name = "other"
			case "wrong architecture":
				producer.Platforms = []string{"linux/arm64"}
			}
			base.Components[name] = producer
			doc.Outputs[0].Components = []string{name}
			stack, err := catalog.ApplyStack(base)
			var plan *Plan
			if err == nil {
				plan, err = Compile(t.Context(), doc, environment, stack, "test")
			}
			if scenario != "allowed" {
				if factoryErrorCode(err) != e.CodeEngineCapability {
					t.Fatalf("refusal=%v; want capability error", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := plan.Validate(); err != nil {
				t.Fatal(err)
			}
			environment.Runtime.BuildKitProfiles[0] = "changed"
			if err := plan.Validate(); err != nil {
				t.Fatalf("Plan borrowed mutable Environment allowlist: %v", err)
			}
			found := false
			for _, node := range plan.Builds[0].Graph.Nodes {
				if node.Kind == ir.KindBuild {
					found = true
					if node.BuildKitProfile != execution.RootlessNestedBuildProfile || node.BuildKitProfileGrant != node.BuildKitProfile {
						t.Fatal("compiler lost producer request or Environment grant")
					}
				}
			}
			if !found {
				t.Fatal("missing build")
			}
			// The namespace preflight must refuse before the injected source
			// operation is called, even for otherwise valid frozen inputs.
			for _, node := range plan.Graph.Nodes {
				if node.Kind != NodeFetch {
					continue
				}
				called := false
				err := executeProducer(t.Context(), plan, node, "/missing/nested-runtime/docker", 1, io.Discard, io.Discard,
					func(ir.Node, pipeline.RunOptions) (*pipeline.ArtifactResult, error) {
						called = true
						return nil, nil
					}, nil)
				if err == nil || called {
					t.Fatalf("source acquisition preceded runtime admission: called=%t err=%v", called, err)
				}
			}
			// Removing an independent grant cannot produce a valid Plan.
			plan.Environment.Runtime.BuildKitProfiles = nil
			if err := plan.Validate(); err == nil {
				t.Fatal("mutated Environment retained nested-build authority")
			}
		})
	}
}
