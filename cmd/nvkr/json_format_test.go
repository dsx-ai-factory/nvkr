// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/urfave/cli/v2"
)

func TestJSONFormatMigration(t *testing.T) {
	for _, command := range []struct{ path, required []string }{
		{[]string{"run", "local"}, []string{"--definition=input.yaml", "--attempt=test"}},
		{[]string{"run", "plan"}, nil},
		{[]string{"run", "inspect"}, []string{"--record=record.json"}},
		{[]string{"run", "list"}, nil},
		{[]string{"explain"}, []string{"--root=input-root"}},
		{[]string{"catalog", "refresh"}, []string{"--maintenance-policy=policy.yaml"}},
	} {
		for _, tc := range []struct {
			name                  string
			flags                 []string
			json, legacy, invalid bool
		}{
			{"default", nil, false, false, false},
			{"json", []string{"--format=json"}, true, false, false},
			{"text", []string{"--format=text"}, false, false, false},
			{"legacy", []string{"--json"}, true, true, false},
			{"legacy false", []string{"--json=false"}, false, true, false},
			{"invalid", []string{"--format=yaml"}, false, false, true},
			{"empty", []string{"--format="}, false, false, true},
			{"mixed", []string{"--format=json", "--json"}, false, true, true},
			{"mixed false", []string{"--json=false", "--format=text"}, false, true, true},
		} {
			t.Run(strings.Join(command.path, "/")+"/"+tc.name, func(t *testing.T) {
				app := newApp()
				commands := app.Commands
				var leaf *cli.Command
				for _, name := range command.path {
					for _, candidate := range commands {
						if candidate.Name == name {
							leaf = candidate
							break
						}
					}
					commands = leaf.Subcommands
				}
				called := false
				leaf.Action = func(c *cli.Context) error {
					called = true
					if c.Bool("json") != tc.json {
						t.Fatalf("json=%v", c.Bool("json"))
					}
					return nil
				}
				var out, diagnostic bytes.Buffer
				app.Writer = &out
				app.ErrWriter = &diagnostic
				args := append([]string{"nvkr"}, command.path...)
				args = append(args, command.required...)
				args = append(args, tc.flags...)
				err := app.RunContext(t.Context(), args)
				if tc.invalid {
					var coded *e.Error
					if !errors.As(err, &coded) || coded.Code != e.CodeUsage || called {
						t.Fatalf("err=%v called=%v", err, called)
					}
				} else if err != nil || !called {
					t.Fatalf("err=%v called=%v", err, called)
				}
				want := 0
				if tc.legacy {
					want = 1
				}
				if strings.Count(diagnostic.String(), "--json is deprecated") != want {
					t.Fatalf("stderr=%q", diagnostic.String())
				}
				if out.Len() != 0 {
					t.Fatalf("unexpected stdout: %q", out.String())
				}
			})
		}
	}
}

func TestJSONFormatRunListBytes(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, encoding := range []string{"text", "json"} {
		var outputs []string
		for _, flag := range []string{"--format=" + encoding, "--json=" + map[string]string{"text": "false", "json": "true"}[encoding]} {
			var out, diagnostic bytes.Buffer
			app := newApp()
			app.Writer = &out
			app.ErrWriter = &diagnostic
			if err := app.RunContext(t.Context(), []string{"nvkr", "run", "list", "--attempts-root", root, flag}); err != nil {
				t.Fatal(err)
			}
			outputs = append(outputs, out.String())
		}
		if outputs[0] == "" || outputs[0] != outputs[1] {
			t.Fatalf("%s output differs: %q", encoding, outputs)
		}
	}
}

