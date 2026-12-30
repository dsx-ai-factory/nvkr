// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package qualification

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/factory"
)

func TestQualificationRejectsGitHubCarrierBeforeOutput(t *testing.T) {
	original, policy := generationOperatorToolsFixture(t, "per-output-v1")
	environment := original.Environment.Clone()
	environment.GitHubCarrier = definition.GitHubCarrierPlatformToken
	environment.Publication.CredentialRef = "github:GITHUB_TOKEN"
	stack, err := catalog.ApplyStack(original.CatalogSnapshot)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := factory.Compile(t.Context(), original.Definition, environment, stack, original.GeneratorVersion)
	if err != nil {
		t.Fatal(err)
	}
	if err := plan.Validate(); err != nil {
		t.Fatal(err)
	}
	t.Run("render", func(t *testing.T) {
		bundle, err := RenderWorkflows(t.Context(), plan, policy, "qualification.yaml")
		requireCode(t, err, e.CodeEngineCapability)
		if bundle != nil || !strings.Contains(err.Error(), "does not support githubCarrier") {
			t.Fatalf("expected carrier admission without output, got %v / %v", bundle, err)
		}
	})
	t.Run("generate before Definition access", func(t *testing.T) {
		root := t.TempDir()
		for name, value := range map[string]any{"environment.yaml": environment, "qualification.yaml": policy} {
			raw, err := json.Marshal(value)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(root, name), raw, 0600); err != nil {
				t.Fatal(err)
			}
		}
		t.Chdir(root)
		output := filepath.Join(root, "output")
		_, err := GenerateFiles(t.Context(), "absent-definition.yaml", "environment.yaml", "qualification.yaml", plan.GeneratorVersion, factory.EngineGitHub, output, false)
		requireCode(t, err, e.CodeEngineCapability)
		if !strings.Contains(err.Error(), "does not support githubCarrier") {
			t.Fatalf("wrong admission boundary: %v", err)
		}
		if _, err := os.Stat(output); !os.IsNotExist(err) {
			t.Fatalf("qualification refusal touched output: %v", err)
		}
	})
}
