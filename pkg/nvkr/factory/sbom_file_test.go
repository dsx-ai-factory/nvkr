// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	authored "github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/sbom"
)

func fileSBOMInputs(t *testing.T, arch, materialKind, scannerName string, scanner catalog.ToolPin) (authored.Definition, authored.Environment, *catalog.Stack) {
	t.Helper()
	platform := "linux/" + arch
	definition, environment, stack := pinnedToolFactoryInputs(t, func(cat *catalog.Catalog, d *authored.Definition) {
		root := cat.Components["recipe"]
		root.OutputType, root.ArtifactPath = "oci-layout", ""
		root.Materials = map[string]string{"recipe.yaml": "recipe"}
		root.ToolArgs = []string{"bundle", "--recipe", `{{.Material "recipe.yaml"}}`, "--deployer", "flux", "--output", "oci-layout:{{.Output}}"}
		if materialKind != "file" {
			material := cat.Components["consumer"]
			material.Materials, material.OutputType = nil, materialKind
			cat.Components["recipe"] = material
		}
		cat.Components["consumer"] = root
		for name, component := range cat.Components {
			component.Platforms = []string{platform}
			if component.ToolExecutable != nil {
				pin := *component.ToolExecutable
				pin.Platform = platform
				component.ToolExecutable = &pin
			}
			cat.Components[name] = component
		}
		if scannerName != "" {
			cat.Tools = map[string]catalog.ToolPin{scannerName: scanner}
		}
		d.SBOMTool = scannerName
		d.Outputs[0].Format = authored.OutputBundle
		d.Outputs[0].Platform = platform
	})
	environment.UtilityPlatform = platform
	environment.Publication = &authored.Publication{RepositoryPrefix: "localhost:5000/nvkr", Anonymous: true, PlainHTTP: true}
	return definition, environment, stack
}

func fileSBOMPlan(t *testing.T, arch, scannerName string, scanner catalog.ToolPin) *Plan {
	t.Helper()
	definition, environment, stack := fileSBOMInputs(t, arch, "file", scannerName, scanner)
	plan, err := Compile(t.Context(), definition, environment, stack, "test")
	if err != nil {
		t.Fatal(err)
	}
	return plan
}

func fileSBOMFixturePin(arch string, script []byte) catalog.ToolPin {
	digest := pipeline.FileDigest(script)
	return catalog.ToolPin{Format: ToolFormatRaw, Platform: "linux/" + arch, ExecutablePath: "syft", URL: "https://example.invalid/syft", ArchiveDigest: digest, ExecutableDigest: digest}
}

func TestFilePayloadBundleAdmission(t *testing.T) {
	for _, arch := range []string{"amd64", "arm64"} {
		t.Run(arch, func(t *testing.T) {
			for _, scenario := range []string{"complete", "scanner input omitted", "scanner node omitted", "archive relabeling", "archive relabeling without scanner", "foreign producer"} {
				t.Run(scenario, func(t *testing.T) {
					scanner := "syft"
					if scenario == "archive relabeling without scanner" {
						scanner = ""
					}
					plan := fileSBOMPlan(t, arch, scanner, fileSBOMFixturePin(arch, []byte("scanner")))
					switch scenario {
					case "scanner input omitted":
						for i := range plan.Graph.Nodes {
							if plan.Graph.Nodes[i].Kind == NodeSBOM {
								plan.Graph.Nodes[i].Inputs = slices.DeleteFunc(plan.Graph.Nodes[i].Inputs, func(id string) bool { return strings.HasPrefix(id, "tool/syft") })
							}
						}
					case "scanner node omitted":
						plan.Graph.Nodes = slices.DeleteFunc(plan.Graph.Nodes, func(n Node) bool { return n.ID == "tool/syft" })
					case "archive relabeling", "archive relabeling without scanner":
						for i := range plan.Graph.Artifacts {
							if plan.Graph.Artifacts[i].ID == "artifact/rendered/recipe" {
								plan.Graph.Artifacts[i].Kind = "tarball"
							}
						}
					case "foreign producer":
						for i := range plan.Graph.Artifacts {
							if plan.Graph.Artifacts[i].ID == "artifact/rendered/recipe" {
								plan.Graph.Artifacts[i].Producer = "rendered/build-consumer"
							}
						}
					}
					err := plan.validateSBOMGraph()
					switch scenario {
					case "complete":
						if err != nil {
							t.Fatal(err)
						}
					case "scanner node omitted":
						assertFactoryErrorCode(t, err, e.CodeProvenanceMissing)
					default:
						assertFactoryErrorCode(t, err, e.CodeEngineCapability)
					}
				})
			}
		})
	}
}

