// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/factory"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/testinput"
)

func TestArtifactTestInputCommand(t *testing.T) {
	lifecycleCommandRepo(t)
	const path = ".github/nvkr-run-nvke/plan.json"
	raw, err := invokeLifecycleCLI(t, "run", "artifact-test-inputs", "--plan", path)
	if err != nil {
		t.Fatal(err)
	}
	record, err := testinput.Decode([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	plan, err := factory.LoadPlanContext(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	digest, err := plan.Digest()
	if err != nil || record.Source != (testinput.Source{Kind: testinput.SourceRun, PlanDigest: digest}) ||
		len(record.Outputs) != len(plan.LifecycleOutputs) {
		t.Fatalf("planned source or output count differs: %+v, %v", record.Source, err)
	}
	for i, out := range record.Outputs {
		want := plan.LifecycleOutputs[i]
		if out.Name != want.Name || out.BuildDigest != want.BuildDigest || out.Format != want.Kind ||
			out.MultiPlatform != (want.ImageIndex != nil || want.ExecutableIndex != nil) || len(out.Producers) != len(want.Components) {
			t.Fatalf("planned output differs: %+v", out)
		}
	}
}

func TestArtifactTestInputCommandRefusals(t *testing.T) {
	lifecycleCommandRepo(t)
	malformed := filepath.Join(t.TempDir(), "plan.json")
	if err := os.WriteFile(malformed, []byte(`{"schemaVersion":`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		args []string
		code e.Code
	}{
		{"positional", []string{"--plan", ".github/nvkr-run-nvke/plan.json", "extra"}, e.CodeUsage},
		{"malformed", []string{"--plan", malformed}, e.CodePipelineDrift},
		{"missing file", []string{"--plan", "missing.json"}, e.CodePipelineDrift},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := invokeLifecycleCLI(t, append([]string{"run", "artifact-test-inputs"}, tc.args...)...)
			assertLifecycleCommandCode(t, err, tc.code)
			if raw != "" {
				t.Fatalf("refusal emitted %q", raw)
			}
		})
	}
}

func TestArtifactTestInputCommandFlags(t *testing.T) {
	lifecycleCommandRepo(t)
	for _, args := range [][]string{
		{"run", "artifact-test-inputs"},
		{"run", "artifact-test-inputs", "--unknown"},
		{"run", "artifact-test-inputs", "--plan"},
		{"run", "artifact-test-inputs", "--plan", ".github/nvkr-run-nvke/plan.json", "--output", "nvkectl"},
	} {
		raw, err := invokeLifecycleCLI(t, args...)
		if err == nil || json.Valid([]byte(raw)) {
			t.Fatalf("invalid flags emitted success: %q, %v", raw, err)
		}
	}
}