func TestDocumentInputMigration(t *testing.T) {
	for _, tc := range []struct {
		path         []string
		current, old string
	}{
		{[]string{"catalog", "refresh"}, "maintenance-policy", "config"},
		{[]string{"catalog", "bump"}, "maintenance-policy", "family-config"},
		{[]string{"catalog", "regenerate-overlays"}, "overlay-inputs", "config"},
		{[]string{"validate"}, "validation-config", "config"},
	} {
		for _, spelling := range []string{tc.current, tc.old} {
			t.Run(strings.Join(tc.path, "/")+"/"+spelling, func(t *testing.T) {
				app := newApp()
				commands := app.Commands
				var leaf *cli.Command
				for _, name := range tc.path {
					for _, c := range commands {
						if c.Name == name {
							leaf = c
							break
						}
					}
					commands = leaf.Subcommands
				}
				called := false
				leaf.Action = func(c *cli.Context) error {
					called = true
					if c.String(tc.current) != "selected.yaml" {
						t.Fatalf("document=%q", c.String(tc.current))
					}
					return nil
				}
				var out, diagnostic bytes.Buffer
				app.Writer = &out
				app.ErrWriter = &diagnostic
				args := append([]string{"nvkr"}, tc.path...)
				args = append(args, "--"+spelling, "selected.yaml")
				if err := app.RunContext(t.Context(), args); err != nil || !called {
					t.Fatalf("err=%v called=%v", err, called)
				}
				want := ""
				if spelling == tc.old {
					want = "nvkr: --" + tc.old + " is deprecated; use --" + tc.current + "\n"
				}
				if diagnostic.String() != want || out.Len() != 0 {
					t.Fatalf("stdout=%q stderr=%q", out.String(), diagnostic.String())
				}
			})
		}
	}
}

func TestJSONFormatRejectsTUIBeforeInput(t *testing.T) {
	for _, args := range [][]string{
		{"run", "plan", "--plan=absent"},
		{"run", "inspect", "--record=absent"},
		{"run", "list", "--attempts-root=absent"},
		{"run", "local", "--definition=absent", "--attempt=test"},
		{"explain", "--root=absent"},
		{"catalog", "refresh", "--maintenance-policy=absent"},
	} {
		t.Run(strings.Join(args[:2], "/"), func(t *testing.T) {
			var out, diagnostic bytes.Buffer
			app := newApp()
			app.Writer = &out
			app.ErrWriter = &diagnostic
			argv := append([]string{"nvkr"}, args...)
			argv = append(argv, "--format=json", "--ui=tui")
			if args[0] == "explain" {
				argv = append(argv, "absent.yaml")
			}
			err := app.RunContext(t.Context(), argv)
			var coded *e.Error
			if !errors.As(err, &coded) || coded.Code != e.CodeUsage || !strings.Contains(err.Error(), "cannot be combined with JSON output") || out.Len() != 0 {
				t.Fatalf("err=%v stdout=%q", err, out.String())
			}
		})
	}
}

func TestJSONFormatPrettyAdmission(t *testing.T) {
	for _, tc := range []struct {
		name    string
		flags   []string
		invalid bool
	}{
		{"implicit pretty", []string{"--pretty"}, false},
		{"json pretty", []string{"--format=json", "--pretty"}, false},
		{"text pretty", []string{"--format=text", "--pretty"}, true},
		{"text explicit false", []string{"--format=text", "--pretty=false"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			called := false
			command := cmdRunPlan()
			command.Action = func(*cli.Context) error { called = true; return nil }
			var out, diagnostic bytes.Buffer
			app := &cli.App{Commands: []*cli.Command{command}, Writer: &out, ErrWriter: &diagnostic}
			err := app.RunContext(t.Context(), append([]string{"nvkr", "plan"}, tc.flags...))
			if tc.invalid {
				var coded *e.Error
				if !errors.As(err, &coded) || coded.Code != e.CodeUsage || !strings.Contains(err.Error(), "--format text cannot be combined with --pretty") || called {
					t.Fatalf("err=%v called=%v", err, called)
				}
			} else if err != nil || !called {
				t.Fatalf("err=%v called=%v", err, called)
			}
			if out.Len() != 0 {
				t.Fatalf("unexpected output: %q", out.String())
			}
		})
	}
}