func fileSBOMWorkspace(t *testing.T, plan *Plan) map[string]Artifact {
	t.Helper()
	_, artifacts := planIndex(plan)
	dir := t.TempDir()
	for id, artifact := range artifacts {
		artifact.Path = filepath.Join(dir, artifact.Path)
		artifacts[id] = artifact
	}
	for _, name := range []string{"consumer", "recipe"} {
		payload := artifacts["artifact/rendered/"+name]
		body := []byte("apiVersion: aicr.run/v1beta1\nkind: Recipe\n")
		instruction, err := producerInstructionFor(plan, payload)
		if err != nil {
			t.Fatal(err)
		}
		var validation *pipeline.AICRValidation
		if name == "consumer" {
			if err := os.CopyFS(payload.Path, os.DirFS("../delivery/testdata/aicr-v1.1.2-helm")); err != nil {
				t.Fatal(err)
			}
			body, err = os.ReadFile(filepath.Join(payload.Path, "index.json"))
			if err != nil {
				t.Fatal(err)
			}
			descriptor, layer, err := delivery.ReadArtifact(t.Context(), payload.Path)
			if err != nil {
				t.Fatal(err)
			}
			validation = &pipeline.AICRValidation{ToolDigest: instruction.Digest, IndexDigest: pipeline.FileDigest(body), ManifestDigest: descriptor.Digest, LayerDigest: pipeline.FileDigest(layer)}
		} else if err := writeFactoryFile(t.Context(), payload.Path, body, 0600); err != nil {
			t.Fatal(err)
		}
		result := pipeline.ArtifactResult{Component: name, OutputType: payload.Kind, SHA256: pipeline.FileDigest(body), Size: int64(len(body)), Toolchain: instruction.Toolchain, BuilderType: instruction.BuilderType, Path: instruction.ArtifactPath}
		result.InputDigest, result.AICRValidation = instruction.Digest, validation
		raw, err := canonical.Marshal(result)
		if err != nil {
			t.Fatal(err)
		}
		if err := writeFactoryFile(t.Context(), artifacts["result/rendered/"+name].Path, raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	return artifacts
}

func checkFileSBOMPublication(t *testing.T, plan *Plan, artifacts map[string]Artifact, target, component string, wantObjects int) {
	t.Helper()
	node := planNode(plan, target+"/sbom")
	if err := executeSBOM(t.Context(), plan, node, artifacts, io.Discard); err != nil {
		t.Fatal(err)
	}
	objects, err := sbomPublicationObjects(t.Context(), plan, artifacts[node.Outputs[0]], artifacts, func(path string) (string, error) { return path, nil })
	if err != nil || len(objects) != wantObjects {
		t.Fatalf("publication objects=%d error=%v", len(objects), err)
	}
	var found bool
	for _, object := range objects {
		if object.Kind != "sbom" {
			continue
		}
		var bom sbom.BOM
		if err := canonical.UnmarshalExact(bytes.TrimSpace(object.Bytes), &bom); err != nil {
			t.Fatal(err)
		}
		if bom.Metadata.Component.Name != component {
			continue
		}
		found = true
		props := map[string]string{}
		for _, p := range bom.Metadata.Props {
			props[p.Name] = p.Value
		}
		result, err := readProducerResult(t.Context(), artifacts["result/"+target+"/"+component].Path)
		if err != nil {
			t.Fatal(err)
		}
		if props["nvkr:dependencyInspection"] != sbom.FilePayloadMethod || props["nvkr:dependencyScannerDigest"] != toolExecutableDigest(plan, sbomToolName(plan, node)) || "sha256:"+bom.Metadata.Component.Hashes[0].Content != result.SHA256 {
			t.Fatalf("file scan lost its bindings: %+v", bom)
		}
	}
	if !found {
		t.Fatal("file producer evidence absent")
	}
}

func TestFilePayloadBundleScannerAndPublication(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("held scanner execution is Linux-only")
	}
	script := []byte("#!/bin/sh\n[ \"$(cat \"${2#file:}\")\" = 'apiVersion: aicr.run/v1beta1\nkind: Recipe' ] || exit 31\nprintf '%s' '{\"bomFormat\":\"CycloneDX\",\"specVersion\":\"1.5\",\"components\":[]}'\n")
	plan := fileSBOMPlan(t, runtime.GOARCH, "syft", fileSBOMFixturePin(runtime.GOARCH, script))
	artifacts := fileSBOMWorkspace(t, plan)
	if err := writeFactoryFile(t.Context(), artifacts["tool/syft"].Path, script, 0700); err != nil {
		t.Fatal(err)
	}
	checkFileSBOMPublication(t, plan, artifacts, "rendered", "recipe", 3)
}

// This opt-in test downloads the existing catalog pin and executes it natively.
// The hosted matrix runs it independently on AMD64 and ARM64; no emulation.
func TestFilePayloadBundleRealSyft(t *testing.T) {
	if os.Getenv("NVKR_TEST_FILE_SBOM") != "1" {
		t.Skip("set NVKR_TEST_FILE_SBOM=1 for the native pinned Syft scan")
	}
	if runtime.GOOS != "linux" || (runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64") {
		t.Fatal("file scanner integration requires native Linux AMD64 or ARM64")
	}
	maintained, err := LoadPlanContext(t.Context(), "../../../.github/nvkr-run-nvke/plan.json")
	if err != nil {
		t.Fatal(err)
	}
	pin, err := maintained.CatalogSnapshot.SelectTool(maintained.Definition.SBOMTool, "linux/"+runtime.GOARCH)
	if err != nil {
		t.Fatal(err)
	}
	plan := fileSBOMPlan(t, runtime.GOARCH, maintained.Definition.SBOMTool, pin)
	artifacts := fileSBOMWorkspace(t, plan)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	toolID := "tool/" + sbomToolName(plan, planNode(plan, "rendered/sbom"))
	if err := executeToolAcquire(ctx, planNode(plan, toolID), artifacts[toolID], io.Discard); err != nil {
		t.Fatal(err)
	}
	checkFileSBOMPublication(t, plan, artifacts, "rendered", "recipe", 3)
	t.Logf("native linux/%s file scan and publication evidence accepted; scanner %s", runtime.GOARCH, pin.ExecutableDigest)
}

func TestFilePayloadPublicationRefusesEvidenceSubstitution(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("held scanner execution is Linux-only")
	}
	script := []byte("#!/bin/sh\nprintf '%s' '{\"bomFormat\":\"CycloneDX\",\"specVersion\":\"1.5\",\"components\":[]}'\n")
	for _, scenario := range []string{"composition only", "wrong scanner", "archive relabeling", "sibling subject"} {
		t.Run(scenario, func(t *testing.T) {
			plan := fileSBOMPlan(t, runtime.GOARCH, "syft", fileSBOMFixturePin(runtime.GOARCH, script))
			artifacts := fileSBOMWorkspace(t, plan)
			if err := writeFactoryFile(t.Context(), artifacts["tool/syft"].Path, script, 0700); err != nil {
				t.Fatal(err)
			}
			checkFileSBOMPublication(t, plan, artifacts, "rendered", "recipe", 3)
			set := artifacts["sbom/rendered"]
			bomPath := filepath.Join(set.Path, "recipe.cdx.json")
			raw, err := os.ReadFile(bomPath)
			if err != nil {
				t.Fatal(err)
			}
			var bom sbom.BOM
			if err := canonical.UnmarshalExact(bytes.TrimSpace(raw), &bom); err != nil {
				t.Fatal(err)
			}
			switch scenario {
			case "composition only":
				bom.Dependencies = nil
				bom.Metadata.Props = slices.DeleteFunc(bom.Metadata.Props, func(p sbom.Property) bool {
					return p.Name == "nvkr:dependencyInspection" || p.Name == "nvkr:dependencyScannerDigest"
				})
			case "wrong scanner":
				for i := range bom.Metadata.Props {
					if bom.Metadata.Props[i].Name == "nvkr:dependencyScannerDigest" {
						bom.Metadata.Props[i].Value = "sha256:" + strings.Repeat("e", 64)
					}
				}
			case "archive relabeling":
				// Keep the correct scanner pin and use another admitted scanner
				// method. Only publication's exact file-method check rejects this.
				ref := "pkg:generic/substituted-package@1"
				bom.Components = []sbom.Component{{Type: "library", Name: "substituted-package", Version: "1", PURL: ref, BOMRef: ref}}
				bom.Dependencies[0].DependsOn = []string{ref}
				for i := range bom.Metadata.Props {
					if bom.Metadata.Props[i].Name == "nvkr:dependencyInspection" {
						bom.Metadata.Props[i].Value = "syft-cyclonedx/v1"
					}
				}
				for i := range bom.Metadata.Component.Properties {
					if bom.Metadata.Component.Properties[i].Name == "nvkr:outputType" {
						bom.Metadata.Component.Properties[i].Value = "tarball"
					}
				}
			case "sibling subject":
				bom.Metadata.Component.Hashes[0].Content = strings.Repeat("e", 64)
				bom.Metadata.Component.BOMRef = "artifact:" + bom.Metadata.Component.Hashes[0].Content
				bom.Dependencies[0].Ref = bom.Metadata.Component.BOMRef
			}
			// Give the substituted document a matching index digest: finalization must
			// enforce the selected file scan independently of blob-integrity checks.
			replaceFileSBOM(t, set, &bom)
			_, err = sbomPublicationObjects(t.Context(), plan, set, artifacts, func(path string) (string, error) { return path, nil })
			assertFactoryErrorCode(t, err, e.CodeVerifyFailed)
		})
	}
}

