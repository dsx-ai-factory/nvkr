// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"slices"
	"testing"
)

func TestProvisionedChartDiagnosticCompiles(t *testing.T) {
	t.Chdir("../../..")
	const path = "testdata/provisioned-provider-chart/definition.yaml"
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
			outputs := plan.LifecycleOutputs
			if len(outputs) != 1 || outputs[0].Name != "provisioned-provider-chart" ||
				!slices.Equal(outputs[0].Components, []string{"cluster-api-provider-provisioned-chart"}) {
				t.Fatalf("unexpected chart selection: %+v", outputs)
			}
		})
	}
}
