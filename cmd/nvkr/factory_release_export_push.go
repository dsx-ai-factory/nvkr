// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"fmt"
	"strings"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/factory"
	"github.com/urfave/cli/v2"
)

type releaseExportPushOperation func(context.Context, string, string, string, string, string) (string, string, error)

func cmdReleaseExportPush() *cli.Command {
	return cmdReleaseExportPushWithOperation(factory.PushHostedReleaseExport)
}

func cmdReleaseExportPushWithOperation(push releaseExportPushOperation) *cli.Command {
	return &cli.Command{
		Name: "release-export-push", Hidden: true, Usage: "push an admitted signed release export",
		Flags: []cli.Flag{
			&cli.StringFlag{Name: "definition", Required: true},
			&cli.StringFlag{Name: "environment", Required: true},
			&cli.StringFlag{Name: "plan", Required: true},
			&cli.StringFlag{Name: "export", Required: true},
			&cli.StringFlag{Name: "dir", Required: true},
		},
		Action: func(c *cli.Context) error {
			if c.NArg() != 0 {
				return e.New(e.CodeUsage, "release-export-push takes flags only")
			}
			for _, flag := range []string{"definition", "environment", "plan", "export", "dir"} {
				if strings.TrimSpace(c.String(flag)) == "" {
					return e.New(e.CodeUsage, "release-export-push requires --%s", flag)
				}
			}
			file, bundle, err := push(c.Context, c.String("definition"), c.String("environment"), c.String("plan"), c.String("export"), c.String("dir"))
			if err != nil {
				return err
			}
			if _, err := fmt.Fprintf(c.App.Writer, "%s\n%s\n", file, bundle); err != nil {
				return e.Wrap(e.CodeUnavailable, err, "writing export push references")
			}
			return nil
		},
	}
}
