// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/lifecycle"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/releaseview"
	"github.com/urfave/cli/v2"
)

func releaseExportCmd() *cli.Command {
	return releaseExportCmdWithOperation(lifecycle.ExportRelease)
}

type releaseExportOperation func(context.Context, string, lifecycle.InspectionOptions) ([]byte, error)

func releaseExportCmdWithOperation(export releaseExportOperation) *cli.Command {
	return releaseExportCmdWithPreviews(export, lifecycle.PreviewReleaseExport, lifecycle.PreviewReleaseExportOffline)
}

func releaseExportCmdWithPreviews(export releaseExportOperation, live func(context.Context, lifecycle.ExportPreviewOptions) ([]byte, error), offline func(context.Context, string, string, string) ([]byte, error)) *cli.Command {
	return &cli.Command{
		HideHelpCommand: true,
		Name:            "export", Usage: "export a versioned release description (metadata only; all outputs by default)",
		Subcommands: []*cli.Command{releaseExportVerifyCmd()},
		Flags: append([]cli.Flag{
			&cli.StringFlag{Name: "format", Value: "json", Usage: "description encoding: json or aicr-inventory"},
			&cli.StringSliceFlag{Name: "output", Usage: "include only this exact output in aicr-inventory (repeatable or comma-separated; default: all charts/images)"},
			&cli.StringFlag{Name: "reference", Usage: "published release repository@sha256:digest, required unless --spec --dry-run is used"},
			&cli.StringFlag{Name: "spec", Usage: "release export spec"},
			&cli.BoolFlag{Name: "dry-run", Usage: "preview from an unverified description (with --spec)"},
			&cli.StringFlag{Name: "description", Usage: "offline release description (with --spec --dry-run)"},
			&cli.StringFlag{Name: "out", Usage: "write preview to a file (with --spec)"},
			&cli.StringFlag{Name: "lane", Usage: "evidence lane: only pipeline-attested is supported (with --spec)"}, &cli.StringFlag{Name: "scope", Usage: "authenticity (payload integrity not checked), artifact-publication (includes payload integrity), or release (capability-gated) (with --spec)"},
			&cli.StringFlag{Name: "identity", Usage: "regular expression matching the accepted signing identity (with --spec)"}, &cli.StringFlag{Name: "issuer", Usage: "accepted signing certificate OIDC issuer (with --spec)"},
			&cli.StringFlag{Name: "minimum-disk-evidence", Usage: "minimum accepted disk evidence: guest-inventory-v1 or build-provenance-v1 (default: build-provenance-v1) (with --spec)"}, &cli.StringFlag{Name: "cosign", Usage: "cosign executable used for signature verification (with --spec)"},
			&cli.StringFlag{Name: "cosign-digest", Usage: "expected SHA-256 digest of the cosign executable (with --spec)"}, &cli.StringFlag{Name: "workspace", Usage: "parent directory for private verification storage (with --spec)"},
			&cli.StringFlag{Name: "layout", Usage: "inspect a cached publication layout with --reference"},
			&cli.DurationFlag{Name: "timeout", Value: time.Hour, Usage: "bound the entire export"},
			&cli.BoolFlag{Name: "no-cache", Usage: "fetch metadata without reading or writing the disk cache"},
			&cli.BoolFlag{Name: "anonymous", Usage: "disable ambient registry credentials"},
			&cli.BoolFlag{Name: "plain-http", Usage: "use HTTP for a local registry"},
		}, commandPresentationFlags()...),
		Action: func(c *cli.Context) (returnedErr error) {
			if c.IsSet("spec") {
				return runReleaseExportPreview(c, live, offline)
			}
			for _, name := range []string{"dry-run", "description", "out", "lane", "scope", "identity", "issuer", "minimum-disk-evidence", "cosign", "cosign-digest", "workspace"} {
				if c.IsSet(name) {
					return e.New(e.CodeUsage, "--%s requires --spec", name)
				}
			}
			if !c.IsSet("reference") {
				return e.New(e.CodeUsage, "required flags missing: --reference")
			}
			view, err := selectCommandPresentation(c)
			if err != nil {
				return err
			}
			if c.NArg() != 0 || (c.String("format") != "json" && c.String("format") != "aicr-inventory") || c.Duration("timeout") <= 0 {
				return e.New(e.CodeUsage, "release export takes flags only, format json or aicr-inventory and a positive timeout")
			}
			if c.IsSet("output") && c.String("format") != "aicr-inventory" {
				return e.New(e.CodeUsage, "--output requires --format aicr-inventory")
			}
			if c.String("format") == "aicr-inventory" {
				if c.String("ui") == "tui" {
					return e.New(e.CodeUsage, "AICR inventory output requires plain presentation")
				}
				view.tui = false
			}
			if view.tui && c.String("layout") == "" {
				return showReleaseMetadataLoad(c, view, "Release description export", "", func(ctx context.Context, report func(delivery.MetadataProgress)) (commandDisplay, error) {
					raw, err := export(ctx, c.String("reference"), lifecycle.InspectionOptions{
						Timeout: c.Duration("timeout"), DisableCache: c.Bool("no-cache"), Progress: report,
						Registry: delivery.RegistryOptions{Anonymous: c.Bool("anonymous"), PlainHTTP: c.Bool("plain-http")},
					})
					if err != nil {
						return commandDisplay{}, err
					}
					return releaseExportDisplay(raw)
				})
			}
			shown := false
			defer func() {
				if returnedErr != nil && view.tui && !shown {
					returnedErr = showCommandResult(c, view, releaseFailureDisplay("Release description export"), returnedErr)
				}
			}()
			raw, err := export(c.Context, c.String("reference"), lifecycle.InspectionOptions{
				LayoutPath: c.String("layout"), Timeout: c.Duration("timeout"), DisableCache: c.Bool("no-cache"), Progress: releaseMetadataReporter(c, view),
				Registry: delivery.RegistryOptions{Anonymous: c.Bool("anonymous"), PlainHTTP: c.Bool("plain-http")},
			})
			if err != nil {
				return err
			}
			if view.tui {
				// Decode the owning description only for presentation. This neither
				// authenticates the bytes nor opens a second inspection operation.
				display, err := releaseExportDisplay(raw)
				if err != nil {
					return err
				}
				shown = true
				return showCommandResult(c, view, display, nil)
			}
			if c.String("format") == "aicr-inventory" {
				var description releaseview.Description
				if err := json.Unmarshal(raw, &description); err != nil {
					return e.Wrap(e.CodeInternal, err, "decoding release description")
				}
				raw, err = releaseview.ArtifactInventory(description, c.StringSlice("output")...)
				if err != nil {
					return err
				}
			}
			if _, err := c.App.Writer.Write(raw); err != nil {
				return e.Wrap(e.CodeUnavailable, err, "writing release description")
			}
			return nil
		},
	}
}

