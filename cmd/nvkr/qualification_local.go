// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"os"
	"strings"

	"github.com/dsx-ai-factory/nvkr/internal/qualificationprogress"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/containerruntime"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/lifecycle"
	"github.com/urfave/cli/v2"
)

type localQualifier func(context.Context, lifecycle.LocalQualificationOptions) (*lifecycle.LocalQualificationResult, error)

func cmdRunQualifyLocal() *cli.Command { return cmdRunQualifyLocalWith(lifecycle.QualifyLocalRun) }

func cmdRunQualifyLocalWith(qualify localQualifier) *cli.Command {
	return deprecatedNames(&cli.Command{Name: "qualify-local", Usage: "check, smoke, sign and publish a retained local Run with independent registry read-back; remains unqualified-local-execution",
		Flags: append(commandPresentationFlags(), []cli.Flag{
			&cli.StringFlag{Name: "run", Aliases: []string{"workspace"}, Required: true, Usage: "completed local attempt with captured compiler inputs"},
			&cli.StringFlag{Name: "qualification-policy", Aliases: []string{"policy"}, Usage: "independent local qualification policy JSON"},
			&cli.StringFlag{Name: "builder-key", Usage: "explicit passwordless local builder private-key file"},
			&cli.StringFlag{Name: "smoke-key", Usage: "distinct local smoke private-key file"},
			&cli.StringFlag{Name: "qualifier-key", Usage: "distinct local qualifier private-key file"},
			&cli.StringFlag{Name: "cosign", Usage: "cosign executable pinned by the policy"},
			&cli.StringFlag{Name: "runtime", Value: containerruntime.Default(""), Usage: "native isolated tool-smoke runtime"},
			&cli.StringFlag{Name: "repository", Usage: "canonical untagged registry namespace for local qualification artifacts and evidence"},
			&cli.StringFlag{Name: "scratch", Usage: "existing disk-backed directory with capacity for export and read-back"},
			&cli.StringFlag{Name: "evidence-out", Usage: "new evidence-bundle file in an existing directory"},
			&cli.BoolFlag{Name: "plain-http", Usage: "explicit HTTP transport for a development registry"},
			&cli.BoolFlag{Name: "anonymous", Usage: "explicit anonymous registry access"},
			&cli.IntFlag{Name: "qualification-progress-fd", Hidden: true, Usage: "private nonblocking qualification progress pipe"},
		}...), Action: func(c *cli.Context) error {
			view, err := selectCommandPresentation(c)
			if err != nil {
				return err
			}
			if c.Args().Present() {
				return e.New(e.CodeUsage, "qualify-local accepts no positional arguments")
			}
			for _, flag := range []string{"run", "qualification-policy", "builder-key", "smoke-key", "qualifier-key", "cosign", "repository", "scratch", "evidence-out"} {
				if strings.TrimSpace(c.String(flag)) == "" {
					return e.New(e.CodeUsage, "qualify-local requires --%s", flag)
				}
			}
			var progress func(qualificationprogress.Event)
			if c.IsSet("qualification-progress-fd") {
				sink, err := qualificationprogress.AdoptFD(c.Context, c.Int("qualification-progress-fd"))
				if err != nil {
					return err
				}
				defer func() { _ = sink.Close() }()
				progress = sink.Offer
			}
			result, qualifyErr := qualify(c.Context, lifecycle.LocalQualificationOptions{Workspace: c.String("run"), PolicyPath: c.String("qualification-policy"), BuilderKeyPath: c.String("builder-key"), SmokeKeyPath: c.String("smoke-key"), QualifierKeyPath: c.String("qualifier-key"), CosignExecutable: c.String("cosign"), RuntimeExecutable: c.String("runtime"), Repository: c.String("repository"), Scratch: c.String("scratch"), EvidenceOut: c.String("evidence-out"), Progress: progress, Registry: delivery.RegistryOptions{PlainHTTP: c.Bool("plain-http"), Anonymous: c.Bool("anonymous"), Username: os.Getenv("NVKR_REGISTRY_USER"), Password: os.Getenv("NVKR_REGISTRY_PASSWORD")}})
			if view.tui {
				return showCommandResult(c, view, commandDisplay{Title: "Local qualification", Note: "Local execution remains unqualified-local-execution."}, qualifyErr)
			}
			if result != nil {
				raw, err := canonical.Marshal(result)
				if err != nil {
					return e.Wrap(e.CodeInternal, err, "encoding local qualification result")
				}
				if _, err := c.App.Writer.Write(append(raw, '\n')); err != nil {
					return e.Wrap(e.CodeInternal, err, "writing local qualification result")
				}
			}
			return qualifyErr
		}}, map[string]string{"--workspace": "--run", "--policy": "--qualification-policy"})
}
