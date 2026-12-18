// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"encoding/json"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
)

// These are the admitted producer names copied into publication membership,
// build subjects, inventory evidence and the signed composition. This test does
// not execute a producer, sign a Release or claim native runtime acceptance.
func TestManagementPublicationProducerNames(t *testing.T) {
	want := []string{"management-inventory", "site-capnico", "site-capnico-recipe"}
	suffixed := regexp.MustCompile(`"(?:management-(?:aicr|inventory|runtime)|site-capnico(?:-recipe)?)-(?:amd64|arm64)"`)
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
			found := false
			for _, output := range plan.LifecycleOutputs {
				if output.Name != "management-site-capnico" {
					continue
				}
				found = true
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
			if !found {
				t.Fatal("management output absent")
			}
			inventory := 0
			for _, build := range plan.Builds {
				if build.Name != "management-site-capnico" {
					continue
				}
				checkNames("build subjects and bundle producer", build.Components)
				for _, node := range build.Graph.Nodes {
					checkNames("producer and inventory bindings", node)
					checkManagementNativeTool(t, node, "linux/amd64")
					if node.Inventory != nil {
						inventory++
						if node.Component != "management-inventory" {
							t.Fatalf("inventory evidence component = %q", node.Component)
						}
					}
				}
			}
			if inventory != 1 {
				t.Fatalf("expected one inventory producer, got %d", inventory)
			}
		})
	}
}

func TestManagementSharedProducersCompileOnARM64(t *testing.T) {
	root, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	plan, err := CompileAuthoredFiles(t.Context(), root,
		"inputs/definitions/management-clusters/site-capnico-local-arm64.json",
		"inputs/environments/local-management-arm64.json", "test")
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, build := range plan.Builds {
		if build.Name != "site-capnico" {
			continue
		}
		if !slices.Equal(build.Components, []string{"management-inventory", "site-capnico", "site-capnico-recipe"}) {
			t.Fatalf("ARM64 uses different producers: %v", build.Components)
		}
		for _, node := range build.Graph.Nodes {
			checkManagementNativeTool(t, node, "linux/arm64")
			if node.BuilderType == ir.BuilderPinnedTool {
				count++
			}
		}
	}
	if count != 2 {
		t.Fatalf("expected recipe and bundle producers, got %d", count)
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
}
