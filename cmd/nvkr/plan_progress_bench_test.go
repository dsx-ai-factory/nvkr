// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/dsx-ai-factory/nvkr/internal/runpresenter"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/factory"
)

func BenchmarkProgressCLI(b *testing.B) {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		b.Fatal("locate repository")
	}
	b.Chdir(filepath.Join(filepath.Dir(file), "..", ".."))
	tree := ".github/nvkr-run-nvke/plan.json"
	plan, err := factory.LoadPlanContext(b.Context(), tree)
	if err != nil {
		b.Fatal(err)
	}
	raw, err := canonical.Marshal(plan)
	if err != nil {
		b.Fatal(err)
	}
	packed := filepath.Join(b.TempDir(), "packed.json")
	if err := os.WriteFile(packed, raw, 0o600); err != nil {
		b.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		flags []string
	}{
		{"tree", []string{"--plan", tree}},
		{"packed", []string{"--plan", packed}},
		{"plain", []string{"--definition", "docs/examples/nvke-tutorial/definition-amd64.yaml", "--environment", "docs/examples/nvke-tutorial/environment-local-amd64.yaml"}},
		{"composite", []string{"--definition", "inputs/definitions/nvke/nvke.composite.yaml", "--environment", "inputs/environments/github-development.yaml"}},
	} {
		b.Run(tc.name, func(b *testing.B) {
			args := append([]string{"nvkr", "run", "plan"}, tc.flags...)
			args = append(args, "--ui=tui")
			b.ReportAllocs()
			for b.Loop() {
				shown := false
				app := newApp()
				app.Metadata = map[string]interface{}{commandPresentationServicesKey: runPresentationServices{eligible: func(io.Writer) bool { return true }, show: func(_ context.Context, _ runpresenter.Options, source runSnapshotSource, work func(context.Context) error) runpresenter.Result {
					shown = true
					if work != nil || len(source.Snapshot().Outputs) == 0 {
						b.Error("missing inspection snapshot")
					}
					return runpresenter.Result{}
				}}}
				if err := app.RunContext(b.Context(), args); err != nil {
					b.Fatal(err)
				}
				if !shown {
					b.Fatal("presenter not called")
				}
			}
		})
	}
}
