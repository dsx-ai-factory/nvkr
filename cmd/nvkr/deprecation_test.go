// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strings"
	"testing"

	nvkrerr "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/urfave/cli/v2"
)

func TestDeprecatedNames(t *testing.T) {
	for _, tt := range []struct {
		name  string
		args  []string
		want  string
		value string
		fail  bool
	}{
		{"current", []string{"inspect", "--catalog", "inputs"}, "", "inputs", false},
		{"alias satisfies required", []string{"inspect", "--data", "inputs"}, "nvkr: --data is deprecated; use --catalog\n", "inputs", false},
		{"equals followed by alias", []string{"inspect", "--catalog=inputs", "--old"}, "nvkr: --old is deprecated; use --new\n", "inputs", false},
		{"equals", []string{"inspect", "--data=inputs"}, "nvkr: --data is deprecated; use --catalog\n", "inputs", false},
		{"single dash long", []string{"inspect", "-data=inputs"}, "nvkr: --data is deprecated; use --catalog\n", "inputs", false},
		{"short alias", []string{"inspect", "-d", "inputs"}, "nvkr: -d is deprecated; use --catalog\n", "inputs", false},
		{"command alias", []string{"show", "--catalog", "inputs"}, "nvkr: show is deprecated; use inspect\n", "inputs", false},
		{"both aliases", []string{"show", "--data", "inputs"}, "nvkr: show is deprecated; use inspect\nnvkr: --data is deprecated; use --catalog\n", "inputs", false},
		{"repeated", []string{"inspect", "--data=a", "--data=inputs"}, "nvkr: --data is deprecated; use --catalog\n", "inputs", false},
		{"value resembles flag", []string{"inspect", "--catalog", "--data"}, "", "--data", false},
		{"terminator", []string{"inspect", "--catalog", "inputs", "--", "--data"}, "", "inputs", false},
		{"lone dash", []string{"inspect", "--catalog", "inputs", "-", "--data"}, "", "inputs", false},
		{"positional", []string{"inspect", "--catalog", "inputs", "file", "--data"}, "", "inputs", false},
		{"boolean false", []string{"inspect", "--catalog", "inputs", "--old=false"}, "nvkr: --old is deprecated; use --new\n", "inputs", false},
		{"boolean before alias", []string{"inspect", "--new", "--data", "inputs"}, "nvkr: --data is deprecated; use --catalog\n", "inputs", false},
		{"missing required", []string{"inspect"}, "", "", true},
		{"conflicting aliases", []string{"inspect", "--catalog", "inputs", "--data", "other"}, "", "", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var out, diagnostic bytes.Buffer
			var calls []string
			cmd := deprecatedNames(&cli.Command{Name: "inspect", Aliases: []string{"show"}, Flags: []cli.Flag{
				&cli.StringFlag{Name: "catalog", Aliases: []string{"data", "d"}, Required: true, Usage: "catalog directory"},
				&cli.BoolFlag{Name: "new", Aliases: []string{"old"}, Usage: "new switch"},
			}, Before: func(c *cli.Context) error { calls = append(calls, "before"); return nil },
				Action: func(c *cli.Context) error {
					calls = append(calls, "action")
					fmt.Fprint(c.App.Writer, c.String("catalog"))
					return nil
				},
			}, map[string]string{"--data": "--catalog", "-d": "--catalog", "show": "inspect", "--old": "--new"})
			configureCommandUsage(cmd)
			app := &cli.App{Writer: &out, ErrWriter: &diagnostic, Commands: []*cli.Command{{Name: "catalog", Subcommands: []*cli.Command{cmd}}}}
			args := append([]string{"nvkr", "catalog"}, tt.args...)
			err := app.RunContext(context.Background(), args)
			if (err != nil) != tt.fail {
				t.Fatalf("error = %v, want failure %v", err, tt.fail)
			}
			if diagnostic.String() != tt.want {
				t.Fatalf("stderr = %q, want %q", diagnostic.String(), tt.want)
			}
			if !tt.fail && (out.String() != tt.value || !reflect.DeepEqual(calls, []string{"before", "action"})) {
				t.Fatalf("stdout %q, calls %v", out.String(), calls)
			}
			if tt.name == "conflicting aliases" {
				assertLifecycleCommandCode(t, err, nvkrerr.CodeUsage)
			}
			if tt.fail && len(calls) != 0 {
				t.Fatalf("failed admission ran hooks: %v", calls)
			}
		})
	}
}

