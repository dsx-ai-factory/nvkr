// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestReleaseExportHostedGitHubDispatch(t *testing.T) {
	for _, mode := range []string{"success", "failure", "positional", "blank reference", "missing out"} {
		t.Run(mode, func(t *testing.T) {
			calls := 0
			command := cmdReleaseExportHostedWithOperation(func(_ context.Context, definition, environment, plan, export, reference, out string) error {
				calls++
				if definition != "definition.yaml" || environment != "environment.yaml" || plan != "plan.json" || export != "install" || reference != "exact-ref" || out != "exports" {
					t.Fatal("hosted export lost exact arguments")
				}
				if mode == "failure" {
					return e.New(e.CodeVerifyFailed, "synthetic verification refusal")
				}
				return nil
			})
			app := newApp()
			found := false
			for _, parent := range app.Commands {
				if parent.Name != "factory" {
					continue
				}
				for _, provider := range parent.Subcommands {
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
				t.Fatal("factory github release-export not registered")
			}
			var stdout, stderr bytes.Buffer
			app.Writer, app.ErrWriter = &stdout, &stderr
			args := []string{"nvkr", "factory", "github", "release-export", "--definition", "definition.yaml", "--environment", "environment.yaml", "--plan", "plan.json", "--export", "install", "--reference", "exact-ref", "--out", "exports"}
			switch mode {
			case "positional":
				args = append(args, "extra")
			case "blank reference":
				args[len(args)-3] = " "
			case "missing out":
				args = args[:len(args)-2]
			}
			err := app.RunContext(t.Context(), args)
			switch mode {
			case "success":
				if err != nil || calls != 1 {
					t.Fatalf("calls=%d err=%v", calls, err)
				}
			case "failure":
				if calls != 1 || cliErrorCode(err) != e.CodeVerifyFailed {
					t.Fatalf("calls=%d err=%v", calls, err)
				}
			case "missing out":
				if calls != 0 || err == nil {
					t.Fatalf("calls=%d err=%v", calls, err)
				}
			default:
				if calls != 0 || cliErrorCode(err) != e.CodeUsage {
					t.Fatalf("calls=%d err=%v", calls, err)
				}
			}
			if mode != "missing out" && stdout.Len() != 0 {
				t.Fatal("hosted operation emitted unsigned output")
			}
		})
	}
}
