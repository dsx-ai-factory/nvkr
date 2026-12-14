// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/execution"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
)

func TestNestedBuildPlanAdmission(t *testing.T) {
	for _, scenario := range []string{"allowed", "not allowed", "unknown", "unknown on both sides", "repeated policy",
		"podman", "host package without profile", "OCI output", "other builder", "wrong producer", "wrong architecture"} {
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
			want := e.CodeEngineCapability
			switch scenario {
			case "not allowed":
				environment.Runtime.BuildKitProfiles = nil
			case "unknown":
				environment.Runtime.BuildKitProfiles = []string{"unknown"}
			case "unknown on both sides":
				producer.BuildKitProfile = "unknown"
				environment.Runtime.BuildKitProfiles = []string{"unknown"}
			case "repeated policy":
				environment.Runtime.BuildKitProfiles = append(environment.Runtime.BuildKitProfiles, execution.RootlessNestedBuildProfile)
			case "podman":
				environment.Runtime.Runtime = "podman"
			case "host package without profile":
				producer.BuildKitProfile = ""
				want = e.CodeInvalidCatalog
			case "OCI output":
				producer.OutputType = "oci-image"
			case "other builder":
				producer.BuilderType = catalog.BuilderOCIHermetic
			case "wrong producer":
				name = "other"
			case "wrong architecture":
				producer.Platforms = []string{"linux/arm64"}
			}
			base.Components[name] = producer
			doc.Outputs[0].Components = []string{name}
			stack, err := catalog.ApplyStack(base)
			if scenario == "host package without profile" {
				if factoryErrorCode(err) != e.CodeInvalidCatalog {
					t.Fatalf("catalog alone did not refuse undeclared host-package BuildKit: %v", err)
				}
				return
			}
			var plan *Plan
			if err == nil {
				plan, err = Compile(t.Context(), doc, environment, stack, "test")
			}
			if scenario != "allowed" {
				if factoryErrorCode(err) != want {
					t.Fatalf("refusal=%v; want %s", err, want)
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
			fetches := 0
			for _, node := range plan.Graph.Nodes {
				if node.Kind == NodeBuild {
					assertNestedFactoryHandoff(t, plan, node, false)
				}
				if node.Kind != NodeFetch {
					continue
				}
				fetches++
				assertNestedFactoryHandoff(t, plan, node, false)
				assertNestedFactoryHandoff(t, plan, node, true)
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
			if fetches == 0 {
				t.Fatal("plan has no source fetch to order against admission")
			}
			// Removing an independent grant cannot produce a valid Plan.
			plan.Environment.Runtime.BuildKitProfiles = nil
			if err := plan.Validate(); err == nil {
				t.Fatal("mutated Environment retained nested-build authority")
			}
		})
	}
}

func assertNestedFactoryHandoff(t *testing.T, plan *Plan, node Node, probeFails bool) {
	t.Helper()
	build, _, err := plan.producerInstruction(node)
	if err != nil {
		t.Fatal(err)
	}
	var toolchain string
	for _, producer := range build.Graph.Nodes {
		if producer.BuildKitProfile != "" {
			toolchain = producer.Toolchain
			break
		}
	}
	if toolchain == "" {
		t.Fatal("fixture has no nested producer to admit before the operation")
	}
	dir := t.TempDir()
	runtime := filepath.Join(dir, "docker")
	marker := filepath.Join(dir, "probe-started")
	exit := 0
	if probeFails {
		exit = 1
	}
	// Image preparation succeeds even when the namespace probe fails. The build's
	// dry run must also accept the factory-issued receipt; no source is executed.
	script := fmt.Sprintf(`#!/bin/sh
case "$1" in
info) printf '%%s\n' '{"ID":"factory-fixture","OSType":"linux","Architecture":"amd64"}';;
version) printf '%%s\n' '{}';;
image) printf '%%s\n' '{"Id":"sha256:%s","Os":"linux","Architecture":"amd64","RepoDigests":[%q]}';;
run) printf ready > %q; exit %d;;
rm|ps) exit 0;;
*) exit 94;;
esac
`, strings.Repeat("b", 64), toolchain, marker, exit)
	if err := os.WriteFile(runtime, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	stop := errors.New("stop after pipeline admission")
	called := false
	err = executeProducer(t.Context(), plan, node, runtime, 1, io.Discard, io.Discard,
		func(instruction ir.Node, options pipeline.RunOptions) (*pipeline.ArtifactResult, error) {
			called = true
			if _, err := os.Stat(marker); err != nil {
				t.Fatalf("factory handed off %s before its namespace probe: %v", node.ID, err)
			}
			if instruction.Kind == ir.KindFetch && options.NestedBuild != nil {
				t.Fatal("fetch received a nested-build receipt")
			}
			if instruction.Kind != ir.KindFetch {
				options.DryRun = true
				if _, err := (pipeline.Local{}).ExecNode(instruction, options); err != nil {
					t.Fatalf("factory lost its executable admission receipt: %v", err)
				}
			}
			return nil, stop
		}, nil)
	if probeFails {
		if _, markerErr := os.Stat(marker); markerErr != nil {
			t.Fatalf("refusal never reached the namespace probe: %v", markerErr)
		}
		if called || factoryErrorCode(err) != e.CodeEngineCapability ||
			!strings.Contains(err.Error(), "nested-build user/mount namespace probe failed") {
			t.Fatalf("failed namespace probe did not prevent fetching: called=%t err=%v", called, err)
		}
		return
	}
	if !called || !errors.Is(err, stop) {
		t.Fatalf("factory did not hand off the admitted instruction: %v", err)
	}
}

func TestNestedBuildPlanClientEntitlement(t *testing.T) {
	for _, field := range []string{"buildCommand", "buildCommandByPlatform"} {
		for _, allowed := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/allowed=%t", field, allowed), func(t *testing.T) {
				base, err := catalog.LoadContext(t.Context(), testCatalogProvider(t))
				if err != nil {
					t.Fatal(err)
				}
				const name = "qcow-imager-amd64"
				producer := base.Components["kubectl"]
				producer.BuilderType = catalog.BuilderBuildKit
				producer.BuildKitProfile = execution.RootlessNestedBuildProfile
				producer.Platforms = []string{"linux/amd64"}
				producer.VendorCommand = nil
				command := []string{"buildctl-daemonless.sh", "build", "--frontend", "dockerfile.v0", "--allow", "security.insecure"}
				if field == "buildCommand" {
					producer.BuildCommand = command
				} else {
					producer.BuildCommandByPlatform = map[string][]string{"linux/amd64": command}
				}
				base.Components[name] = producer
				doc, environment := fixtureInputs("imager", name, "")
				doc.Outputs[0].Components = []string{name}
				if allowed {
					environment.Runtime.BuildKitProfiles = []string{execution.RootlessNestedBuildProfile}
				}
				stack, err := catalog.ApplyStack(base)
				if err != nil {
					t.Fatal(err)
				}
				plan, err := Compile(t.Context(), doc, environment, stack, "test")
				if !allowed {
					if factoryErrorCode(err) != e.CodeEngineCapability || plan != nil {
						t.Fatalf("ungranted client entitlement: plan returned=%t err=%v", plan != nil, err)
					}
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				if err := plan.Validate(); err != nil {
					t.Fatal(err)
				}
				found := false
				for _, node := range plan.Builds[0].Graph.Nodes {
					if node.Kind != ir.KindBuild {
						continue
					}
					found = true
					if node.BuildKitProfile != execution.RootlessNestedBuildProfile || node.BuildKitProfileGrant != node.BuildKitProfile || !slices.Equal(node.Command, command) {
						t.Fatalf("compiler lost client command or matching profile grant: %+v", node)
					}
				}
				if !found {
					t.Fatal("missing build node")
				}
			})
		}
	}
}
