// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/factory"
)

func TestRunIndex(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile(filepath.Join(root, factory.PlanStoreIndexPath))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		args []string
		code e.Code
	}{
		{"json", nil, ""},
		{"explicit JSON", []string{"--format=json", "--ui=auto", "--no-color"}, ""},
		{"unknown format", []string{"--format=yaml"}, e.CodeUsage},
		{"terminal mode", []string{"--ui=tui"}, e.CodeUsage},
		{"unknown UI", []string{"--ui=unknown"}, e.CodeUsage},
		{"positional argument", []string{"extra"}, e.CodeUsage},
		{"empty root", []string{"--root="}, e.CodeUsage},
		{"absent generated directory", []string{"--root", t.TempDir()}, e.CodeImmutableViolation},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := newApp()
			var out bytes.Buffer
			app.Writer = &out
			args := append([]string{"nvkr", "run", "index", "--root", root}, tc.args...)
			err := app.RunContext(t.Context(), args)
			if tc.code != "" {
				var coded *e.Error
				if !errors.As(err, &coded) || coded.Code != tc.code {
					t.Fatalf("want %s, got %v", tc.code, err)
				}
				if out.Len() != 0 {
					t.Fatal("refusal emitted output")
				}
			} else if err != nil || !bytes.Equal(out.Bytes(), want) {
				t.Fatalf("command differs from committed index: %v", err)
			}
		})
	}
}

func TestRunIndexOutputFailure(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".github"), 0o755); err != nil {
		t.Fatal(err)
	}
	app := newApp()
	app.Writer = failingRunWriter{err: errors.New("synthetic output failure")}
	err := app.RunContext(t.Context(), []string{"nvkr", "run", "index", "--root", root})
	var coded *e.Error
	if !errors.As(err, &coded) || coded.Code != e.CodeInternal {
		t.Fatalf("want internal output failure, got %v", err)
	}
}