func replaceFileSBOM(t *testing.T, set Artifact, bom *sbom.BOM) {
	t.Helper()
	raw, err := bom.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(set.Path, "recipe.cdx.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	indexPath := filepath.Join(set.Path, "index.json")
	raw, err = os.ReadFile(indexPath)
	if err != nil {
		t.Fatal(err)
	}
	var index sbom.Index
	if err := canonical.UnmarshalExact(bytes.TrimSpace(raw), &index); err != nil {
		t.Fatal(err)
	}
	var found bool
	for i := range index.Entries {
		if index.Entries[i].Artifact == "recipe" {
			found = true
			index.Entries[i].SBOMDigest, err = bom.Digest()
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	if !found {
		t.Fatal("material SBOM index entry absent")
	}
	raw, err = canonical.Marshal(index)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(indexPath, raw, 0600); err != nil {
		t.Fatal(err)
	}
}

func checkCompositionSubstitution(t *testing.T, plan *Plan, artifacts map[string]Artifact) {
	t.Helper()
	set := artifacts["sbom/rendered"]
	raw, err := os.ReadFile(filepath.Join(set.Path, "recipe.cdx.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, scenario := range []string{"scanner inventory", "scannerless method"} {
		t.Run(scenario, func(t *testing.T) {
			var bom sbom.BOM
			if err := canonical.UnmarshalExact(bytes.TrimSpace(raw), &bom); err != nil {
				t.Fatal(err)
			}
			pin := "sha256:" + strings.Repeat("e", 64)
			if scenario == "scannerless method" {
				// This method needs no scanner pin, so only the inspection-property
				// and dependency-edge checks can refuse the substituted inventory.
				scanned, err := sbom.WithDependencies(&bom, []sbom.Component{{Type: "library", Name: "substituted-package", Version: "1", PURL: "pkg:generic/substituted-package@1"}}, "helm-manifests/v1", "")
				if err != nil {
					t.Fatal(err)
				}
				bom = *scanned
			} else {
				// Supply a well-formed file scan even for a non-file material:
				// publication must enforce the planned composition-only shape.
				for i := range bom.Metadata.Component.Properties {
					if bom.Metadata.Component.Properties[i].Name == "nvkr:outputType" {
						bom.Metadata.Component.Properties[i].Value = "file"
					}
				}
				scanned, err := sbom.WithDependencies(&bom, nil, sbom.FilePayloadMethod, pin)
				if err != nil {
					t.Fatal(err)
				}
				bom = *scanned
			}
			replaceFileSBOM(t, set, &bom)
			_, err := sbomPublicationObjects(t.Context(), plan, set, artifacts, func(path string) (string, error) { return path, nil })
			assertFactoryErrorCode(t, err, e.CodeVerifyFailed)
		})
	}
}

func fileSBOMInventoryScanner(arch string, script []byte) func(*authored.Definition, *authored.Environment, *catalog.Catalog) {
	return func(d *authored.Definition, environment *authored.Environment, cat *catalog.Catalog) {
		d.SBOMTool = "syft"
		environment.UtilityPlatform = "linux/" + arch
		cosign := cat.Tools["cosign"]
		cosign.Platform = environment.UtilityPlatform
		cat.Tools["cosign"] = cosign
		cat.Tools["syft"] = fileSBOMFixturePin(arch, script)
	}
}

func TestFilePayloadInventoryProducerAdmission(t *testing.T) {
	for _, arch := range []string{"amd64", "arm64"} {
		t.Run(arch, func(t *testing.T) {
			d, environment, stack := inventoryProducerInputs(t, "linux/"+arch)
			fileSBOMInventoryScanner(arch, []byte("scanner"))(&d, &environment, stack.Catalog)
			stack, err := catalog.ApplyStack(stack.Catalog)
			if err != nil {
				t.Fatal(err)
			}
			plan, err := Compile(t.Context(), d, environment, stack, "test")
			if err != nil {
				t.Fatal(err)
			}
			_, artifacts := planIndex(plan)
			kind, err := plan.sbomPayloadKind(artifacts["artifact/inventory/inventory"])
			if err != nil || kind != "file" {
				t.Fatalf("inventory kind=%q error=%v", kind, err)
			}
			if !containsString(planNode(plan, "inventory/sbom").Inputs, "tool/syft") {
				t.Fatal("inventory scan omitted selected scanner")
			}
			relabeled := artifacts["artifact/inventory/inventory"]
			relabeled.Kind = "tarball"
			_, err = plan.sbomPayloadKind(relabeled)
			assertFactoryErrorCode(t, err, e.CodeEngineCapability)
		})
	}
}

func TestFilePayloadInventoryScannerAndPublication(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("held scanner execution is Linux-only")
	}
	script := []byte("#!/bin/sh\nprintf '%s' '{\"bomFormat\":\"CycloneDX\",\"specVersion\":\"1.5\",\"components\":[]}'\n")
	plan, artifacts := inventoryProducerWorkspace(t, "linux/"+runtime.GOARCH, fileSBOMInventoryScanner(runtime.GOARCH, script))
	node := planNode(plan, "inventory/build-inventory")
	_, instruction, err := plan.producerInstruction(node)
	if err != nil {
		t.Fatal(err)
	}
	if err := executeInventoryProducer(t.Context(), inventoryFixturePlan(plan, artifacts), node, instruction); err != nil {
		t.Fatal(err)
	}
	if err := writeFactoryFile(t.Context(), artifacts["tool/syft"].Path, script, 0700); err != nil {
		t.Fatal(err)
	}
	checkFileSBOMPublication(t, plan, artifacts, "inventory", "inventory", 2)
}

func TestFilePayloadCatalogPins(t *testing.T) {
	plan, err := LoadPlanContext(t.Context(), "../../../.github/nvkr-run-nvke/plan.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, platform := range []string{"linux/amd64", "linux/arm64"} {
		t.Run(platform, func(t *testing.T) {
			pin, err := plan.CatalogSnapshot.SelectTool(plan.Definition.SBOMTool, platform)
			if err != nil {
				t.Fatal(err)
			}
			if pin.Platform != platform || !canonical.IsDigest(pin.ExecutableDigest) || !canonical.IsDigest(pin.ArchiveDigest) {
				t.Fatalf("missing exact native scanner pin: %+v", pin)
			}
		})
	}
}

func TestFilePayloadBundleMaterialsRetainComposition(t *testing.T) {
	for _, kind := range []string{"file", "tarball", "host-package"} {
		scanners := []string{""}
		if kind != "file" {
			scanners = append(scanners, "syft")
		}
		for _, scanner := range scanners {
			t.Run(kind+"/scanner="+scanner, func(t *testing.T) {
				d, environment, stack := fileSBOMInputs(t, "amd64", kind, scanner, fileSBOMFixturePin("amd64", []byte("scanner")))
				plan, err := Compile(t.Context(), d, environment, stack, "test")
				if scanner != "" {
					assertFactoryErrorCode(t, err, e.CodeEngineCapability)
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				artifacts := fileSBOMWorkspace(t, plan)
				node := planNode(plan, "rendered/sbom")
				if err := executeSBOM(t.Context(), plan, node, artifacts, io.Discard); err != nil {
					t.Fatal(err)
				}
				objects, err := sbomPublicationObjects(t.Context(), plan, artifacts[node.Outputs[0]], artifacts, func(path string) (string, error) { return path, nil })
				if err != nil || len(objects) != 3 {
					t.Fatalf("composition publication objects=%d error=%v", len(objects), err)
				}
				var found bool
				for _, object := range objects {
					if object.Kind != "sbom" {
						continue
					}
					var bom sbom.BOM
					if err := canonical.UnmarshalExact(bytes.TrimSpace(object.Bytes), &bom); err != nil {
						t.Fatal(err)
					}
					if bom.Metadata.Component.Name != "recipe" {
						continue
					}
					found = true
					for _, property := range bom.Metadata.Props {
						if property.Name == "nvkr:dependencyInspection" || property.Name == "nvkr:dependencyScannerDigest" {
							t.Fatal("composition evidence claims scanner inspection")
						}
					}
				}
				if !found {
					t.Fatal("material composition document absent")
				}
				checkCompositionSubstitution(t, plan, artifacts)
			})
		}
	}
}
