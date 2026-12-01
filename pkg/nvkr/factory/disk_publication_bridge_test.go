// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	authored "github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/execution"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
)

func diskPublicationPlanFixture(t *testing.T, platform string) *Plan {
	return diskPublicationPlanFixtureForHost(t, platform, platform)
}

func diskPublicationPlanFixtureForHost(t *testing.T, platform, host string) *Plan {
	t.Helper()
	fixture := newVMPackerMaterialFixtureForPlatform(t, nil,
		map[string]string{"agent": "agent", "runtime": "runtime"}, platform)
	definition, environment := fixture.plan.Definition.Clone(), fixture.plan.Environment.Clone()
	for _, class := range environment.ExecutionClasses {
		if string(class.HostPlatform) == host {
			environment.ExecutionClasses = []execution.Class{class}
			break
		}
	}
	environment.Runtime.Runtime = "podman"
	environment.Publication = &authored.Publication{RepositoryPrefix: "example.test/nvkr", Anonymous: true}
	environment.Signing = cosignSigningProfile()
	definition.CosignTool = "cosign"
	base := fixture.plan.CatalogSnapshot
	root := base.Components["image"]
	packer := *root.Packer
	packer.AcquisitionArchive = "test-acquisitions.tar"
	root.Packer = &packer
	base.Components["image"] = root
	base.Tools = map[string]catalog.ToolPin{"cosign": {
		Format: ToolFormatTarGzip, URL: "https://example.test/cosign.tar.gz", Platform: environment.UtilityPlatform,
		ExecutablePath: "cosign", ArchiveDigest: testCosignArchiveDigest, ExecutableDigest: testCosignExecutableDigest,
	}}
	stack, err := catalog.ApplyStack(base)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := Compile(t.Context(), definition, environment, stack, "test")
	if err != nil {
		t.Fatal(err)
	}
	return plan
}

