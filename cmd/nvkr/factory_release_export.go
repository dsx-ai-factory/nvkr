// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"strings"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/lifecycle"
	"github.com/urfave/cli/v2"
)

func cmdReleaseExportHosted() *cli.Command {
	return cmdReleaseExportHostedWithOperation(lifecycle.SignHostedReleaseExport)
}
func cmdReleaseExportHostedWithOperation(operation func(context.Context, string, string, string, string, string, string) error) *cli.Command {
	flags := []cli.Flag{}
	for _, name := range []string{"definition", "environment", "plan", "export", "reference", "out"} {
		flags = append(flags, &cli.StringFlag{Name: name, Required: true})
	}
	return &cli.Command{Name: "release-export", Hidden: true, Flags: flags, Action: func(c *cli.Context) error {
		if c.NArg() != 0 {
			return e.New(e.CodeUsage, "release-export takes flags only")
		}
		for _, name := range []string{"definition", "environment", "plan", "export", "reference", "out"} {
			if strings.TrimSpace(c.String(name)) == "" {
				return e.New(e.CodeUsage, "release-export requires --%s", name)
			}
		}
		return operation(c.Context, c.String("definition"), c.String("environment"), c.String("plan"), c.String("export"), c.String("reference"), c.String("out"))
	}}
}