func TestDeprecatedNamesHelpAndHookFailure(t *testing.T) {
	sentinel := nvkrerr.New(nvkrerr.CodeUsage, "rejected before work")
	for _, help := range []bool{false, true} {
		t.Run(fmt.Sprint(help), func(t *testing.T) {
			var out bytes.Buffer
			called := false
			cmd := deprecatedNames(&cli.Command{Name: "inspect", Aliases: []string{"show"}, Before: func(*cli.Context) error { return sentinel }, Action: func(*cli.Context) error { called = true; return nil }}, map[string]string{"show": "inspect"})
			app := &cli.App{Writer: &out, ErrWriter: brokenNoticeWriter{}, Commands: []*cli.Command{cmd}}
			args := []string{"nvkr", "show"}
			if help {
				args = append(args, "--help")
			}
			err := app.RunContext(context.Background(), args)
			if help {
				if err != nil || !strings.Contains(out.String(), "Deprecated: show is deprecated; use inspect.") {
					t.Fatalf("help = %q, error %v", out.String(), err)
				}
			} else if !errors.Is(err, sentinel) {
				t.Fatalf("hook error = %v", err)
			}
			if called {
				t.Fatal("action ran despite help or Before failure")
			}
		})
	}
}

type brokenNoticeWriter struct{}

func (brokenNoticeWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestDeprecatedNamesInvocationIsolation(t *testing.T) {
	t.Setenv("NVKR_TEST_CATALOG", "inputs")
	var out, diagnostic bytes.Buffer
	cmd := deprecatedNames(&cli.Command{Name: "inspect", Flags: []cli.Flag{&cli.StringFlag{Name: "catalog", Aliases: []string{"data"}, EnvVars: []string{"NVKR_TEST_CATALOG"}, Required: true}}, Action: func(*cli.Context) error { return nil }}, map[string]string{"--data": "--catalog"})
	app := &cli.App{Writer: &out, ErrWriter: &diagnostic, Commands: []*cli.Command{cmd}}
	for _, args := range [][]string{{"nvkr", "inspect"}, {"nvkr", "inspect", "--data=inputs"}, {"nvkr", "inspect", "--catalog=inputs"}, {"nvkr", "inspect", "--data=inputs"}} {
		if err := app.RunContext(context.Background(), args); err != nil {
			t.Fatal(err)
		}
	}
	if got := diagnostic.String(); got != strings.Repeat("nvkr: --data is deprecated; use --catalog\n", 2) {
		t.Fatalf("stderr = %q", got)
	}
}

func TestDeprecatedNamesRejectsUndeclaredKeys(t *testing.T) {
	for _, key := range []string{"--dta", "data", "-data", "--d", "missing", ""} {
		t.Run(key, func(t *testing.T) {
			command := &cli.Command{Name: "inspect", Description: "Original help.", Flags: []cli.Flag{
				&cli.StringFlag{Name: "catalog", Aliases: []string{"data", "d"}},
			}}
			defer func() {
				failure, ok := recover().(error)
				if !ok {
					t.Fatal("invalid registration did not panic with an error")
				}
				assertLifecycleCommandCode(t, failure, nvkrerr.CodeInternal)
				if command.Description != "Original help." || command.Before != nil {
					t.Fatal("invalid registration partially changed the command")
				}
			}()
			deprecatedNames(command, map[string]string{"--data": "--catalog", key: "--catalog"})
		})
	}
}

func TestDeprecatedNamesHelpSpacing(t *testing.T) {
	for _, description := range []string{"", "Original help."} {
		t.Run(description, func(t *testing.T) {
			command := deprecatedNames(&cli.Command{Name: "inspect", Aliases: []string{"show"}, Description: description}, map[string]string{"show": "inspect"})
			want := "Deprecated: show is deprecated; use inspect."
			if description != "" {
				want = description + "\n" + want
			}
			if command.Description != want {
				t.Fatalf("description = %q, want %q", command.Description, want)
			}
		})
	}
}