func runReleaseExportPreview(c *cli.Context, live func(context.Context, lifecycle.ExportPreviewOptions) ([]byte, error), offline func(context.Context, string, string, string) ([]byte, error)) error {
	if c.NArg() != 0 || strings.TrimSpace(c.String("spec")) == "" || c.Duration("timeout") <= 0 {
		return e.New(e.CodeUsage, "release export preview requires a spec, flags only and a positive timeout")
	}
	for _, name := range []string{"format", "output", "layout"} {
		if c.IsSet(name) {
			if name == "format" {
				return e.New(e.CodeUsage, "--format cannot be used with --spec; the export file format comes from the spec's output.format")
			}
			return e.New(e.CodeUsage, "--%s cannot be used with --spec", name)
		}
	}
	if c.String("ui") == "tui" || (c.String("ui") != "" && c.String("ui") != "auto" && c.String("ui") != "plain") {
		return e.New(e.CodeUsage, "release export preview requires plain presentation")
	}
	if c.IsSet("out") && strings.TrimSpace(c.String("out")) == "" {
		return e.New(e.CodeUsage, "--out requires a path")
	}
	var raw []byte
	var err error
	ctx, cancel := context.WithTimeout(c.Context, c.Duration("timeout"))
	defer cancel()
	if c.Bool("dry-run") {
		if c.IsSet("reference") && c.String("reference") == "" {
			return e.New(e.CodeUsage, "reference must not be empty when specified")
		}
		for _, name := range []string{"lane", "scope", "identity", "issuer", "minimum-disk-evidence", "cosign", "cosign-digest", "workspace", "no-cache", "anonymous", "plain-http"} {
			if c.IsSet(name) {
				return e.New(e.CodeUsage, "--%s cannot be used with --dry-run", name)
			}
		}
		if strings.TrimSpace(c.String("description")) == "" {
			return e.New(e.CodeUsage, "--dry-run requires --description")
		}
		raw, err = offline(ctx, c.String("spec"), c.String("description"), c.String("reference"))
	} else {
		if c.IsSet("description") || strings.TrimSpace(c.String("reference")) == "" || strings.TrimSpace(c.String("lane")) == "" || strings.TrimSpace(c.String("scope")) == "" {
			return e.New(e.CodeUsage, "live preview requires --reference, --lane and --scope and refuses --description")
		}
		policy := lifecycle.VerificationPolicy{Lane: c.String("lane"), Scope: c.String("scope"), IdentityRegexp: c.String("identity"), Issuer: c.String("issuer"), MinimumDiskEvidence: lifecycle.DiskEvidenceRequirement(c.String("minimum-disk-evidence"))}
		raw, err = live(ctx, lifecycle.ExportPreviewOptions{SpecPath: c.String("spec"), Reference: c.String("reference"), Policy: policy, Consumer: lifecycle.ConsumerOptions{Timeout: c.Duration("timeout"), CosignBinary: c.String("cosign"), CosignDigest: c.String("cosign-digest"), WorkspaceRoot: c.String("workspace"), DisableMetadataCache: c.Bool("no-cache"), Registry: delivery.RegistryOptions{Anonymous: c.Bool("anonymous"), PlainHTTP: c.Bool("plain-http")}}})
	}
	if err != nil {
		return err
	}
	var notice string
	if c.Bool("dry-run") {
		notice = "Release export preview is unverified."
	} else if c.String("scope") == lifecycle.ScopeAuthenticity {
		notice = "Payload integrity was not checked."
	}
	if notice != "" {
		if _, err := fmt.Fprintln(c.App.ErrWriter, notice); err != nil {
			return e.Wrap(e.CodeUnavailable, err, "writing release export notice")
		}
	}
	if c.IsSet("out") {
		if err := writeAtomic(ctx, c.String("out"), raw, 0o644); err != nil {
			return err
		}
	} else {
		written, err := c.App.Writer.Write(raw)
		if err == nil && written != len(raw) {
			err = io.ErrShortWrite
		}
		if err != nil {
			return e.Wrap(e.CodeUnavailable, err, "writing release export preview")
		}
	}
	return nil
}

func releaseExportDisplay(raw []byte) (commandDisplay, error) {
	var description releaseview.Description
	if err := canonical.ValidateJSONDocument(raw); err != nil {
		return commandDisplay{}, e.New(e.CodeInternal, "invalid release description for presentation")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&description); err != nil {
		return commandDisplay{}, e.New(e.CodeInternal, "decoding release description for presentation")
	}
	return releaseDescriptionDisplay(description), nil
}
