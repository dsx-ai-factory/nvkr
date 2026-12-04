// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/urfave/cli/v2"
)

var argumentNotation = regexp.MustCompile(`^(?:(?:<[a-z][a-z0-9.-]*>|\[[a-z][a-z0-9.-]*\])(?: (?:<[a-z][a-z0-9.-]*>|\[[a-z][a-z0-9.-]*\]))*)?$`)

// Each exception identifies one existing violation of ADR-17 rules 3–11.
// Remove its row when the spelling conforms or is removed; never exempt a whole
// command or rule. Type-changing compatibility flags retain an explicit row until
// their legacy spelling is removed, with command tests covering conversion.
var interfaceExceptions = map[string]string{
	"catalog bump | R03 | --data":                        "P08: catalog aliases",
	"catalog bump | R03 | --dir":                         "P08: catalog aliases",
	"catalog digest | R03 | --data":                      "P08: catalog aliases",
	"catalog digest | R03 | --dir":                       "P08: catalog aliases",
	"catalog find | R03 | --data":                        "P08: catalog aliases",
	"catalog find | R03 | --dir":                         "P08: catalog aliases",
	"catalog index | R03 | --data":                       "P08: catalog aliases",
	"catalog index | R03 | --dir":                        "P08: catalog aliases",
	"catalog list | R03 | --data":                        "P08: catalog aliases",
	"catalog list | R03 | --dir":                         "P08: catalog aliases",
	"catalog pin | R03 | --data":                         "P08: catalog aliases",
	"catalog pin | R03 | --dir":                          "P08: catalog aliases",
	"catalog pin-artifacts | R03 | --data":               "P08: catalog aliases",
	"catalog pin-artifacts | R03 | --dir":                "P08: catalog aliases",
	"catalog pin-artifacts | R07 | --arch":               "P14: platform and Run inputs",
	"catalog refresh | R04 | --json":                     "P11: boolean compatibility; TestJSONFormatMigration covers conversion",
	"catalog show | R03 | --data":                        "P08: catalog aliases",
	"catalog show | R03 | --dir":                         "P08: catalog aliases",
	"catalog source-pin | R03 | --data":                  "P08: catalog aliases",
	"catalog source-pin | R03 | --dir":                   "P08: catalog aliases",
	"catalog validate | R03 | --data":                    "P08: catalog aliases",
	"catalog validate | R03 | --dir":                     "P08: catalog aliases",
	"definition init | R03 | --data":                     "P08: catalog aliases",
	"definition init | R03 | --dir":                      "P08: catalog aliases",
	"definition init | R04 | --format packaging":         "P12: output format",
	"explain | R04 | --json":                             "P11: boolean compatibility; TestJSONFormatMigration covers conversion",
	"explain | R11 | arguments FILE":                     "P15: presentation and arguments",
	"release browse | R04 | --kind packaging":            "P12: output format",
	"release validation-plan | R03 | --policy":           "P10: qualification policy",
	"release validation-plan | R10 | --no-color missing": "P15: presentation and arguments",
	"release validation-plan | R10 | --ui missing":       "P15: presentation and arguments",
	"resolve | R03 | --data":                             "P08: catalog aliases",
	"resolve | R03 | --dir":                              "P08: catalog aliases",
	"resolve | R05 | --output projection":                "P06: resolve view",
	"run check-artifacts | R03 | --policy":               "P10: qualification policy",
	"run check-artifacts | R10 | --no-color missing":     "P15: presentation and arguments",
	"run check-artifacts | R10 | --ui missing":           "P15: presentation and arguments",
	"run generate | R06 | --runtime boolean":             "P07: runtime plan",
	"run inspect | R04 | --json":                         "P11: boolean compatibility; TestJSONFormatMigration covers conversion",
	"run list | R04 | --json":                            "P11: boolean compatibility; TestJSONFormatMigration covers conversion",
	"run local | R04 | --json":                           "P11: boolean compatibility; TestJSONFormatMigration covers conversion",
	"run plan | R04 | --json":                            "P11: boolean compatibility; TestJSONFormatMigration covers conversion",
	"run qualify | R03 | --policy":                       "P10: qualification policy",
	"run qualify | R10 | --no-color missing":             "P15: presentation and arguments",
	"run qualify | R10 | --ui missing":                   "P15: presentation and arguments",
	"run qualify-local | R03 | --policy":                 "P10: qualification policy",
	"run qualify-local | R08 | --workspace input":        "P14: platform and Run inputs",
	"run qualify-local | R10 | --no-color missing":       "P15: presentation and arguments",
	"run qualify-local | R10 | --ui missing":             "P15: presentation and arguments",
	"validate | R10 | --no-color missing":                "P15: presentation and arguments",
	"validate | R10 | --ui missing":                      "P15: presentation and arguments",
}

