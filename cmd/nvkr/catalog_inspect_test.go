// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"maps"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/internal/runpresenter"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/progress"
)

func TestCatalogInspectCompatibility(t *testing.T) {
	data := filepath.Join("..", "..", "testdata", "catalogs", "kubernetes-layered")
	before := catalogFileBytes(t, data)
	for _, tc := range []struct {
		name         string
		old, current []string
	}{
		{"component text", []string{"show", "--catalog", data, "kubelet"}, []string{"inspect", "--catalog", data, "kubelet"}},
		{"component JSON", []string{"show", "--catalog", data, "--format", "json", "kubelet"}, []string{"inspect", "--catalog", data, "--format", "json", "kubelet"}},
		{"source", []string{"source-pin", "--catalog", data, "kubernetes"}, []string{"inspect", "--catalog", data, "--source", "kubernetes"}},
		{"source components", []string{"source-pin", "--catalog", data, "--components", "kubernetes"}, []string{"inspect", "--catalog", data, "--components", "--source", "kubernetes"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var stderr bytes.Buffer
			app := newApp()
			app.ErrWriter = &stderr
			old, err := runCLIWithCapturedStdout(t, app, append([]string{"nvkr", "catalog"}, tc.old...)...)
			if err != nil {
				t.Fatal(err)
			}
			replacement := "inspect"
			if tc.old[0] == "source-pin" {
				replacement = "inspect --source"
			}
			if stderr.String() != "nvkr: "+tc.old[0]+" is deprecated; use "+replacement+"\n" {
				t.Fatalf("notice: %q", stderr.String())
			}
			stderr.Reset()
			app = newApp()
			app.ErrWriter = &stderr
			current, err := runCLIWithCapturedStdout(t, app, append([]string{"nvkr", "catalog"}, tc.current...)...)
			if err != nil {
				t.Fatal(err)
			}
			if len(current) == 0 || !bytes.Equal(old, current) || stderr.Len() != 0 {
				t.Fatalf("output changed: old %s new %s stderr %s", old, current, &stderr)
			}
		})
	}
	if !maps.Equal(before, catalogFileBytes(t, data)) {
		t.Fatal("inspection changed catalog bytes")
	}
}

func TestCatalogInspectRejectsConflictingSelectorsBeforeIO(t *testing.T) {
	for _, args := range [][]string{
		{"--source", ""}, {"--source", "kubernetes", "kubelet"},
		{"--source", "kubernetes", "--format", "text"}, {"--components", "kubelet"},
		{"--source", "kubernetes", "--format", "yaml"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			out, err := runCLIWithCapturedStdout(t, newApp(), append([]string{"nvkr", "catalog", "inspect", "--catalog", "must-not-be-read"}, args...)...)
			assertLifecycleCommandCode(t, err, e.CodeUsage)
			if len(out) != 0 {
				t.Fatalf("usage error emitted %s", out)
			}
			shown := false
			app := catalogPresentationApp(true, func(snapshot progress.Snapshot) runpresenter.Result {
				shown = true
				if snapshot.FailureCode != string(e.CodeUsage) {
					t.Errorf("selector failure not shown: %+v", snapshot)
				}
				return runpresenter.Result{}
			})
			out, err = runCLIWithCapturedStdout(t, app, append([]string{"nvkr", "catalog", "inspect", "--ui=tui", "--catalog", "must-not-be-read"}, args...)...)
			assertLifecycleCommandCode(t, err, e.CodeUsage)
			if !shown || len(out) != 0 {
				t.Fatal("selector failure bypassed the result view or emitted stdout")
			}
		})
	}
}

func TestStageHelp(t *testing.T) {
	for _, tc := range []struct {
		command          string
		headings, hidden []string
	}{
		{"catalog", []string{"read:", "pin:", "maintain:"}, []string{"source-pin"}},
		{"run", []string{"plan:", "execute:", "evidence:", "records:"}, []string{"finalize", "smoke-worker", "generate-set"}},
	} {
		t.Run(tc.command, func(t *testing.T) {
			var help bytes.Buffer
			app := newApp()
			app.Writer = &help
			if err := app.RunContext(t.Context(), []string{"nvkr", tc.command, "--help"}); err != nil {
				t.Fatal(err)
			}
			previous := -1
			for _, want := range tc.headings {
				position := strings.Index(help.String(), want)
				if position <= previous {
					t.Fatalf("missing or out-of-order %q: %s", want, &help)
				}
				previous = position
			}
			for _, hidden := range tc.hidden {
				if strings.Contains(help.String(), hidden) {
					t.Fatalf("hidden %q: %s", hidden, &help)
				}
			}
		})
	}
}
