// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"path/filepath"
	"runtime"
	"testing"
)

func BenchmarkProgressPreparation(b *testing.B) {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		b.Fatal("locate repository")
	}
	b.Chdir(filepath.Join(filepath.Dir(file), "..", "..", ".."))
	definitionPath := "docs/examples/nvke-tutorial/definition-amd64.yaml"
	environmentPath := "docs/examples/nvke-tutorial/environment-local-amd64.yaml"
	definition, err := LoadDefinition(b.Context(), definitionPath)
	if err != nil {
		b.Fatal(err)
	}
	environment, err := LoadEnvironment(b.Context(), environmentPath)
	if err != nil {
		b.Fatal(err)
	}
	plan, err := Compile(b.Context(), definitionPath, definition, environmentPath, environment, "benchmark")
	if err != nil {
		b.Fatal(err)
	}
	prepared, err := PrepareFiles(b.Context(), definitionPath, environmentPath, "benchmark", "attempt", PreparationOptions{})
	if err != nil {
		b.Fatal(err)
	}
	b.Run("raw-preparation", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if _, err := PrepareRun(definition, environment, plan, "attempt"); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("opaque-preparation", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if _, err := PrepareFiles(b.Context(), definitionPath, environmentPath, "benchmark", "attempt", PreparationOptions{}); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("prepare-first-monitor", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			prepared, err := PrepareFiles(b.Context(), definitionPath, environmentPath, "benchmark", "attempt", PreparationOptions{})
			if err != nil {
				b.Fatal(err)
			}
			if _, err := NewProgress(prepared); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("repeated-monitor", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if _, err := NewProgress(prepared); err != nil {
				b.Fatal(err)
			}
		}
	})
}
