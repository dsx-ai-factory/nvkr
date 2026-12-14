// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/factory"
	"github.com/urfave/cli/v2"
)

func cmdRunIndex() *cli.Command {
	return &cli.Command{Name: "index", Usage: "print descriptive GitHub Plan-store navigation as JSON without writing files",
		Flags: []cli.Flag{
			&cli.StringFlag{Name: "root", Value: ".", Usage: "repository root containing generated GitHub bundles"},
			&cli.StringFlag{Name: "format", Value: "json", Usage: "stdout encoding: json"},
			&cli.StringFlag{Name: "ui", Value: "plain", Usage: "plain or auto JSON presentation"},
			&cli.BoolFlag{Name: "no-color", Usage: "disable terminal colors (JSON is always uncolored)"},
		}, Action: func(c *cli.Context) error {
			if c.Args().Present() || c.String("format") != "json" || (c.String("ui") != "plain" && c.String("ui") != "auto") {
				return e.New(e.CodeUsage, "run index accepts flags only, --format=json and --ui=plain or auto")
			}
			raw, err := factory.ReadPlanStoreIndex(c.Context, c.String("root"))
			if err != nil {
				return err
			}
			if err := c.Err(); err != nil {
				return e.Wrap(e.CodeTimeout, err, "printing Plan-store navigation")
			}
			defer checkedOutputSignals()()
			if _, err := commandOutput(c).Write(raw); err != nil {
				return e.Wrap(e.CodeInternal, err, "printing Plan-store navigation")
			}
			return nil
		}}
}
