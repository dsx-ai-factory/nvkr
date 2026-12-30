// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/execution"
)

func debianObjectPublicationInputs(t *testing.T, scan bool) (definition.Definition, definition.Environment, *catalog.Stack) {
	t.Helper()
	d, environment, raw := rawDebianInputs(t)
	reference := referenceTestPlan(t)
	environment.APIVersion = definition.EnvironmentObjectStoresAPIVersion
	environment.Signing = cosignSigningProfile()
	cloned := reference.Environment.Clone()
	environment.Publication = cloned.Publication
	environment.Publication.ObjectStores = []definition.ObjectStoreDestination{{Name: "customer", Provider: "s3", S3: &definition.S3ObjectStoreDestination{Region: "us-east-1", Bucket: "synthetic-artifacts", Prefix: "products/nvke", ExpectedBucketOwner: "123456789012", RoleRef: "github:S3_PUBLISH_ROLE"}}}
	d.CosignTool = reference.Definition.CosignTool
	cat := *raw.Catalog
	cat.Tools = maps.Clone(reference.CatalogSnapshot.Tools)
	cat.Actions = reference.CatalogSnapshot.Actions
	if scan {
		environment.Runtime.Runtime = "docker"
		environment.ToolchainAccess.PublicRoots = append(environment.ToolchainAccess.PublicRoots, "docker.io/moby/buildkit")
		slices.Sort(environment.ToolchainAccess.PublicRoots)
		environment.ToolchainAccess.PublicRoots = slices.Compact(environment.ToolchainAccess.PublicRoots)
		d.SBOMTool = "scanner"
		profile := definition.PackageInspectionProfile{RuntimeTool: "package-runtime", ScannerDigest: "sha256:" + strings.Repeat("4", 64), PackageReaderDigest: "sha256:" + strings.Repeat("5", 64),
			Resources: execution.ResourceRequest{CPUMillis: 1000, MemoryMiB: 2048, EphemeralStorageMiB: 4096}, TimeoutSeconds: 600, MaxFilesystemBytes: 1 << 30}
		environment.PackageInspectionProfiles = map[string]definition.PackageInspectionProfile{environment.UtilityPlatform: profile}
		producer := cat.Components["agent"]
		producer.BuilderType, producer.OutputType = catalog.BuilderBuildKit, "oci-image"
		producer.ToolchainImage = "moby/buildkit@sha256:" + strings.Repeat("b", 64)
		producer.BuildCommand, producer.ArtifactPath = []string{"buildctl-daemonless.sh", "build"}, "out/runtime.tar"
		cat.Components = maps.Clone(cat.Components)
		cat.Components["package-runtime"] = producer
		d.InternalTools = []definition.InternalTool{{Name: "package-runtime", Platform: environment.UtilityPlatform, Format: definition.OutputOCI, Components: []string{"package-runtime"}, Result: "package-runtime"}}
		cat.Tools[d.SBOMTool] = catalog.ToolPin{Format: ToolFormatRaw, URL: "https://example.invalid/scanner", Platform: environment.UtilityPlatform, ExecutablePath: "syft", ArchiveDigest: profile.ScannerDigest, ExecutableDigest: profile.ScannerDigest}
	}
	stack, err := catalog.ApplyStack(&cat)
	if err != nil {
		t.Fatal(err)
	}
	return d, environment, stack
}

func TestPackageRuntimeRejectsPodmanBeforeGeneration(t *testing.T) {
	d, environment, stack := debianObjectPublicationInputs(t, true)
	environment.Runtime.Runtime = "podman"
	plan, err := Compile(t.Context(), d, environment, stack, "test")
	if err != nil {
		t.Fatal(err)
	}
	bundle, err := RenderGitHub(t.Context(), plan)
	assertFactoryErrorCode(t, err, e.CodeEngineCapability)
	if bundle != nil || !strings.Contains(err.Error(), "Docker") {
		t.Fatalf("unsupported runtime reached generated output: %v", err)
	}
	err = admitLocalInternalTools(plan)
	assertFactoryErrorCode(t, err, e.CodeEngineCapability)
	if !strings.Contains(err.Error(), "Docker") {
		t.Fatalf("local runtime bypassed Docker admission: %v", err)
	}
}

