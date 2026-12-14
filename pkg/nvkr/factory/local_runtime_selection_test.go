// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"bytes"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	authored "github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestNativeLocalRuntimeAdmission(t *testing.T) {
	if runtime.GOOS != "linux" || (runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64") {
		t.Skip("native-only local admission requires linux/amd64 or linux/arm64")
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
			if err := AdmitLocalPlan(t.Context(), plan); err != nil {
				t.Fatalf("static admission compared the invoking host: %v", err)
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
			if platform == host {
				for _, id := range []string{"internal/runtime/build-runtime", "rendered/terminal-observe"} {
					if node := nodes[id]; node.Status != "dry-run" || node.Class != OperationNative {
						t.Fatalf("native operation %s was not selected: %+v", id, node)
					}
				}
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

func TestRuntimeImageAdmissionUsesEachProducer(t *testing.T) {
	plan := &Plan{
		InternalTools: []InternalToolPlan{
			{Name: "management", Format: authored.OutputOCI, ArtifactID: "management-image"},
			{Name: "runtime", Format: authored.OutputOCI, ArtifactID: "runtime-image"},
		},
		Graph: ArtifactGraph{Artifacts: []Artifact{
			{ID: "management-image", Producer: "build-management"},
			{ID: "runtime-image", Producer: "build-runtime"},
		}},
		Definition: authored.Definition{Outputs: []authored.DefinitionOutput{
			{RuntimeTools: map[string]string{"disk": "runtime"}},
		}},
	}
	plan.Environment.Runtime.Runtime = "podman"
	for _, tc := range []struct {
		name                          string
		managementClass, runtimeClass NativeOperationClass
		managementUsed                bool
		want                          e.Code
	}{
		{name: "foreign Docker runtime", managementClass: OperationNative, runtimeClass: OperationForeign},
		{name: "native Docker runtime", managementClass: OperationNative, runtimeClass: OperationNative, want: e.CodeEngineCapability},
		{name: "foreign management with native runtime", managementClass: OperationForeign, runtimeClass: OperationNative, want: e.CodeEngineCapability},
		{name: "foreign used runtime before native used runtime", managementClass: OperationForeign, runtimeClass: OperationNative, managementUsed: true, want: e.CodeEngineCapability},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan.Definition.Outputs[0].RuntimeTools = map[string]string{"disk": "runtime"}
			if tc.managementUsed {
				plan.Definition.Outputs[0].RuntimeTools["other"] = "management"
			}
			selection := &localNativeSelection{operations: map[string]NativeOperation{
				"build-management": {Class: tc.managementClass},
				"build-runtime":    {Class: tc.runtimeClass},
			}}
			if err := admitRuntimeImageRuntimeFor(plan, selection); factoryErrorCode(err) != tc.want {
				t.Fatalf("per-producer runtime admission = %v; want %s", err, tc.want)
			}
		})
	}
}

func localPackageRuntimePlan(t *testing.T, platform, containerRuntime string) *Plan {
	t.Helper()
	d, environment, original := debianObjectPublicationInputs(t, true)
	local := localPublicationPlan(t).Environment
	environment.APIVersion = local.APIVersion
	environment.LocalPublication, environment.Signing = local.LocalPublication, local.Signing
	environment.Publication = local.Publication
	environment.Publication.Mode = "per-output-v1"
	environment.Runtime.Runtime = containerRuntime
	profile := environment.PackageInspectionProfiles[environment.UtilityPlatform]
	environment.RunsOn, environment.UtilityPlatform = "", platform
	environment.PackageInspectionProfiles = map[string]authored.PackageInspectionProfile{platform: profile}
	d.Outputs[0].Platform, d.InternalTools[0].Platform = platform, platform
	for name, component := range original.Catalog.Components {
		component.Platforms = []string{platform}
		original.Catalog.Components[name] = component
	}
	for name, pin := range original.Catalog.Tools {
		pin.Platform = platform
		original.Catalog.Tools[name] = pin
	}
	independent := original.Catalog.Components["agent"]
	independent.Platforms = []string{"linux/" + runtime.GOARCH}
	independent.OutputType, independent.ArtifactPath = "tarball", "out/independent.tar.gz"
	original.Catalog.Components["independent"] = independent
	d.Outputs = append(d.Outputs, authored.DefinitionOutput{
		Name: "standalone", Platform: "linux/" + runtime.GOARCH, Format: authored.OutputExecutable, Components: []string{"independent"},
	})
	stack, err := catalog.ApplyStack(original.Catalog)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := Compile(t.Context(), d, environment, stack, "test")
	if err != nil {
		t.Fatal(err)
	}
	if !plan.usesProducedImage("package-runtime") {
		t.Fatal("fixture does not exercise produced-image runtime admission")
	}
	return plan
}

func TestLocalPlanRuntimeCapabilities(t *testing.T) {
	for _, platform := range []string{"linux/amd64", "linux/arm64"} {
		t.Run(platform, func(t *testing.T) {
			for _, containerRuntime := range []string{"docker", "podman"} {
				t.Run(containerRuntime, func(t *testing.T) {
					plan := localPackageRuntimePlan(t, platform, containerRuntime)
					err := AdmitLocalPlan(t.Context(), plan)
					if containerRuntime == "podman" {
						assertFactoryErrorCode(t, err, e.CodeEngineCapability)
						if !strings.Contains(err.Error(), "Docker") {
							t.Fatalf("static admission lost Docker requirement: %v", err)
						}
					} else if err != nil {
						t.Fatalf("static admission probed the host: %v", err)
					}
				})
			}
		})
	}
}

func TestNativeLocalPackageRuntimeDockerAdmission(t *testing.T) {
	if runtime.GOOS != "linux" || (runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64") {
		t.Skip("native-only local admission requires linux/amd64 or linux/arm64")
	}
	for _, platform := range []string{"linux/amd64", "linux/arm64"} {
		t.Run(platform, func(t *testing.T) {
			plan := localPackageRuntimePlan(t, platform, "podman")
			options := LocalRunOptions{NativeOnly: true, DryRun: true}
			err := AdmitLocal(t.Context(), plan, options)
			if platform == "linux/"+runtime.GOARCH {
				assertFactoryErrorCode(t, err, e.CodeEngineCapability)
				if !strings.Contains(err.Error(), "Docker") {
					t.Fatalf("selected runtime bypassed Docker admission: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("foreign package runtime imposed Docker: %v", err)
			}
			result, err := RunLocal(t.Context(), plan, options)
			if err != nil {
				t.Fatalf("dry-run admitted a skipped runtime: %v", err)
			}
			defer func() { _ = result.Close() }()
			nodes := make(map[string]LocalNodeResult)
			for _, node := range result.Nodes {
				nodes[node.ID] = node
			}
			if node := nodes["internal/package-runtime/build-package-runtime"]; node.Class != OperationForeign || node.Status != "skipped" {
				t.Fatalf("foreign package runtime was not skipped: %+v", node)
			}
			if nodes["standalone/build-independent"].Status != "dry-run" {
				t.Fatal("independent native producer was not selected")
			}
			if nodes["agent/sbom"].Status != "skipped" {
				t.Fatal("package inspection ran without its runtime")
			}
		})
	}
}

func TestLocalVMRuntimeAdmissionBeforeWorkspace(t *testing.T) {
	if runtime.GOOS != "linux" || (runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64") {
		t.Skip("local VM runtime admission requires linux/amd64 or linux/arm64")
	}
	host, foreign := "linux/"+runtime.GOARCH, "linux/amd64"
	if host == foreign {
		foreign = "linux/arm64"
	}
	for _, tc := range []struct {
		name, platform, containerRuntime, reason string
	}{
		{"foreign runtime", foreign, "docker", "requires native host " + foreign},
		{"native runtime on Podman", host, "podman", "Docker daemon"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, base := internalRuntimePlanFixture(t, tc.platform)
			definition, environment := base.Definition.Clone(), base.Environment.Clone()
			definition.CosignTool = ""
			environment.Publication, environment.Signing = nil, nil
			environment.Runtime.Runtime = tc.containerRuntime
			stack, err := catalog.ApplyStack(base.CatalogSnapshot)
			if err != nil {
				t.Fatal(err)
			}
			plan, err := Compile(t.Context(), definition, environment, stack, "test")
			if err != nil {
				t.Fatal(err)
			}
			if !hasLocalVMBuild(plan) {
				t.Fatal("fixture must bypass AdmitLocal through the non-dry-run VM path")
			}
			// An invalid workspace prevents resource work if runtime admission
			// regresses; its usage error must not replace the capability refusal.
			result, err := RunLocal(t.Context(), plan, LocalRunOptions{Workspace: t.TempDir()})
			assertFactoryErrorCode(t, err, e.CodeEngineCapability)
			if result != nil || !strings.Contains(err.Error(), tc.reason) {
				t.Fatalf("VM runtime reached workspace admission: result=%v, error=%v", result, err)
			}
			if strings.Contains(err.Error(), "--native-only") {
				t.Fatalf("VM refusal recommends an unsupported mode: %v", err)
			}
		})
	}
}

func TestNativeLocalRuntimeConsumerAdmission(t *testing.T) {
	if runtime.GOOS != "linux" || (runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64") {
		t.Skip("native-only local admission requires linux/amd64 or linux/arm64")
	}
	for _, platform := range []string{"linux/amd64", "linux/arm64"} {
		t.Run(platform, func(t *testing.T) {
			base := localPackageRuntimePlan(t, platform, "docker")
			definition := base.Definition.Clone()
			second := definition.Outputs[0]
			second.Name = "agent-two"
			definition.Outputs = slices.Insert(definition.Outputs, 1, second)
			stack, err := catalog.ApplyStack(base.CatalogSnapshot)
			if err != nil {
				t.Fatal(err)
			}
			plan, err := Compile(t.Context(), definition, base.Environment, stack, "test")
			if err != nil {
				t.Fatal(err)
			}
			if err := plan.Validate(); err != nil {
				t.Fatalf("shared runtime consumers must form a valid full Plan: %v", err)
			}
			reason := "internal tool cannot cross independent output jobs"
			err = AdmitLocalPlan(t.Context(), plan)
			assertFactoryErrorCode(t, err, e.CodeEngineCapability)
			if !strings.Contains(err.Error(), reason) {
				t.Fatalf("whole-Plan admission missed the consumer shape: %v", err)
			}
			options := LocalRunOptions{NativeOnly: true, DryRun: true}
			err = AdmitLocal(t.Context(), plan, options)
			if platform == "linux/"+runtime.GOARCH {
				assertFactoryErrorCode(t, err, e.CodeEngineCapability)
				if !strings.Contains(err.Error(), reason) {
					t.Fatalf("native runtime bypassed consumer admission: %v", err)
				}
			} else {
				if err != nil {
					t.Fatalf("skipped runtime imposed its consumer restriction: %v", err)
				}
				result, err := RunLocal(t.Context(), plan, options)
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = result.Close() }()
			}
		})
	}
}

func TestNativeRuntimeFormatCapabilitySelection(t *testing.T) {
	// Isolate the defensive format guard. Current compiler bindings do not
	// produce a consumed non-OCI runtime, so this is not an entry-point fixture.
	plan := &Plan{
		InternalTools: []InternalToolPlan{{Name: "runtime", Format: authored.OutputExecutable, ArtifactID: "tool"}},
		Graph:         ArtifactGraph{Artifacts: []Artifact{{ID: "tool", Producer: "build-runtime"}}},
	}
	for _, tc := range []struct {
		name  string
		class NativeOperationClass
		want  e.Code
	}{
		{"full Plan", "", e.CodeEngineCapability},
		{"native runtime", OperationNative, e.CodeEngineCapability},
		{"foreign runtime", OperationForeign, ""},
		{"blocked runtime", OperationBlocked, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var selection *localNativeSelection
			if tc.class != "" {
				selection = &localNativeSelection{operations: map[string]NativeOperation{"build-runtime": {Class: tc.class}}}
			}
			err := admitLocalInternalToolCapabilities(plan, selection)
			if factoryErrorCode(err) != tc.want {
				t.Fatalf("format admission = %v; want %s", err, tc.want)
			}
			if err != nil && !strings.Contains(err.Error(), "native Linux OCI production") {
				t.Fatalf("wrong capability refusal: %v", err)
			}
		})
	}
}
