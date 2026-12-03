// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/factory"
	"github.com/urfave/cli/v2"
)

func TestRequiredFlagsCodedWithoutStdout(t *testing.T) {
	for _, args := range [][]string{
		{"explain", "missing.yaml"}, {"definition", "init"}, {"resolve"},
		{"release", "pull"}, {"release", "pull", "--reference", "invalid"},
		{"release", "pull", "--reference", "invalid", "--output", "cli"},
		{"definition", "validate"}, {"release", "verify"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			var out bytes.Buffer
			app := newApp()
			app.Writer = &out
			raw, err := runCLIWithCapturedStdout(t, app, append([]string{"nvkr"}, args...)...)
			assertLifecycleCommandCode(t, err, e.CodeUsage)
			if factory.GitHubStepExitCode(err) != 2 || len(raw) != 0 || out.Len() != 0 {
				t.Fatalf("exit=%d stdout=%q writer=%q", factory.GitHubStepExitCode(err), raw, out.String())
			}
		})
	}
}

func TestRequiredFlagAdapterParsing(t *testing.T) {
	for _, tc := range []struct {
		name       string
		args       []string
		help, fail bool
	}{
		{"missing", nil, false, true},
		{"alias", []string{"--data=inputs", "--component=a", "--component=b"}, false, false},
		{"current", []string{"--catalog=inputs", "--component=a", "--component=b"}, false, false},
		{"help", []string{"--help"}, true, false},
		{"conflicting aliases", []string{"--catalog=inputs", "--data=other", "--component=a"}, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			called := false
			cmd := &cli.Command{Name: "probe", Flags: []cli.Flag{
				&cli.StringFlag{Name: "catalog", Aliases: []string{"data"}, Required: true, Usage: "catalog directory"},
				&cli.StringSliceFlag{Name: "component", Required: true, Usage: "selected component"},
			}, Action: func(c *cli.Context) error {
				called = true
				if c.String("catalog") != "inputs" || strings.Join(c.StringSlice("component"), ",") != "a,b" {
					t.Fatalf("parsed values lost")
				}
				return nil
			}}
			configureCommandUsage(cmd)
			app := &cli.App{Writer: &out, Commands: []*cli.Command{cmd}}
			err := app.RunContext(t.Context(), append([]string{"nvkr", "probe"}, tc.args...))
			if tc.fail {
				assertLifecycleCommandCode(t, err, e.CodeUsage)
			} else if err != nil {
				t.Fatal(err)
			}
			if called != (!tc.help && !tc.fail) {
				t.Fatalf("action called=%v", called)
			}
			if tc.help {
				if !strings.Contains(out.String(), "catalog directory") {
					t.Fatalf("help missing: %s", out.String())
				}
			} else if out.Len() != 0 {
				t.Fatalf("unexpected stdout: %s", out.String())
			}
		})
	}
}