func TestRawDebianNormalObjectPublicationGraph(t *testing.T) {
	for _, scan := range []bool{false, true} {
		t.Run(map[bool]string{false: "composition", true: "payload inspection"}[scan], func(t *testing.T) {
			d, environment, stack := debianObjectPublicationInputs(t, scan)
			plan, err := Compile(t.Context(), d, environment, stack, "v0.0.0 (test)")
			if err != nil {
				t.Fatal(err)
			}
			plan.DefinitionPath, plan.EnvironmentPath = "definition.yaml", "environment.yaml"
			if plan.Definition.APIVersion != definition.DefinitionAPIVersion || plan.LifecycleOutputs[0].ArtifactID != "artifact/agent/agent" {
				t.Fatal("publication relabeled the original v5 Debian subject")
			}
			nodes, _ := planIndex(plan)
			carrier := nodes["package/agent"]
			if carrier.PackageKind != PackageDebian || !slices.Contains(carrier.Inputs, "artifact/agent/agent") || !slices.Contains(carrier.Inputs, "result/agent/agent") {
				t.Fatal("Debian carrier omitted its original producer/result join")
			}
			if scan {
				profile := environment.PackageInspectionProfiles[environment.UtilityPlatform]
				if nodes["agent/sbom"].Container != "" || !slices.Contains(nodes["agent/sbom"].InternalTools, profile.RuntimeTool) || nodes["agent/sbom"].Platform != environment.UtilityPlatform || !slices.Contains(nodes["agent/sbom"].Inputs, "tool/"+d.SBOMTool) {
					t.Fatal("Debian scanner bypassed its exact native tooling profile")
				}
			}
			if _, err := RenderGitHub(t.Context(), plan); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestRawDebianPublicationInspectionAdmitsBeforeWork(t *testing.T) {
	for _, fault := range []string{"missing profile", "scanner mismatch"} {
		t.Run(fault, func(t *testing.T) {
			d, environment, stack := debianObjectPublicationInputs(t, true)
			if fault == "missing profile" {
				environment.PackageInspectionProfiles = nil
				d.Catalog.Base = "missing-catalog"
				_, err := CompileDocuments(t.Context(), "definition.yaml", d, "environment.yaml", environment, "test")
				assertFactoryErrorCode(t, err, e.CodeEngineCapability)
				return
			}
			profile := environment.PackageInspectionProfiles[environment.UtilityPlatform]
			profile.ScannerDigest = "sha256:" + strings.Repeat("8", 64)
			environment.PackageInspectionProfiles[environment.UtilityPlatform] = profile
			_, err := Compile(t.Context(), d, environment, stack, "test")
			assertFactoryErrorCode(t, err, e.CodeVerifyFailed)
		})
	}
}

func TestNativeDebianInspectionRequiresMatchingDefault(t *testing.T) {
	for _, platform := range []string{"linux/amd64", "linux/arm64"} {
		t.Run(platform, func(t *testing.T) {
			d, environment, stack := debianObjectPublicationInputs(t, true)
			d.Outputs[0].Platform = platform
			environment.UtilityContainers = map[string]string{
				"linux/amd64": environment.UtilityContainer,
				"linux/arm64": environment.UtilityContainer,
			}
			if platform != environment.UtilityPlatform {
				d.Catalog.Base = "missing-catalog"
				_, err := CompileDocuments(t.Context(), "definition.yaml", d, "environment.yaml", environment, "test")
				assertFactoryErrorCode(t, err, e.CodeEngineCapability)
				if !strings.Contains(err.Error(), "native Debian inspection") {
					t.Fatalf("wrong admission branch: %v", err)
				}
				return
			}
			plan, err := Compile(t.Context(), d, environment, stack, "test")
			if err != nil {
				t.Fatal(err)
			}
			node := planNode(plan, "agent/sbom")
			if node.Platform != platform || node.Container != "" || !slices.Contains(node.InternalTools, environment.PackageInspectionProfiles[platform].RuntimeTool) {
				t.Fatalf("matching reader profile lost: %+v", node)
			}
		})
	}
}
