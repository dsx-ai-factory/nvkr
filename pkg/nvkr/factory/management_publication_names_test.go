// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/internal/testutil/nvkefixture"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
	"sigs.k8s.io/yaml"
)

// These are the admitted producer names copied into publication membership,
// build subjects, inventory evidence and the signed composition. This test does
// not execute a producer, sign a Release or claim native runtime acceptance.
func TestManagementPublicationProducerNames(t *testing.T) {
	wantByOutput := map[string][]string{
		"management-seed-provisioned": {"management-inventory", "seed-provisioned", "seed-provisioned-recipe"},
		"management-site-capnico":     {"management-inventory", "site-capnico", "site-capnico-recipe"},
	}
	suffixed := regexp.MustCompile(`"(?:management-(?:aicr|inventory|runtime)|(?:site-capnico|seed-provisioned)(?:-recipe)?)-(?:amd64|arm64)"`)
	for _, lane := range []string{"nvke", "nvke-nightly"} {
		t.Run(lane, func(t *testing.T) {
			plan, err := LoadPlanContext(t.Context(), filepath.Join("../../..", ".github/nvkr-run-"+lane, "plan.json"))
			if err != nil {
				t.Fatal(err)
			}
			checkNames := func(surface string, value any) {
				t.Helper()
				raw, err := json.Marshal(value)
				if err != nil {
					t.Fatal(err)
				}
				if match := suffixed.Find(raw); match != nil {
					t.Fatalf("%s exposes platform-suffixed management producer %s", surface, match)
				}
			}
			checkNames("signed composition", plan.Composition)
			found := make(map[string]bool)
			for _, output := range plan.LifecycleOutputs {
				want, ok := wantByOutput[output.Name]
				if !ok {
					continue
				}
				found[output.Name] = true
				checkNames("Release output membership", output.Components)
				if !slices.Equal(output.Components, want) {
					t.Fatalf("management Release membership = %v, want %v", output.Components, want)
				}
				// Use an explicit synthetic observed digest to isolate the producer
				// names in the real contentSubject projection from runtime evidence.
				observed := delivery.Output{Name: output.Name, Kind: output.Kind, BuildDigest: output.BuildDigest,
					Digest: "sha256:" + strings.Repeat("a", 64), Components: slices.Clone(output.Components)}
				content, err := delivery.ContentDigest([]delivery.Output{observed})
				if err != nil {
					t.Fatal(err)
				}
				observed.Components = slices.Clone(want)
				expected, err := delivery.ContentDigest([]delivery.Output{observed})
				if err != nil || content != expected {
					t.Fatalf("contentSubject does not bind the neutral producer names: %v", err)
				}
				observed.Components[0] += "-amd64"
				changed, err := delivery.ContentDigest([]delivery.Output{observed})
				if err != nil || changed == content {
					t.Fatalf("contentSubject lost producer-name binding: %v", err)
				}
			}
			if len(found) != len(wantByOutput) {
				t.Fatal("management output absent")
			}
			inventory := make(map[string]int)
			for _, build := range plan.Builds {
				if !found[build.Name] {
					continue
				}
				checkNames("build subjects and bundle producer", build.Components)
				for _, node := range build.Graph.Nodes {
					checkNames("producer and inventory bindings", node)
					checkManagementNativeTool(t, node, "linux/amd64")
					if node.Inventory != nil {
						inventory[build.Name]++
						if node.Component != "management-inventory" {
							t.Fatalf("inventory evidence component = %q", node.Component)
						}
					}
				}
			}
			for name := range wantByOutput {
				if inventory[name] != 1 {
					t.Fatalf("%s: expected one inventory producer, got %d", name, inventory[name])
				}
			}
		})
	}
}

func TestManagementSharedProducersCompileOnARM64(t *testing.T) {
	plan, err := CompileAuthoredFiles(t.Context(), nvkefixture.Root(t),
		"inputs/definitions/management-clusters/management-local-arm64.json",
		"inputs/environments/local-management-arm64.json", "test")
	if err != nil {
		t.Fatal(err)
	}
	count := make(map[string]int)
	for _, build := range plan.Builds {
		if build.Name != "site-capnico" && build.Name != "seed-provisioned" {
			continue
		}
		if !slices.Equal(build.Components, []string{"management-inventory", build.Name, build.Name + "-recipe"}) {
			t.Fatalf("ARM64 uses different producers: %v", build.Components)
		}
		for _, node := range build.Graph.Nodes {
			checkManagementNativeTool(t, node, "linux/arm64")
			if node.BuilderType == ir.BuilderPinnedTool {
				count[build.Name]++
			}
		}
	}
	if count["site-capnico"] != 2 || count["seed-provisioned"] != 2 {
		t.Fatalf("expected recipe and bundle producers for each config, got %v", count)
	}
}

func checkManagementNativeTool(t *testing.T, node ir.Node, platform string) {
	t.Helper()
	if node.BuilderType != ir.BuilderPinnedTool {
		return
	}
	if node.Tool != "management-aicr" || node.Platform != platform || node.ToolchainProducer == nil ||
		node.ToolchainProducer.Name != "management-runtime" || node.ToolchainProducer.Platform != platform {
		t.Fatalf("producer %s lost its native tool/runtime binding: %+v", node.Component, node)
	}
	// Both platform pins share the tool name, so bind the lowered executable to
	// the locked entry for this platform.
	raw, err := os.ReadFile("../../../inputs/catalogs/management-clusters/pins.lock.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var lock struct {
		Pins map[string]struct {
			Tools []struct {
				Platform         string `json:"platform"`
				URL              string `json:"url"`
				ArchiveDigest    string `json:"archiveDigest"`
				ExecutableDigest string `json:"executableDigest"`
				ExecutablePath   string `json:"executablePath"`
			} `json:"tools"`
		} `json:"pins"`
	}
	if err := yaml.Unmarshal(raw, &lock); err != nil {
		t.Fatal(err)
	}
	for _, tool := range lock.Pins["management-aicr"].Tools {
		if tool.Platform != platform {
			continue
		}
		if node.Digest != tool.ExecutableDigest || node.Artifact != tool.URL || node.ExecutableArchive == nil ||
			node.ExecutableArchive.Digest != tool.ArchiveDigest || node.ExecutableArchive.Member != tool.ExecutablePath {
			t.Fatalf("producer %s does not carry the locked %s executable: digest %s, artifact %s, archive %+v",
				node.Component, platform, node.Digest, node.Artifact, node.ExecutableArchive)
		}
		return
	}
	t.Fatalf("management-aicr has no locked %s executable", platform)
}
