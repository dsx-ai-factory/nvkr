// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"strconv"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/urfave/cli/v2"
)

// jsonOutputFormat adds the canonical encoding selector while retaining the
// existing boolean renderer input. Callers register --json with deprecatedNames
// after this adapter, together with any other legacy flags on the command.
func jsonOutputFormat(command *cli.Command) *cli.Command {
	command.Flags = append(command.Flags, &cli.StringFlag{Name: "format", Value: "text", Usage: "stdout encoding: text or json"})
	before := command.Before
	command.Before = func(c *cli.Context) error {
		format := c.String("format")
		if format != "text" && format != "json" {
			return e.New(e.CodeUsage, "--format must be text or json, got %q", format)
		}
		if c.IsSet("format") && c.IsSet("json") {
			return e.New(e.CodeUsage, "--format and deprecated --json cannot be combined")
		}
		if c.IsSet("format") {
			if format == "text" && c.Bool("pretty") {
				return e.New(e.CodeUsage, "--format text cannot be combined with --pretty JSON output")
			}
			if err := c.Set("json", strconv.FormatBool(format == "json")); err != nil {
				return e.Wrap(e.CodeInternal, err, "selecting stdout encoding")
			}
		} else if c.Bool("json") {
			if err := c.Set("format", "json"); err != nil {
				return e.Wrap(e.CodeInternal, err, "selecting legacy JSON encoding")
			}
		}
		if before != nil {
			return before(c)
		}
		return nil
	}
	return command
}
