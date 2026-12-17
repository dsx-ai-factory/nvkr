// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package buildgraph_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/factory"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
)

// This opt-in integration authenticates the source-owned chart pin set through
// actual Git acquisition. Static completeness is not runtime admission or a
// successful runtime build. Ordinary tests check the disk outputs and
// independently resolve and compile each native runtime image.
func TestMaintainedNVKEAllOutputGraphs(t *testing.T) {
	t.Chdir("../../..")
	const root = "inputs/definitions/nvke"
	authored, err := definition.LoadDefinition(t.Context(), filepath.Join(root, "definition.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	runtimeCatalog, err := catalog.LoadContext(t.Context(), catalog.Dir("inputs/catalogs/runtime-dependencies"))
	if err != nil {
		t.Fatal(err)
	}
	isRuntime := func(output definition.DefinitionOutput) bool {
		if len(output.Components) != 1 {
			return false
		}
		_, ok := runtimeCatalog.Components[output.Components[0]]
		return ok
	}
	declaredImages := map[string]bool{}
	disks := map[string]string{
		"nvke-node-fde-amd64": "linux/amd64", "nvke-node-fde-arm64": "linux/arm64",
		"nvke-node-image-amd64": "linux/amd64", "nvke-node-image-arm64": "linux/arm64",
	}
	declaredDisks := 0
	for _, output := range authored.Outputs {
		if isRuntime(output) {
			component := output.Components[0]
			if declaredImages[component] || !slices.Equal(output.Platforms, []string{"linux/amd64", "linux/arm64"}) {
				t.Fatalf("expected one dual-platform index for %s", component)
			}
			declaredImages[component] = true
		}
		if output.Format == definition.OutputDiskImage {
			if disks[output.Name] != output.Platform {
				t.Fatalf("unexpected disk output %s/%s", output.Name, output.Platform)
			}
			declaredDisks++
		}
	}
	// Seed PostgreSQL is catalog-only until the management bundle is selected.
	const seed = "seed-postgresql-image"
	if declaredImages[seed] {
		t.Fatal("seed PostgreSQL unexpectedly selected; drop its catalog-only exemption")
	}
	for component := range runtimeCatalog.Components {
		if !declaredImages[component] && component != seed {
			t.Fatalf("missing runtime image index for %s", component)
		}
	}
	if declaredDisks != len(disks) {
		t.Fatal("both native architectures must retain FDE and non-FDE outputs")
	}
	if os.Getenv("NVKR_TEST_NVKE_ALL_OUTPUT_GRAPHS") != "1" {
		t.Skip("explicit pinned-source Git integration was not requested; native image graphs are tested separately")
	}
	environmentPath := filepath.Join(root, "../../environments/github-release.yaml")
	environment, err := definition.LoadEnvironment(t.Context(), environmentPath)
	if err != nil {
		t.Fatal(err)
	}
	// Exercise production's ordered overlay admission and complete cross-output
	// packaging graph, not a test-owned catalog loader that omits overlays.
	plan, err := factory.CompileDocuments(t.Context(), filepath.Join(root, "definition.yaml"), authored,
		environmentPath, environment, "test")
	if err != nil {
		t.Fatal(err)
	}
	if err := plan.Graph.Validate(); err != nil {
		t.Fatal(err)
	}
	if len(plan.Builds) != nvkeBuildCount(authored) || len(plan.LifecycleOutputs) != len(authored.Outputs) {
		t.Fatal("compiled Plan does not preserve every required output")
	}
	builds := make(map[string]factory.BuildPlan, len(plan.Builds))
	for _, build := range plan.Builds {
		if _, duplicate := builds[build.Name]; duplicate {
			t.Fatalf("duplicate compiled Build %q", build.Name)
		}
		builds[build.Name] = build
	}
	if len(plan.InternalTools) != len(authored.InternalTools) {
		t.Fatalf("compiled %d internal tools, want %d", len(plan.InternalTools), len(authored.InternalTools))
	}
	if _, ok := builds["internal/capnico-chart-runtime"]; !ok {
		t.Fatal("missing internal chart runtime build")
	}
	for _, tool := range authored.InternalTools {
		build, ok := builds["internal/"+tool.Name]
		if !ok || build.Graph == nil || build.Graph.Platform != tool.Platform {
			t.Fatalf("missing internal tool %s on %s", tool.Name, tool.Platform)
		}
		if err := build.Graph.Validate(); err != nil {
			t.Fatal(err)
		}
	}
	for _, output := range authored.Outputs {
		if output.Derived != nil {
			continue
		}
		t.Run(output.Name, func(t *testing.T) {
			if len(output.Platforms) != 0 {
				for _, platform := range output.Platforms {
					build, ok := builds[output.Name+"/"+platform]
					if !ok || build.Graph == nil || build.Graph.Platform != platform {
						t.Fatalf("aggregate native build missing: %s", platform)
					}
					if err := build.Graph.Validate(); err != nil {
						t.Fatal(err)
					}
					if isRuntime(output) {
						pulls := 0
						for _, node := range build.Graph.Nodes {
							if node.Kind == ir.KindPull && node.OutputType == "oci-image" {
								pulls++
							}
						}
						if pulls != 1 {
							t.Fatalf("image child has %d acquired producers", pulls)
						}
					}
				}
				return
			}
			build, ok := builds[output.Name]
			if !ok || build.Graph == nil || build.Graph.Platform != output.Platform {
				t.Fatal("named output or native platform missing from compiled Plan")
			}
			if err := build.Graph.Validate(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func nvkeBuildCount(doc definition.Definition) int {
	count := len(doc.InternalTools)
	for _, output := range doc.Outputs {
		if output.Derived == nil {
			// Count platforms independently of production platform expansion.
			count += max(1, len(output.Platforms))
		}
	}
	return count
}