func TestInterfaceConventions(t *testing.T) {
	found := interfaceViolations(newApp().Commands)
	for _, key := range found {
		if reason, ok := interfaceExceptions[key]; !ok || reason == "" {
			t.Errorf("unapproved interface exception: %q", key)
		}
	}
	for key := range interfaceExceptions {
		if !slices.Contains(found, key) {
			t.Errorf("remove resolved interface exception: %q", key)
		}
	}
}

// These checks cover mechanically observable naming, type and help contracts.
// Whether an arbitrary new flag actually reads/writes a file, and whether a
// projection or encoding is correctly implemented, still require behavior tests.
func interfaceViolations(commands []*cli.Command) []string {
	var violations []string
	var walk func([]*cli.Command, string)
	walk = func(commands []*cli.Command, parent string) {
		for _, cmd := range commands {
			if cmd.Hidden {
				continue
			}
			path := strings.TrimSpace(parent + " " + cmd.Name)
			add := func(rule int, subject string) {
				violations = append(violations, fmt.Sprintf("%s | R%02d | %s", path, rule, subject))
			}
			names := map[string]bool{}
			for _, flag := range cmd.Flags {
				if visible, ok := flag.(cli.VisibleFlag); ok && !visible.IsVisible() {
					continue
				}
				df, ok := flag.(cli.DocGenerationFlag)
				if !ok {
					add(10, flag.Names()[0]+" missing help metadata")
					continue
				}
				name := flag.Names()[0]
				for _, n := range flag.Names() {
					names[n] = true
				}
				usage := df.GetUsage()
				if strings.TrimSpace(usage) == "" || strings.ContainsAny(usage, "\r\n") {
					add(10, "--"+name+" help")
				}
				if strings.Contains(strings.ToLower(usage), "(required)") {
					add(9, "--"+name+" required in help")
				}
				for _, n := range flag.Names() {
					if declaredFlagMigration(cmd, n, flag.Names()) {
						continue // An explicitly documented migration alias is allowed through its window.
					}
					if n == "runtime" && !df.TakesValue() {
						add(6, "--runtime boolean")
					}
					if n == "format" && (path == "definition init" || strings.Contains(strings.ToLower(usage), "output format")) {
						add(4, "--format packaging")
					}
					if path == "release browse" && n == "kind" {
						add(4, "--kind packaging")
					}
					if n == "output" && (path == "resolve" || strings.Contains(strings.ToLower(usage), "projection")) {
						add(5, "--output projection")
					}
					if n == "workspace" && (path == "run qualify-local" || strings.Contains(strings.ToLower(usage), "existing run")) {
						add(8, "--workspace input")
					}

					switch n {
					case "config", "family-config", "data", "dir", "policy":
						add(3, "--"+n)
					case "json":
						add(4, "--json")
					case "arch":
						add(7, "--arch")
					}
				}
				if path == "resolve" && name == "catalog" {
					required, ok := requiredFlagDeclaration(flag)
					if !ok || !required.IsRequired() {
						add(9, "--catalog not required")
					}
				}
			}
			if len(cmd.Subcommands) == 0 {
				for _, name := range []string{"ui", "no-color"} {
					if !names[name] {
						add(10, "--"+name+" missing")
					}
				}
			}
			if !argumentNotation.MatchString(cmd.ArgsUsage) {
				add(11, "arguments "+cmd.ArgsUsage)
			}
			walk(cmd.Subcommands, path)
		}
	}
	walk(commands, "")
	slices.Sort(violations)
	return violations
}

// An ordinary rename exemption needs both spellings on one flag and a notice
// hook, not help prose alone. Separate type-changing compatibility flags use
// interfaceExceptions. Command tests still own whether the hook emits the notice.
func declaredFlagMigration(command *cli.Command, name string, flagNames []string) bool {
	if command.Before == nil {
		return false
	}
	prefix := "Deprecated: --" + name + " is deprecated; use "
	for _, line := range strings.Split(command.Description, "\n") {
		replacement, ok := strings.CutPrefix(line, prefix)
		if !ok {
			continue
		}
		words := strings.Fields(strings.TrimSuffix(replacement, "."))
		if len(words) == 0 || !strings.HasPrefix(words[0], "-") {
			continue
		}
		target := strings.TrimLeft(words[0], "-")
		if target == name {
			continue
		}
		if slices.Contains(flagNames, target) {
			return true
		}
	}
	return false
}

