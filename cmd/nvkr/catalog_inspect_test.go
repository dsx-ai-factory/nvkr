// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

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
		{"empty source components", []string{"source-pin", "--catalog", data, "--components", "download-artifact"}, []string{"inspect", "--catalog", data, "--components", "--source", "download-artifact"}},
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
			if tc.name == "source components" {
				var fields map[string]json.RawMessage
				if err := json.Unmarshal(current, &fields); err != nil {
					t.Fatal(err)
				}
				if len(fields) != 3 || fields["commit"] == nil || fields["treeHash"] == nil || fields["components"] == nil {
					t.Fatalf("unexpected source projection keys: %s", current)
				}
				var pin struct {
					Commit     string
					TreeHash   string
					Components []string
				}
				if err := json.Unmarshal(current, &pin); err != nil {
					t.Fatal(err)
				}
				want := []string{"kube-apiserver", "kube-controller-manager", "kube-proxy", "kube-scheduler", "kubeadm", "kubectl", "kubelet", "pause"}
				if pin.Commit != "70d3cc986aa8221cd1dfb1121852688902d3bf53" || pin.TreeHash != "195abcc8a74b362b88fc76b0ee676a3354e4937e" || !slices.Equal(pin.Components, want) {
					t.Fatalf("source projection differs from the fixture: %+v", pin)
				}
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

func TestCatalogInspectLegacyArityBeforeIO(t *testing.T) {
	for _, args := range [][]string{nil, {"first", "second"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			var stderr bytes.Buffer
			app := newApp()
			app.ErrWriter = &stderr
			argv := append([]string{"nvkr", "catalog", "source-pin", "--catalog", "must-not-be-read"}, args...)
			out, err := runCLIWithCapturedStdout(t, app, argv...)
			assertLifecycleCommandCode(t, err, e.CodeUsage)
			if len(out) != 0 || stderr.String() != "nvkr: source-pin is deprecated; use inspect --source\n" {
				t.Fatalf("usage error output: stdout=%q stderr=%q", out, &stderr)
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
			wantMembers := map[string]map[string][]string{
				"catalog": {"read": {"find", "index", "digest", "validate", "list", "inspect, show"}, "pin": {"pin", "bump", "pin-artifacts"}, "maintain": {"refresh", "regenerate-overlays", "update-ci"}},
				"run":     {"plan": {"plan", "graph", "diff"}, "execute": {"generate", "local"}, "evidence": {"check-artifacts", "qualify", "qualify-local"}, "records": {"inspect", "list"}},
			}[tc.command]
			members := map[string][]string{}
			var headings []string
			stage := ""
			for _, line := range strings.Split(help.String(), "\n") {
				if strings.HasPrefix(line, "   ") && !strings.HasPrefix(line, "     ") && strings.HasSuffix(line, ":") {
					stage = strings.TrimSuffix(strings.TrimSpace(line), ":")
					headings = append(headings, strings.TrimSpace(line))
				} else if stage != "" && strings.HasPrefix(line, "     ") {
					name := strings.TrimSpace(line)
					if end := strings.Index(name, "  "); end >= 0 {
						name = name[:end]
					}
					members[stage] = append(members[stage], name)
				} else if line != "" && !strings.HasPrefix(line, " ") {
					stage = ""
				}
			}
			if len(members) != len(wantMembers) {
				t.Fatalf("unexpected stages: %v", members)
			}
			for stage, want := range wantMembers {
				slices.Sort(want)
				slices.Sort(members[stage])
				if !slices.Equal(members[stage], want) {
					t.Fatalf("%s members = %v, want %v", stage, members[stage], want)
				}
			}
			if !slices.Equal(headings, tc.headings) {
				t.Fatalf("headings = %v, want %v", headings, tc.headings)
			}
			for _, hidden := range tc.hidden {
				if strings.Contains(help.String(), hidden) {
					t.Fatalf("hidden %q: %s", hidden, &help)
				}
			}
		})
	}
}

func TestCatalogInspectLegacyClosedStderr(t *testing.T) {
	const fixture = "NVKR_TEST_CATALOG_CLOSED_STDERR"
	data := filepath.Join("..", "..", "testdata", "catalogs", "kubernetes-layered")
	args := func(command string) []string {
		if command == "source-pin" {
			return []string{"nvkr", "catalog", command, "--catalog", data, "--components", "kubernetes"}
		}
		return []string{"nvkr", "catalog", command, "--catalog", data, "--format", "json", "kubelet"}
	}
	if command := os.Getenv(fixture); command != "" {
		if err := newApp().RunContext(t.Context(), args(command)); err != nil {
			t.Fatal(err)
		}
		os.Exit(0)
	}
	for _, command := range []string{"show", "source-pin"} {
		t.Run(command, func(t *testing.T) {
			want, err := runCLIWithCapturedStdout(t, newApp(), args(command)...)
			if err != nil {
				t.Fatal(err)
			}
			reader, writer, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			defer writer.Close()
			if err := reader.Close(); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			child := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestCatalogInspectLegacyClosedStderr$")
			child.Env = append(os.Environ(), fixture+"="+command)
			child.Stderr = writer
			got, err := child.Output()
			if err != nil || len(got) == 0 || !bytes.Equal(got, want) {
				t.Fatalf("closed stderr changed %s: error=%v stdout=%s", command, err, got)
			}
		})
	}
}
