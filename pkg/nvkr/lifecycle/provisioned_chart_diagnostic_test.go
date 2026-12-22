// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"slices"
	"testing"

	"github.com/dsx-ai-factory/nvkr/internal/testutil/nvkefixture"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/factory"
)

func TestProvisionedChartDiagnosticCompiles(t *testing.T) {
	t.Chdir(nvkefixture.Root(t))
	for _, tc := range []struct {
		directory string
		check     func(*testing.T, *factory.Plan)
	}{
		{"provisioned-provider-chart", checkProviderChartPlan},
		{"seed-postgresql-chart", checkSeedChartPlan},
	} {
		t.Run(tc.directory, func(t *testing.T) {
			checkChartDiagnostic(t, "testdata/"+tc.directory+"/definition.yaml", tc.check)
		})
	}
}

func checkProviderChartPlan(t *testing.T, plan *factory.Plan) {
	t.Helper()
	outputs := plan.LifecycleOutputs
	if len(outputs) != 2 || outputs[0].Name != "cluster-api-provider-provisioned" ||
		outputs[1].Name != "provisioned-provider-chart" || outputs[1].Kind != OutputHelm ||
		!slices.Equal(outputs[1].Components, []string{"cluster-api-provider-provisioned-chart"}) {
		t.Fatalf("unexpected provider selection: %+v", outputs)
	}
	for _, node := range plan.Graph.Nodes {
		if node.HelmImage == nil || node.HelmImage.Chart != "." {
			continue
		}
		manager := node.HelmImage.Images["manager"]
		if len(node.HelmImage.Images) != 1 ||
			manager.From != "package/cluster-api-provider-provisioned" ||
			manager.Values.Digest != "manager.image.digest" {
			t.Fatalf("unexpected manager image binding: %+v", node.HelmImage)
		}
		return
	}
	t.Fatal("no chart image binding in the diagnostic Plan")
}

func checkSeedChartPlan(t *testing.T, plan *factory.Plan) {
	t.Helper()
	outputs := plan.LifecycleOutputs
	if len(outputs) != 1 || outputs[0].Name != "seed-postgresql" || outputs[0].Kind != OutputHelm ||
		!slices.Equal(outputs[0].Components, []string{"seed-postgresql-chart"}) {
		t.Fatalf("unexpected chart selection: %+v", outputs)
	}
}

func checkChartDiagnostic(t *testing.T, path string, check func(*testing.T, *factory.Plan)) {
	t.Helper()
	for _, arch := range []string{"amd64", "arm64"} {
		t.Run(arch, func(t *testing.T) {
			def, err := LoadDefinition(t.Context(), path)
			if err != nil {
				t.Fatal(err)
			}
			if arch == "arm64" {
				for i := range def.InternalTools {
					def.InternalTools[i].Platform = "linux/arm64"
				}
				for i := range def.Outputs {
					def.Outputs[i].Platform = "linux/arm64"
				}
			}
			envPath := "docs/examples/nvke-tutorial/environment-local-" + arch + ".yaml"
			env, err := LoadEnvironment(t.Context(), envPath)
			if err != nil {
				t.Fatal(err)
			}
			plan, err := Compile(t.Context(), path, def, envPath, env, "test")
			if err != nil {
				t.Fatal(err)
			}
			check(t, plan)
		})
	}
}
