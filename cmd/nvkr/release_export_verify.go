// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/lifecycle"
	"github.com/urfave/cli/v2"
)

type releaseExportVerifyOperation func(context.Context, string, string, string, string, string, lifecycle.ConsumerOptions) (lifecycle.ReleaseExportVerification, error)

func releaseExportVerifyCmd() *cli.Command {
	return releaseExportVerifyCmdWithOperation(lifecycle.VerifyReleaseExportFiles)
}

func releaseExportVerifyCmdWithOperation(verify releaseExportVerifyOperation) *cli.Command {
	return &cli.Command{
		Name: "verify", Usage: "verify a local signed export file without granting Release authority",
		Description: "This command grants no Release authority. First run nvkr release verify for the same reference under the operator's own trust and policy. It reads no registry; --file and --bundle must be local files.",
		Flags: append([]cli.Flag{
			&cli.StringFlag{Name: "reference", Usage: "required signed Release repository@sha256:digest"},
			&cli.StringFlag{Name: "identity", Usage: "required regular expression matching the accepted signing identity"},
			&cli.StringFlag{Name: "issuer", Usage: "required accepted signing certificate OIDC issuer"},
			&cli.StringFlag{Name: "file", Usage: "required local export file"},
			&cli.StringFlag{Name: "bundle", Usage: "required local Sigstore bundle"},
			&cli.StringFlag{Name: "out", Usage: "write verified file bytes atomically to this path instead of stdout"},
			&cli.StringFlag{Name: "cosign", Usage: "cosign executable used for signature verification"},
			&cli.StringFlag{Name: "cosign-digest", Usage: "expected SHA-256 digest of the cosign executable"},
			&cli.DurationFlag{Name: "timeout", Value: time.Hour, Usage: "bound export verification and output; must be positive"},
		}, commandPresentationFlags()...),
		Action: func(c *cli.Context) error {
			for _, parent := range c.Lineage()[1:] {
				if names := parent.LocalFlagNames(); len(names) != 0 {
					return e.New(e.CodeUsage, "--%s cannot be set on a parent of release export verify", names[0])
				}
			}
			var missing []string
			for _, name := range []string{"reference", "identity", "issuer", "file", "bundle"} {
				if strings.TrimSpace(c.String(name)) == "" {
					missing = append(missing, "--"+name)
				}
			}
			if len(missing) != 0 {
				return e.New(e.CodeUsage, "required flags missing: %s", strings.Join(missing, ", "))
			}
			if c.NArg() != 0 || c.Duration("timeout") <= 0 {
				return e.New(e.CodeUsage, "release export verify takes flags only and requires a positive --timeout")
			}
			if ui := c.String("ui"); ui != "" && ui != "plain" && ui != "auto" {
				return e.New(e.CodeUsage, "release export verify requires plain presentation (--ui)")
			}
			if c.IsSet("out") && strings.TrimSpace(c.String("out")) == "" {
				return e.New(e.CodeUsage, "--out requires a path")
			}
			ctx, cancel := context.WithTimeout(c.Context, c.Duration("timeout"))
			defer cancel()
			result, err := verify(ctx, c.String("reference"), c.String("identity"), c.String("issuer"), c.String("file"), c.String("bundle"), lifecycle.ConsumerOptions{
				CosignBinary: c.String("cosign"), CosignDigest: c.String("cosign-digest"), Timeout: c.Duration("timeout"),
			})
			if err != nil {
				return err
			}
			// Preserve checked write errors and an already committed --out
			// result when a real stdout or stderr reader has closed.
			defer checkedOutputSignals()()
			if c.IsSet("out") {
				if err := writeAtomic(ctx, c.String("out"), result.File, 0o644); err != nil {
					return err
				}
			} else {
				written, err := c.App.Writer.Write(result.File)
				if err == nil && written != len(result.File) {
					err = io.ErrShortWrite
				}
				if err != nil {
					return e.Wrap(e.CodeUnavailable, err, "writing verified release export")
				}
			}
			_, err = fmt.Fprintf(c.App.ErrWriter, "Run: %s\nAttempt: %s\n", result.Predicate.Run, result.Predicate.Attempt)
			if err != nil && !c.IsSet("out") {
				return e.Wrap(e.CodeUnavailable, err, "writing release export provenance")
			}
			// With --out the verified file is already committed atomically; a
			// failed provenance note must not report a committed export as failed.
			return nil
		},
	}
}