func TestCompileProductionDiskPreservesRawRootAndAllEvidence(t *testing.T) {
	for _, platform := range []string{"linux/amd64", "linux/arm64"} {
		t.Run(platform, func(t *testing.T) {
			plan := diskPublicationPlanFixture(t, platform)
			if plan.Definition.SBOMTool != "" {
				t.Fatal("fixture unexpectedly selected an ordinary scanner")
			}
			expected := plan.LifecycleOutputs[0]
			nodes, artifacts := planIndex(plan)
			if expected.ArtifactID != "artifact/node-image/image" || artifacts[expected.ArtifactID].BuildTarget != expected.Name {
				t.Fatal("production compilation substituted the raw lifecycle subject")
			}
			wrapper := artifacts["package/"+expected.Name]
			if wrapper.Kind != PackageDiskImage || wrapper.MediaType != "application/vnd.nvkr.disk-image.v1" || wrapper.BuildTarget != "" {
				t.Fatalf("wrapper = %+v", wrapper)
			}
			evidence := nodes[expected.Name+"/sbom"]
			if evidence.Kind != NodeSBOM || evidence.Platform != plan.Environment.UtilityPlatform || evidence.Container != plan.Environment.UtilityContainer {
				t.Fatalf("evidence operation = %+v", evidence)
			}
			for _, component := range expected.Components {
				for _, id := range []string{"artifact/" + expected.Name + "/" + component, "result/" + expected.Name + "/" + component} {
					if !containsString(evidence.Inputs, id) || !containsString(nodes[wrapper.Producer].Inputs, id) {
						t.Fatalf("disk evidence or wrapper omits %s", id)
					}
				}
			}
			if !containsString(nodes["package/release"].Inputs, wrapper.ID) || !containsString(nodes["package/release"].Inputs, "sbom/"+expected.Name) {
				t.Fatal("publication omits disk wrapper or component evidence")
			}
			if err := plan.Validate(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestObserveProductionDiskKeepsManifestAndRawDigestsSeparate(t *testing.T) {
	for _, platform := range []string{"linux/amd64", "linux/arm64"} {
		t.Run(platform, func(t *testing.T) {
			plan := diskPublicationPlanFixture(t, platform)
			_, baseArtifacts := planIndex(plan)
			raw := testQCOW2HeaderPayload()
			path := filepath.Join(t.TempDir(), "disk.qcow2")
			if err := os.WriteFile(path, raw, 0o600); err != nil {
				t.Fatal(err)
			}
			// Observation is read-only. Each row gets its own descriptions and
			// producer record while sharing these immutable wrapper bytes.
			wrappers := make(map[string]Artifact)
			for _, wrapperPlatform := range []string{"linux/amd64", "linux/arm64"} {
				wrapper := baseArtifacts["package/"+plan.LifecycleOutputs[0].Name]
				wrapper.Path = filepath.Join(t.TempDir(), "wrapper")
				if _, err := delivery.BuildDiskArtifact(t.Context(), wrapper.Path, delivery.DiskArtifactRequest{
					Path: path, Digest: pipeline.FileDigest(raw), Size: int64(len(raw)), Platform: wrapperPlatform,
					Format: "qcow2", Encryption: "none", ArtifactType: wrapper.MediaType,
				}); err != nil {
					t.Fatal(err)
				}
				wrappers[wrapperPlatform] = wrapper
			}
			descriptor, err := delivery.PayloadDescriptor(t.Context(), wrappers[platform].Path)
			if err != nil {
				t.Fatal(err)
			}
			for _, condition := range []string{"valid", "manifest substituted for raw", "wrong size", "wrong wrapper platform", "canceled",
				"missing raw", "wrong raw producer", "missing wrapper", "wrong wrapper producer", "missing record", "wrong record component", "wrong frozen output"} {
				t.Run(condition, func(t *testing.T) {
					expected := plan.LifecycleOutputs[0]
					artifacts := maps.Clone(baseArtifacts)
					wrapperPlatform := platform
					if condition == "wrong wrapper platform" {
						wrapperPlatform = "linux/amd64"
						if platform == wrapperPlatform {
							wrapperPlatform = "linux/arm64"
						}
					}
					wrapper := wrappers[wrapperPlatform]
					artifacts[wrapper.ID] = wrapper
					record := artifacts["result/"+expected.Name+"/image"]
					record.Path = filepath.Join(t.TempDir(), "result.json")
					artifacts[record.ID] = record
					observed := pipeline.ArtifactResult{Component: "image", OutputType: PackageDiskImage,
						SHA256: pipeline.FileDigest(raw), Size: int64(len(raw))}
					if condition == "manifest substituted for raw" {
						observed.SHA256 = descriptor.Digest
					}
					if condition == "wrong size" {
						observed.Size++
					}
					encoded, err := canonical.Marshal(observed)
					if err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(record.Path, encoded, 0o600); err != nil {
						t.Fatal(err)
					}
					want := e.CodeVerifyFailed
					switch condition {
					case "missing raw":
						delete(artifacts, expected.ArtifactID)
						want = e.CodeReleaseIncomplete
					case "wrong raw producer":
						changed := artifacts[expected.ArtifactID]
						changed.Producer = "sibling/build-image"
						artifacts[expected.ArtifactID] = changed
						want = e.CodeReleaseIncomplete
					case "missing wrapper":
						delete(artifacts, wrapper.ID)
						want = e.CodeReleaseIncomplete
					case "wrong wrapper producer":
						wrapper.Producer = "sibling/package-image"
						artifacts[wrapper.ID] = wrapper
						want = e.CodeReleaseIncomplete
					case "missing record":
						delete(artifacts, record.ID)
						want = e.CodeProvenanceMissing
					case "wrong record component":
						record.Component = "sibling"
						artifacts[record.ID] = record
						want = e.CodeProvenanceMissing
					case "wrong frozen output":
						expected.BuildDigest = "sha256:" + strings.Repeat("9", 64)
						want = e.CodePipelineDrift
					case "canceled":
						want = e.CodeTimeout
					}
					ctx, cancel := context.WithCancel(t.Context())
					defer cancel()
					if condition == "canceled" {
						cancel()
					}
					result, err := ObserveDiskPublicationPayload(ctx, plan, expected, artifacts)
					if condition != "valid" {
						if factoryErrorCode(err) != want || !reflect.DeepEqual(result, delivery.Output{}) {
							t.Fatalf("invalid projection = %+v, %v", result, err)
						}
						if condition == "canceled" && (!errors.Is(err, context.Canceled) || factoryErrorCode(err) != e.CodeTimeout) {
							t.Fatalf("cancellation = %v", err)
						}
						return
					}
					if err != nil || result.Digest != descriptor.Digest || result.Disk == nil || result.Disk.PayloadDigest != observed.SHA256 || result.Digest == result.Disk.PayloadDigest {
						t.Fatalf("projection = %+v, %v", result, err)
					}
				})
			}
		})
	}
}

func TestHostedDiskCompletionRequiresOriginalLiveOwners(t *testing.T) {
	for _, condition := range []string{"nil context", "nil plan", "missing owner", "canceled", "not pipeline-attested"} {
		t.Run(condition, func(t *testing.T) {
			ctx := t.Context()
			plan, owner := &Plan{}, &LocalRunResult{}
			want := e.CodeProvenanceMissing
			switch condition {
			case "nil context":
				ctx, want = nil, e.CodeUsage
			case "nil plan":
				plan = nil
			case "missing owner":
				owner = nil
			case "canceled":
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(ctx)
				cancel()
				want = e.CodeTimeout
			case "not pipeline-attested":
				want = e.CodeEngineCapability
			}
			err := CompleteHostedDiskPublication(ctx, plan, LifecycleOutputPlan{}, owner)
			assertFactoryErrorCode(t, err, want)
			if owner != nil && len(owner.Nodes) != 0 {
				t.Fatal("failed completion recorded successful node outcomes")
			}
		})
	}
}
