// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"bytes"
	"runtime"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	authored "github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestNativeLocalRuntimeAdmission(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("native-only local admission requires Linux")
	}
	host := "linux/" + runtime.GOARCH
	for _, platform := range []string{"linux/amd64", "linux/arm64"} {
		t.Run(platform, func(t *testing.T) {
			definition, environment, stack := pinnedToolFactoryInputs(t, func(cat *catalog.Catalog, def *authored.Definition) {
				delete(cat.Components, "recipe")
				consumer := cat.Components["consumer"]
				consumer.Platforms, consumer.Materials = []string{platform}, nil
				producer := consumer
				producer.OutputType, producer.ArtifactPath = "oci-image", "out/runtime.tar"
				cat.Components["runtime"] = producer
				independent := consumer
				independent.Platforms = []string{host}
				cat.Components["independent"] = independent
				consumer.ToolchainImage, consumer.ToolchainTool = "", "runtime"
				cat.Components["consumer"] = consumer
				def.Outputs[0].Components, def.Outputs[0].Platform = []string{"consumer"}, platform
				def.Outputs = append(def.Outputs, authored.DefinitionOutput{
					Name: "standalone", Platform: host, Format: authored.OutputExecutable, Components: []string{"independent"},
				})
				def.InternalTools = []authored.InternalTool{{Name: "runtime", Platform: platform, Format: authored.OutputOCI, Components: []string{"runtime"}, Result: "runtime"}}
			})
			environment.RunsOn, environment.UtilityPlatform = "", host
			plan, err := Compile(t.Context(), definition, environment, stack, "test")
			if err != nil {
				t.Fatal(err)
			}
			before, err := canonical.Marshal(plan)
			if err != nil {
				t.Fatal(err)
			}
			digest, err := plan.IdentityDigest()
			if err != nil {
				t.Fatal(err)
			}
			options := LocalRunOptions{NativeOnly: true, DryRun: true}
			if err := AdmitLocal(t.Context(), plan, options); err != nil {
				t.Fatalf("native admission rejected the selection: %v", err)
			}
			result, err := RunLocal(t.Context(), plan, options)
			if err != nil {
				t.Fatalf("native dry-run rejected the selection: %v", err)
			}
			defer func() { _ = result.Close() }()
			nodes := make(map[string]LocalNodeResult)
			for _, node := range result.Nodes {
				nodes[node.ID] = node
			}
			if nodes["standalone/build-independent"].Status != "dry-run" {
				t.Fatal("independent native producer was not selected")
			}
			if platform != host {
				if node := nodes["internal/runtime/build-runtime"]; node.Status != "skipped" || node.Class != OperationForeign {
					t.Fatalf("foreign runtime was not skipped: %+v", node)
				}
				if node := nodes["rendered/terminal-observe"]; node.Status != "skipped" || node.Class != OperationBlocked {
					t.Fatalf("consumer observation was not blocked: %+v", node)
				}
				for _, dryRun := range []bool{false, true} {
					_, err := RunLocal(t.Context(), plan, LocalRunOptions{DryRun: dryRun})
					assertFactoryErrorCode(t, err, e.CodeEngineCapability)
					if !strings.Contains(err.Error(), "--native-only") {
						t.Fatalf("foreign runtime refusal lost native-only hint: %v", err)
					}
				}
			}
			after, err := canonical.Marshal(plan)
			if err != nil || !bytes.Equal(before, after) || result.PlanDigest != digest {
				t.Fatalf("admission or dry-run changed the full Plan identity: %v", err)
			}
		})
	}
}

func TestNativeRuntimeImageAdmissionUsesSelection(t *testing.T) {
	for _, tc := range []struct {
		name      string
		class     NativeOperationClass
		selection bool
		want      e.Code
	}{
		{"full Run", OperationForeign, false, e.CodeEngineCapability},
		{"selected native runtime", OperationNative, true, e.CodeEngineCapability},
		{"foreign runtime", OperationForeign, true, ""},
		{"blocked runtime", OperationBlocked, true, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Isolate Docker admission from host admission: an unused foreign
			// runtime must not impose Docker on the remaining native work.
			plan := &Plan{
				InternalTools: []InternalToolPlan{{Name: "runtime", Format: authored.OutputOCI, ArtifactID: "image"}},
				Graph:         ArtifactGraph{Artifacts: []Artifact{{ID: "image", Producer: "build-runtime"}}},
				Definition:    authored.Definition{Outputs: []authored.DefinitionOutput{{RuntimeTools: map[string]string{"disk": "runtime"}}}},
			}
			plan.Environment.Runtime.Runtime = "podman"
			var selection *localNativeSelection
			if tc.selection {
				selection = &localNativeSelection{operations: map[string]NativeOperation{"build-runtime": {Class: tc.class}}}
			}
			if err := admitRuntimeImageRuntimeFor(plan, selection); factoryErrorCode(err) != tc.want {
				t.Fatalf("runtime admission = %v; want %s", err, tc.want)
			}
		})
	}
}
