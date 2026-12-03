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
// Delete its row with the migration; never exempt a whole command or rule.
var interfaceExceptions = map[string]string{
	"catalog bump | R03 | --data":                            "P08: catalog aliases",
	"catalog bump | R03 | --dir":                             "P08: catalog aliases",
	"catalog bump | R03 | --family-config":                   "P09: document input names",
	"catalog digest | R03 | --data":                          "P08: catalog aliases",
	"catalog digest | R03 | --dir":                           "P08: catalog aliases",
	"catalog find | R03 | --data":                            "P08: catalog aliases",
	"catalog find | R03 | --dir":                             "P08: catalog aliases",
	"catalog index | R03 | --data":                           "P08: catalog aliases",
	"catalog index | R03 | --dir":                            "P08: catalog aliases",
	"catalog list | R03 | --data":                            "P08: catalog aliases",
	"catalog list | R03 | --dir":                             "P08: catalog aliases",
	"catalog pin | R03 | --data":                             "P08: catalog aliases",
	"catalog pin | R03 | --dir":                              "P08: catalog aliases",
	"catalog pin-artifacts | R03 | --data":                   "P08: catalog aliases",
	"catalog pin-artifacts | R03 | --dir":                    "P08: catalog aliases",
	"catalog pin-artifacts | R07 | --arch":                   "P14: platform and Run inputs",
	"catalog refresh | R03 | --config":                       "P09: document input names",
	"catalog refresh | R04 | --json":                         "P11: stdout encoding",
	"catalog regenerate-overlays | R03 | --config":           "P09: document input names",
	"catalog show | R03 | --data":                            "P08: catalog aliases",
	"catalog show | R03 | --dir":                             "P08: catalog aliases",
	"catalog source-pin | R03 | --data":                      "P08: catalog aliases",
	"catalog source-pin | R03 | --dir":                       "P08: catalog aliases",
	"catalog validate | R03 | --data":                        "P08: catalog aliases",
	"catalog validate | R03 | --dir":                         "P08: catalog aliases",
	"definition init | R03 | --data":                         "P08: catalog aliases",
	"definition init | R03 | --dir":                          "P08: catalog aliases",
	"definition init | R04 | --format packaging":             "P12: output format",
	"definition init | R09 | --catalog required in help":     "P04: required metadata",
	"definition init | R09 | --component required in help":   "P04: required metadata",
	"definition init | R09 | --destination required in help": "P04: required metadata",
	"definition init | R09 | --name required in help":        "P04: required metadata",
	"definition init | R09 | --platform required in help":    "P04: required metadata",
	"definition inspect | R10 | --definition help":           "P05: flag help",
	"definition validate | R10 | --definition help":          "P05: flag help",
	"explain | R04 | --json":                                 "P11: stdout encoding",
	"explain | R09 | --root required in help":                "P04: required metadata",
	"explain | R11 | arguments FILE":                         "P15: presentation and arguments",
	"release browse | R04 | --kind packaging":                "P12: output format",
	"release inspect | R10 | --layout help":                  "P05: flag help",
	"release inspect | R10 | --reference help":               "P05: flag help",
	"release pull | R09 | --out required in help":            "P04: required metadata",
	"release pull | R09 | --output required in help":         "P04: required metadata",
	"release pull | R09 | --reference required in help":      "P04: required metadata",
	"release verify | R10 | --anonymous help":                "P05: flag help",
	"release verify | R10 | --cosign help":                   "P05: flag help",
	"release verify | R10 | --cosign-digest help":            "P05: flag help",
	"release verify | R10 | --identity help":                 "P05: flag help",
	"release verify | R10 | --issuer help":                   "P05: flag help",
	"release verify | R10 | --plain-http help":               "P05: flag help",
	"release verify | R10 | --reference help":                "P05: flag help",
	"release verify | R10 | --workspace help":                "P05: flag help",
	"resolve | R03 | --data":                                 "P08: catalog aliases",
	"resolve | R03 | --dir":                                  "P08: catalog aliases",
	"resolve | R05 | --output projection":                    "P06: resolve view",
	"resolve | R09 | --catalog not required":                 "P04: required metadata",
	"run check-artifacts | R03 | --policy":                   "P10: qualification policy",
	"run check-artifacts | R10 | --no-color missing":         "P15: presentation and arguments",
	"run check-artifacts | R10 | --ui missing":               "P15: presentation and arguments",
	"run generate | R06 | --runtime boolean":                 "P07: runtime plan",
	"run inspect | R04 | --json":                             "P11: stdout encoding",
	"run list | R04 | --json":                                "P11: stdout encoding",
	"run local | R04 | --json":                               "P11: stdout encoding",
	"run local | R10 | --attempts-root help":                 "P05: flag help",
	"run local | R10 | --dry-run help":                       "P05: flag help",
	"run local | R10 | --go help":                            "P05: flag help",
	"run local | R10 | --jobs help":                          "P05: flag help",
	"run local | R10 | --publish help":                       "P05: flag help",
	"run local | R10 | --runner-source help":                 "P05: flag help",
	"run plan | R04 | --json":                                "P11: stdout encoding",
	"run qualify | R03 | --policy":                           "P10: qualification policy",
	"run qualify | R10 | --no-color missing":                 "P15: presentation and arguments",
	"run qualify | R10 | --ui missing":                       "P15: presentation and arguments",
	"run qualify-local | R03 | --policy":                     "P10: qualification policy",
	"run qualify-local | R08 | --workspace input":            "P14: platform and Run inputs",
	"run qualify-local | R10 | --no-color missing":           "P15: presentation and arguments",
	"run qualify-local | R10 | --ui missing":                 "P15: presentation and arguments",
	"validate | R03 | --config":                              "P09: document input names",
	"validate | R10 | --no-color missing":                    "P15: presentation and arguments",
	"validate | R10 | --ui missing":                          "P15: presentation and arguments",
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
					if declaredFlagMigration(cmd, n) {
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
					required, ok := flag.(cli.RequiredFlag)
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

// An exemption needs a declared replacement and a notice hook, not help prose
// alone. Command behavior tests still own whether that hook emits the notice.
func declaredFlagMigration(command *cli.Command, name string) bool {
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
		for _, flag := range command.Flags {
			if slices.Contains(flag.Names(), target) {
				return true
			}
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
