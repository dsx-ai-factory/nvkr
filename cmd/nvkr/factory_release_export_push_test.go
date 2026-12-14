// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestReleaseExportPushGitHubDispatch(t *testing.T) {
	for _, mode := range []string{"success", "failure", "positional", "blank directory"} {
		t.Run(mode, func(t *testing.T) {
			calls := 0
			file, bundle := "oci://registry.example.test/exports/install@sha256:"+strings.Repeat("a", 64), "oci://registry.example.test/exports/install@sha256:"+strings.Repeat("b", 64)
			command := cmdReleaseExportPushWithOperation(func(_ context.Context, definition, environment, plan, export, dir string) (string, string, error) {
				calls++
				if definition != "definition.yaml" || environment != "environment.yaml" || plan != "plan.json" || export != "install" || dir != "exports" {
					t.Fatal("push lost its exact inputs")
				}
				if mode == "failure" {
					return "", "", e.New(e.CodeUnavailable, "synthetic registry refusal")
				}
				return file, bundle, nil
			})
			app := newApp()
			found := false
			for _, parent := range app.Commands {
				if parent.Name != "factory" {
					continue
				}
				for _, provider := range parent.Subcommands {
					if provider.Name == "release-export-push" {
						t.Fatal("push registered outside its GitHub provider")
					}
					if provider.Name != "github" {
						continue
					}
					for i, leaf := range provider.Subcommands {
						if leaf.Name == command.Name {
							provider.Subcommands[i] = command
							configureCommandUsage(command)
							found = true
						}
					}
				}
			}
			if !found {
				t.Fatal("factory github release-export-push is not registered")
			}
			var stdout, stderr bytes.Buffer
			app.Writer, app.ErrWriter = &stdout, &stderr
			args := []string{"nvkr", "factory", "github", "release-export-push", "--definition", "definition.yaml", "--environment", "environment.yaml", "--plan", "plan.json", "--export", "install", "--dir", "exports"}
			if mode == "positional" {
				args = append(args, "extra")
			}
			if mode == "blank directory" {
				args[len(args)-1] = " "
			}
			err := app.RunContext(t.Context(), args)
			switch mode {
			case "success":
				if err != nil || stdout.String() != file+"\n"+bundle+"\n" || stderr.Len() != 0 || calls != 1 {
					t.Fatalf("err=%v stdout=%q stderr=%q calls=%d", err, &stdout, &stderr, calls)
				}
			case "failure":
				if cliErrorCode(err) != e.CodeUnavailable || stdout.Len() != 0 || stderr.Len() != 0 || calls != 1 {
					t.Fatalf("err=%v stdout=%q calls=%d", err, &stdout, calls)
				}
			default:
				if cliErrorCode(err) != e.CodeUsage || stdout.Len() != 0 || calls != 0 {
					t.Fatalf("err=%v stdout=%q calls=%d", err, &stdout, calls)
				}
			}
		})
	}
}
