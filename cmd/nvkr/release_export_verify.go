// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/lifecycle"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/sign"
	"github.com/urfave/cli/v2"
)

type releaseExportVerifyOperation func(context.Context, string, string, string, string, string, lifecycle.ReleaseExportVerificationOptions) (lifecycle.ReleaseExportVerification, error)

func releaseExportVerifyCmd() *cli.Command {
	return releaseExportVerifyCmdWithOperation(lifecycle.VerifyReleaseExportFiles)
}

func releaseExportVerifyCmdWithOperation(verify releaseExportVerifyOperation) *cli.Command {
	return releaseExportVerifyCmdWithOutput(verify, writeAtomic)
}

func releaseExportVerifyCmdWithOutput(verify releaseExportVerifyOperation, writeOutput func(context.Context, string, []byte, os.FileMode) error) *cli.Command {
	return &cli.Command{
		Name: "verify", Usage: "verify a signed export file without granting Release authority",
		Description: "This command grants no Release authority. First run nvkr release verify for the same reference under the operator's own trust and policy. --file and --bundle accept local paths or digest-pinned oci:// references. An OCI file can discover its bundle.",
		Flags: append([]cli.Flag{
			&cli.StringFlag{Name: "reference", Required: true, Usage: "signed Release repository@sha256:digest"},
			&cli.StringFlag{Name: "identity", Required: true, Usage: "regular expression matching the accepted signing identity"},
			&cli.StringFlag{Name: "issuer", Required: true, Usage: "accepted signing certificate OIDC issuer"},
			&cli.StringFlag{Name: "file", Required: true, Usage: "local export file or oci://repository@sha256:digest"},
			&cli.StringFlag{Name: "bundle", Usage: "local Sigstore bundle or OCI digest reference; optional for an OCI file"},
			&cli.BoolFlag{Name: "anonymous", Usage: "read registry documents anonymously"},
			&cli.BoolFlag{Name: "plain-http", Usage: "use HTTP for an explicit development registry"},
			&cli.StringFlag{Name: "out", Usage: "write verified file bytes atomically to this path instead of stdout"},
			&cli.StringFlag{Name: "trusted-root", Usage: "independently trusted local Sigstore root for offline verification (requires --trusted-root-digest)"},
			&cli.StringFlag{Name: "trusted-root-digest", Usage: "independently accepted SHA-256 pin of the local Sigstore root"},
			&cli.StringFlag{Name: "cosign", Usage: "cosign executable used for signature verification"},
			&cli.StringFlag{Name: "cosign-digest", Usage: "expected SHA-256 digest of the cosign executable"},
			&cli.DurationFlag{Name: "timeout", Value: time.Hour, Usage: "bound export verification; output writes may block beyond the deadline; must be positive"},
		}, commandPresentationFlags()...),
		Action: func(c *cli.Context) error {
			for _, parent := range c.Lineage()[1:] {
				if parent.Command == nil || (parent.Command.Name != "release" && parent.Command.Name != "export") {
					continue
				}
				if names := parent.LocalFlagNames(); len(names) != 0 {
					return e.New(e.CodeUsage, "--%s cannot be set on a parent of release export verify", names[0])
				}
			}
			var missing []string
			for _, name := range []string{"reference", "identity", "issuer", "file"} {
				if strings.TrimSpace(c.String(name)) == "" {
					missing = append(missing, "--"+name)
				}
			}
			if strings.TrimSpace(c.String("bundle")) == "" && (!strings.HasPrefix(c.String("file"), "oci://") || c.IsSet("bundle")) {
				missing = append(missing, "--bundle")
			}
			if len(missing) != 0 {
				return e.New(e.CodeUsage, "required flags missing: %s", strings.Join(missing, ", "))
			}
			if c.NArg() != 0 || c.Duration("timeout") <= 0 {
				return e.New(e.CodeUsage, "release export verify takes flags only and requires a positive --timeout")
			}
			if ui := c.String("ui"); ui != "" && ui != "plain" && ui != "auto" {
				return e.New(e.CodeUsage, "--ui must be plain or auto for release export verify")
			}
			if c.IsSet("out") && strings.TrimSpace(c.String("out")) == "" {
				return e.New(e.CodeUsage, "--out requires a path")
			}
			if c.IsSet("trusted-root") || c.IsSet("trusted-root-digest") {
				if strings.TrimSpace(c.String("trusted-root")) == "" || strings.TrimSpace(c.String("trusted-root-digest")) == "" {
					return e.New(e.CodeUnpinnedInput, "offline export verification requires --trusted-root and --trusted-root-digest")
				}
			}
			ctx, cancel := context.WithTimeout(c.Context, c.Duration("timeout"))
			defer cancel()
			result, err := verify(ctx, c.String("reference"), c.String("identity"), c.String("issuer"), c.String("file"), c.String("bundle"), lifecycle.ReleaseExportVerificationOptions{
				ConsumerOptions: lifecycle.ConsumerOptions{CosignBinary: c.String("cosign"), CosignDigest: c.String("cosign-digest"), Timeout: c.Duration("timeout"), Registry: delivery.RegistryOptions{Anonymous: c.Bool("anonymous"), PlainHTTP: c.Bool("plain-http")}},
				Trust:           sign.ReleaseExportVerificationTrust{TrustedRootPath: c.String("trusted-root"), TrustedRootDigest: c.String("trusted-root-digest")},
			})
			if err != nil {
				return err
			}
			// Preserve checked write errors and an already committed --out
			// result when a real stdout or stderr reader has closed.
			defer checkedOutputSignals()()
			var outputErr error
			if c.IsSet("out") {
				outputErr = writeOutput(ctx, c.String("out"), result.File, 0o644)
				if outputErr != nil && !errors.Is(outputErr, errAtomicOutputCommitted) {
					return outputErr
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
			provenance := fmt.Sprintf("Run: %s\nAttempt: %s\n", result.Predicate.Run, result.Predicate.Attempt)
			if result.BundleReference != "" {
				provenance += "Bundle: " + result.BundleReference + "\n"
			}
			_, err = fmt.Fprint(c.App.ErrWriter, provenance)
			if err != nil && !c.IsSet("out") {
				return e.Wrap(e.CodeUnavailable, err, "writing release export provenance")
			}
			// With --out the verified file is already committed atomically; a
			// failed provenance note must not report a committed export as failed.
			return outputErr
		},
	}
}