func TestInterfaceConventionDetection(t *testing.T) {
	for _, tt := range []struct {
		name string
		cmd  *cli.Command
		want string
	}{
		{"self migration", deprecatedNames(&cli.Command{Name: "probe", Flags: []cli.Flag{&cli.StringFlag{Name: "config", Usage: "input"}}}, map[string]string{"--config": "--config"}), "probe | R03 | --config"},
		{"migration without hook", &cli.Command{Name: "probe", Description: "Deprecated: --config is deprecated; use --catalog.", Flags: []cli.Flag{&cli.StringFlag{Name: "catalog", Aliases: []string{"config"}, Usage: "input"}}}, "probe | R03 | --config"},
		{"migration without replacement", &cli.Command{Name: "probe", Description: "Deprecated: --config is deprecated; use --catalog.", Before: func(*cli.Context) error { return nil }, Flags: []cli.Flag{&cli.StringFlag{Name: "config", Usage: "input"}}}, "probe | R03 | --config"},
		{"independent same-type flags", &cli.Command{Name: "probe", Description: "Deprecated: --config is deprecated; use --catalog.", Before: func(*cli.Context) error { return nil }, Flags: []cli.Flag{&cli.StringFlag{Name: "config", Usage: "legacy input"}, &cli.StringFlag{Name: "catalog", Usage: "input"}}}, "probe | R03 | --config"},
		{"type change needs explicit exception", &cli.Command{Name: "probe", Description: "Deprecated: --runtime is deprecated; use --runtime-path.", Before: func(*cli.Context) error { return nil }, Flags: []cli.Flag{&cli.BoolFlag{Name: "runtime", Usage: "legacy toggle"}, &cli.StringFlag{Name: "runtime-path", Usage: "executable"}}}, "probe | R06 | --runtime boolean"},
		{"help-only migration", &cli.Command{Name: "probe", Description: "Deprecated: --config is deprecated; use --catalog.", Flags: []cli.Flag{&cli.StringFlag{Name: "config", Usage: "input"}}}, "probe | R03 | --config"},
		{"document", &cli.Command{Name: "probe", Flags: []cli.Flag{&cli.StringFlag{Name: "config", Usage: "input"}}}, "probe | R03 | --config"},
		{"encoding", &cli.Command{Name: "probe", Flags: []cli.Flag{&cli.BoolFlag{Name: "json", Usage: "JSON"}}}, "probe | R04 | --json"},
		{"projection", &cli.Command{Name: "probe", Flags: []cli.Flag{&cli.StringFlag{Name: "output", Usage: "projection"}}}, "probe | R05 | --output projection"},
		{"runtime alias", &cli.Command{Name: "probe", Flags: []cli.Flag{&cli.BoolFlag{Name: "refresh", Aliases: []string{"runtime"}, Usage: "refresh"}}}, "probe | R06 | --runtime boolean"},
		{"runtime", &cli.Command{Name: "probe", Flags: []cli.Flag{&cli.BoolFlag{Name: "runtime", Usage: "refresh"}}}, "probe | R06 | --runtime boolean"},
		{"platform", &cli.Command{Name: "probe", Flags: []cli.Flag{&cli.StringFlag{Name: "arch", Usage: "architecture"}}}, "probe | R07 | --arch"},
		{"workspace", &cli.Command{Name: "probe", Flags: []cli.Flag{&cli.StringFlag{Name: "workspace", Usage: "existing Run"}}}, "probe | R08 | --workspace input"},
		{"required", &cli.Command{Name: "probe", Flags: []cli.Flag{&cli.StringFlag{Name: "file", Usage: "input (required)"}}}, "probe | R09 | --file required in help"},
		{"help", &cli.Command{Name: "probe", Flags: []cli.Flag{&cli.StringFlag{Name: "file"}}}, "probe | R10 | --file help"},
		{"bare argument", &cli.Command{Name: "probe", ArgsUsage: "file"}, "probe | R11 | arguments file"},
		{"arguments", &cli.Command{Name: "probe", ArgsUsage: "FILE"}, "probe | R11 | arguments FILE"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := interfaceViolations([]*cli.Command{tt.cmd}); !slices.Contains(got, tt.want) {
				t.Fatalf("missing %q in %v", tt.want, got)
			}
		})
	}
	migrated := deprecatedNames(&cli.Command{Name: "probe", ArgsUsage: "<file> [name...]", Flags: []cli.Flag{
		&cli.StringFlag{Name: "catalog", Aliases: []string{"data"}, Usage: "catalog directory"},
		&cli.StringFlag{Name: "ui", Usage: "presentation"}, &cli.BoolFlag{Name: "no-color", Usage: "disable color"},
	}}, map[string]string{"--data": "--catalog"})
	if got := interfaceViolations([]*cli.Command{migrated}); len(got) != 0 {
		t.Fatalf("conforming command rejected: %v", got)
	}
	group := &cli.Command{Name: "group", Subcommands: []*cli.Command{{Name: "hidden", Hidden: true}}}
	if got := interfaceViolations([]*cli.Command{group}); len(got) != 0 {
		t.Fatalf("help-only group rejected: %v", got)
	}
	hidden := &cli.Command{Name: "hidden", Hidden: true, Subcommands: []*cli.Command{{Name: "child", ArgsUsage: "FILE"}}}
	if got := interfaceViolations([]*cli.Command{hidden}); len(got) != 0 {
		t.Fatalf("hidden subtree checked: %v", got)
	}
}
