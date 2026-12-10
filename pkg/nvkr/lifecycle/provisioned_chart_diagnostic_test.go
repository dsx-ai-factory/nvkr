// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import "testing"

func TestProvisionedChartDiagnosticCompiles(t *testing.T) {
	t.Chdir("../../..")
	const definition = "testdata/provisioned-provider-chart/definition.yaml"
	const environment = "docs/examples/nvke-tutorial/environment-local-amd64.yaml"
	plan, err := CompileFiles(t.Context(), definition, environment, "test")
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.LifecycleOutputs) != 1 || plan.LifecycleOutputs[0].Name != "provisioned-provider-chart" {
		t.Fatalf("expected only the provisioned provider chart, got %v", plan.LifecycleOutputs)
	}
}
