// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"slices"
	"strings"

	"github.com/urfave/cli/v2"
)

// deprecatedNames adds notices for explicitly typed old names and documents them
// in command help. Keys are flag spellings ("--data", "-o") or command aliases
// ("show"); values name their replacements. Callers must declare the aliases on
// the SAME flag/command, preserving required-flag validation and value parsing.
// For a changed flag type, callers own the separate compatibility flag and its
// conversion. Install once after defining the command's flags and Before hook.
// Notices are advisory: a closed stderr must not change the command's exit code.
func deprecatedNames(command *cli.Command, replacements map[string]string) *cli.Command {
	names := make([]string, 0, len(replacements))
	for name := range replacements {
		names = append(names, name)
	}
	slices.Sort(names)
	notices := make(map[string]string, len(names))
	for _, name := range names {
		notices[name] = fmt.Sprintf("%s is deprecated; use %s", name, replacements[name])
		command.Description += "\nDeprecated: " + notices[name] + "."
	}
	before := command.Before
	command.Before = func(c *cli.Context) error {
		// The parent retains the exact child invocation, before the child's alias
		// normalization. IsSet and LocalFlagNames include normalized aliases and
		// therefore cannot distinguish which spelling the caller typed.
		lineage := c.Lineage()
		if len(lineage) > 1 {
			args := lineage[1].Args().Slice()
			seen := make(map[string]bool)
			report := func(name string) {
				if notice, ok := notices[name]; ok && !seen[name] {
					_, _ = fmt.Fprintln(c.App.ErrWriter, "nvkr: "+notice)
					seen[name] = true
				}
			}
			if len(args) > 0 {
				report(args[0])
				for i := 1; i < len(args); i++ {
					arg := args[i]
					if arg == "--" || arg == "-" || !strings.HasPrefix(arg, "-") {
						break
					}
					spelling, _, inline := strings.Cut(arg, "=")
					name := strings.TrimLeft(spelling, "-")
					for _, f := range command.Flags {
						if !slices.Contains(f.Names(), name) {
							continue
						}
						// Go's flag parser accepts either one or two leading dashes.
						prefix := "--"
						if len(name) == 1 {
							prefix = "-"
						}
						report(prefix + name)
						if df, ok := f.(cli.DocGenerationFlag); ok && df.TakesValue() && !inline {
							i++
						}
						break
					}
				}
			}
		}
		if before != nil {
			return before(c)
		}
		return nil
	}
	return command
}
