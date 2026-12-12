// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package client_test

import (
	"os"
	"path/filepath"
	"testing"

	client "github.com/dsx-ai-factory/nvkr/client/v1"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestSDKDryRunPreparationRefusesSourceAcquisition(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)
	t.Setenv("PATH", "")
	for _, input := range []struct{ definition, environment string }{
		{"docs/examples/nvke-module-tags/definition.yaml", "docs/examples/nvke-module-tags/environment-local.yaml"},
		{"docs/examples/nvke-tutorial/definition-arm64.yaml", "docs/examples/nvke-tutorial/environment-local-arm64.yaml"},
	} {
		t.Run(input.definition, func(t *testing.T) {
			prepared, err := client.New().PrepareLifecycleRun(t.Context(), input.definition, input.environment,
				"test", "preview", client.PreparationOptions{DryRun: true})
			requireLifecycleCode(t, err, e.CodeEngineCapability)
			if prepared != nil {
				t.Fatal("refused SDK preview exposed a prepared Run")
			}
		})
	}
	if _, err := os.Stat(filepath.Join(".nvkr", "runs", "preview")); !os.IsNotExist(err) {
		t.Fatalf("refused SDK preview created an attempt: %v", err)
	}
}
