// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/internal/runpresenter"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/lifecycle"
)

func TestLocalNativeOnlyRefusesBeforeInputs(t *testing.T) {
	for _, tc := range []struct {
		name   string
		flags  []string
		reason string
	}{
		{"execution", []string{"--native-only"}, "requires --dry-run"},
		{"publication", []string{"--native-only", "--dry-run", "--publish"}, "--publish"},
		{"non-Linux", []string{"--native-only", "--dry-run"}, "requires a Linux host"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.name == "non-Linux" && runtime.GOOS == "linux" {
				t.Skip("non-Linux host contract")
			}
			var out bytes.Buffer
			execute := func(context.Context, *lifecycle.PreparedRun, lifecycle.LocalOptions) (*lifecycle.Run, error) {
				t.Fatal("refused mode reached executor")
				return nil, nil
			}
			app := localPresentationTestApp(execute, &out, defaultRunPresentationServices())
			args := []string{"nvkr", "run", "local", "--definition", "missing", "--environment", "missing", "--attempt", "native-test"}
			err := app.RunContext(t.Context(), append(args, tc.flags...))
			assertLifecycleCommandCode(t, err, e.CodeEngineCapability)
			if !strings.Contains(err.Error(), tc.reason) || out.Len() != 0 {
				t.Fatalf("wrong refusal: %v, output %q", err, out.String())
			}
		})
	}
}

func TestLocalNativeOnlyHelpListsHostPlatforms(t *testing.T) {
	var out bytes.Buffer
	app := localPresentationTestApp(lifecycle.ExecuteLocal, &out, defaultRunPresentationServices())
	if err := app.RunContext(t.Context(), []string{"nvkr", "run", "local", "--help"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "linux/amd64 or linux/arm64") {
		t.Fatalf("native-only help omits supported hosts: %s", out.String())
	}
}

func TestLocalNativeOnlyDryRun(t *testing.T) {
	if runtime.GOOS != "linux" || (runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64") {
		t.Skip("native-only dry-run requires linux/amd64 or linux/arm64")
	}
	lifecycleCommandRepo(t)
	for _, mode := range []string{"plain", "tui"} {
		t.Run(mode, func(t *testing.T) {
			root := ".nvkr/native-only-dry-run"
			var out bytes.Buffer
			foreign := "linux/amd64"
			if runtime.GOARCH == "amd64" {
				foreign = "linux/arm64"
			}
			assertForeignReason := func() {
				t.Helper()
				for _, line := range strings.Split(out.String(), "\n") {
					if strings.HasPrefix(line, "[skipped] ") && strings.HasSuffix(line, ": foreign — requires "+foreign+"; host is linux/"+runtime.GOARCH) {
						return
					}
				}
				t.Fatalf("missing foreign-operation reason: %s", out.String())
			}
			services := defaultRunPresentationServices()
			services.eligible = func(io.Writer) bool { return true }
			shown := false
			services.show = func(_ context.Context, _ runpresenter.Options, _ runSnapshotSource, work func(context.Context) error) runpresenter.Result {
				shown = true
				if work != nil || !strings.Contains(out.String(), "[run]") || !strings.Contains(out.String(), "[skipped]") {
					t.Fatalf("static TUI hid the operation listing: %s", out.String())
				}
				assertForeignReason()
				return runpresenter.Result{}
			}
			app := localPresentationTestApp(lifecycle.ExecuteLocal, &out, services)
			args := nativePresentationArgs(t, "--native-only", "--dry-run", "--ui="+mode, "--attempts-root", root)
			if err := app.RunContext(t.Context(), args); err != nil {
				t.Fatal(err)
			}
			if shown != (mode == "tui") {
				t.Fatalf("presenter called = %v for %s", shown, mode)
			}
			assertForeignReason()
			for _, want := range []string{"[run]", "[skipped]", ": native — "} {
				if !strings.Contains(out.String(), want) {
					t.Fatalf("dry-run missing %q: %s", want, out.String())
				}
			}
			if mode == "plain" {
				for _, want := range []string{"lane: static-unqualified", "status: pending", "observed outputs: 0"} {
					if !strings.Contains(out.String(), want) {
						t.Fatalf("dry-run missing %q: %s", want, out.String())
					}
				}
			}
			if strings.Contains(out.String(), "status: complete") || strings.Contains(out.String(), "not produced:") {
				t.Fatal("dry-run claims an execution outcome")
			}
			if _, err := os.Stat(root); !os.IsNotExist(err) {
				t.Fatalf("dry-run created attempt storage: %v", err)
			}
		})
	}
}

func nativePresentationArgs(t *testing.T, flags ...string) []string {
	t.Helper()
	catalog, err := filepath.Abs("testdata/catalogs/kubernetes-layered")
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	definition := fmt.Sprintf(`apiVersion: nvkr.dev/definition/v5
kind: Definition
metadata: {name: native-test}
catalog: {base: %q}
outputs:
- {name: amd64, platform: linux/amd64, format: executable, components: [containerd]}
- {name: arm64, platform: linux/arm64, format: executable, components: [containerd]}
`, catalog)
	environment := fmt.Sprintf(`apiVersion: nvkr.dev/environment/v1
kind: Environment
metadata: {name: native-test}
toolchainAccess:
  publicRoots: [docker.io/library/golang, example.test/toolchains]
runtime:
  imageLocations:
    nvkr-toolchain-go: example.test/toolchains/go
    nvkr-toolchain-cgo: example.test/toolchains/cgo
utilityPlatform: linux/%[1]s
utilityContainer: golang@sha256:%[2]s
utilityContainers:
  linux/amd64: golang@sha256:%[2]s
  linux/arm64: golang@sha256:%[2]s
`, runtime.GOARCH, strings.Repeat("1", 64))
	for name, raw := range map[string]string{"definition.yaml": definition, "environment.yaml": environment} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(root)
	return append([]string{"nvkr", "run", "local", "--definition", "definition.yaml", "--environment", "environment.yaml", "--attempt", "native-test"}, flags...)
}
