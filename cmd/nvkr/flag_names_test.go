// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/urfave/cli/v2"
)

func TestResolveViewAliasesPreserveBytes(t *testing.T) {
	for _, platform := range []string{"linux/amd64", "linux/arm64"} {
		for _, view := range []string{"ir", "canonical", "nodes", "digest", "components"} {
			t.Run(platform+"/"+view, func(t *testing.T) {
				var want []byte
				for _, spelling := range []string{"--view", "--output", "-o"} {
					var diagnostic bytes.Buffer
					app := newApp()
					app.ErrWriter = &diagnostic
					raw, err := runCLIWithCapturedStdout(t, app, "nvkr", "resolve", "--catalog", layeredCatalogPath(t), "--component", "kubectl", "--platform", platform, spelling, view)
					if err != nil {
						t.Fatal(err)
					}
					if spelling == "--view" {
						want = raw
					} else if !bytes.Equal(raw, want) {
						t.Fatalf("%s changed projection bytes", spelling)
					}
					expected := ""
					if spelling != "--view" {
						expected = "nvkr: " + spelling + " is deprecated; use --view\n"
					}
					if diagnostic.String() != expected {
						t.Fatalf("stderr=%q, want %q", diagnostic.String(), expected)
					}
				}
			})
		}
	}
}

func TestCatalogFlagDeprecationNotices(t *testing.T) {
	for _, path := range [][]string{
		{"catalog", "list"}, {"catalog", "find"}, {"catalog", "index"}, {"catalog", "pin"},
		{"catalog", "source-pin"}, {"catalog", "digest"}, {"catalog", "validate"}, {"catalog", "show"}, {"catalog", "inspect"},
		{"catalog", "bump"}, {"catalog", "pin-artifacts"}, {"definition", "init"}, {"resolve"},
	} {
		for _, flag := range []string{"--catalog", "--data", "--dir"} {
			t.Run(strings.Join(path, " ")+flag, func(t *testing.T) {
				var diagnostic, out bytes.Buffer
				app := newApp()
				app.ErrWriter = &diagnostic
				app.Writer = &out
				command := app.Command(path[0])
				if len(path) > 1 {
					command = command.Command(path[1])
				}
				called := false
				command.Action = func(c *cli.Context) error {
					called = true
					if c.String("catalog") != "inputs" {
						t.Fatal("catalog alias lost")
					}
					return nil
				}
				args := append(append([]string{"nvkr"}, path...), flag, "inputs")
				if path[0] == "definition" {
					args = append(args, "--name=sample", "--destination=sample.yaml", "--platform=linux/amd64", "--component=sample")
				}
				err := app.RunContext(t.Context(), args)
				if err != nil || !called {
					t.Fatalf("dispatch: %v", err)
				}
				expected := ""
				if len(path) > 1 {
					switch path[1] {
					case "show":
						expected = "nvkr: show is deprecated; use inspect\n"
					case "source-pin":
						expected = "nvkr: source-pin is deprecated; use inspect --catalog <dir> --source <source>\n"
					}
				}
				if flag != "--catalog" {
					expected += "nvkr: " + flag + " is deprecated; use --catalog\n"
				}
				if diagnostic.String() != expected || out.Len() != 0 {
					t.Fatalf("stdout=%q stderr=%q want=%q", out.String(), diagnostic.String(), expected)
				}
			})
		}
	}
}

func TestRuntimePlanAliasesRejectIncompatiblePolicy(t *testing.T) {
	for _, flag := range []string{"--runtime-plan", "--runtime"} {
		t.Run(flag, func(t *testing.T) {
			var diagnostic bytes.Buffer
			app := newApp()
			app.ErrWriter = &diagnostic
			raw, err := runCLIWithCapturedStdout(t, app, "nvkr", "run", "generate", "--definition", "must-not-read", "--environment", "must-not-read", "--qualification-policy", "must-not-read", flag)
			assertLifecycleCommandCode(t, err, e.CodeUsage)
			if len(raw) != 0 || !strings.Contains(err.Error(), "runtime Plan preparation does not generate qualification workflows") {
				t.Fatalf("runtime plan admission: %v stdout=%q", err, raw)
			}
			expected := ""
			if flag == "--runtime" {
				expected = "nvkr: --runtime is deprecated; use --runtime-plan\n"
			}
			if diagnostic.String() != expected {
				t.Fatalf("stderr=%q", diagnostic.String())
			}
		})
	}
}

func TestRuntimePlanAliasesPreserveFalse(t *testing.T) {
	for _, flag := range []string{"--runtime-plan=false", "--runtime=false"} {
		t.Run(flag, func(t *testing.T) {
			var diagnostic bytes.Buffer
			app := newApp()
			app.ErrWriter = &diagnostic
			raw, err := runCLIWithCapturedStdout(t, app, "nvkr", "run", "generate", "--definition=missing", "--environment=missing", "--source-commit=missing", flag)
			assertLifecycleCommandCode(t, err, e.CodeUsage)
			if len(raw) != 0 || !strings.Contains(err.Error(), "--source-commit requires --runtime-plan") {
				t.Fatalf("false boolean: %v stdout=%q", err, raw)
			}
			expected := ""
			if flag == "--runtime=false" {
				expected = "nvkr: --runtime is deprecated; use --runtime-plan\n"
			}
			if diagnostic.String() != expected {
				t.Fatalf("stderr=%q", diagnostic.String())
			}
		})
	}
}

func TestCatalogLegacyRuntimeStillRejectsNondefault(t *testing.T) {
	for _, verb := range []string{"pin", "bump", "pin-artifacts"} {
		t.Run(verb, func(t *testing.T) {
			var diagnostic bytes.Buffer
			app := newApp()
			app.ErrWriter = &diagnostic
			raw, err := runCLIWithCapturedStdout(t, app, "nvkr", "catalog", verb, "--catalog=must-not-read", "--runtime=podman")
			assertLifecycleCommandCode(t, err, e.CodeUsage)
			if len(raw) != 0 || !strings.Contains(err.Error(), "legacy default-only option") || !strings.Contains(diagnostic.String(), "--runtime is deprecated;") {
				t.Fatalf("stdout=%q stderr=%q", raw, diagnostic.String())
			}
		})
	}
}
