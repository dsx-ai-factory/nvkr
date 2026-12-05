// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	client "github.com/dsx-ai-factory/nvkr/client/v1"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/lifecycle"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/testresults"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/validation"
	"github.com/urfave/cli/v2"
)

type validationRunner func(context.Context, string, string, lifecycle.QualificationRuntimeOptions) ([]testresults.Output, error)

func cmdTest() *cli.Command { return cmdTestWithRunner(client.New().Test) }

// validationProgressReporter renders bounded plain check-phase lines to stderr,
// leaving the canonical stdout descriptions byte-for-byte unchanged. Check names
// are profile-safe text and raw diagnostics never enter progress.
func validationProgressReporter(c *cli.Context) validation.Reporter {
	writer := c.App.ErrWriter
	if writer == nil {
		writer = os.Stderr
	}
	return func(update validation.Progress) {
		if _, file := writer.(*os.File); file {
			// Go may raise SIGPIPE for a broken standard descriptor. Scope
			// handling to this progress write so producer and stdout behavior
			// retain their existing dispositions.
			defer checkedOutputSignals()()
		}
		_, _ = fmt.Fprintf(writer, "validation check %s: %s\n", update.Check, update.Phase)
	}
}
func cmdTestWithRunner(run validationRunner) *cli.Command {
	command := &cli.Command{Name: "test", Aliases: []string{"validate"}, ArgsUsage: "[check-name]", Usage: "run configured diagnostic checks against a published source or complete local Run; retain original reports without qualification signing", Flags: append(commandPresentationFlags(), []cli.Flag{
		&cli.StringFlag{Name: "validation-config", Aliases: []string{"config"}, Required: true, Usage: "independently selected validation profile JSON"},
		&cli.StringFlag{Name: "workspace", Value: ".nvkr/validation", Usage: "private validation workspace"},
	}...), Action: func(c *cli.Context) error {
		view, err := selectCommandPresentation(c)
		if err != nil {
			return err
		}
		if c.NArg() > 1 || strings.TrimSpace(c.String("validation-config")) == "" || strings.TrimSpace(c.String("workspace")) == "" || c.NArg() == 1 && strings.TrimSpace(c.Args().First()) == "" {
			return e.New(e.CodeUsage, "test requires --validation-config, a non-empty workspace, and at most one check name")
		}
		options := qualificationRuntimeOptions(c)
		if options.Credential.Registry == "" && options.Registry.Username == "" && options.Registry.Password == "" {
			options.Registry.Anonymous = true
		}
		ctx := validation.WithReporter(c.Context, validationProgressReporter(c))
		outputs, runErr := run(ctx, c.Args().First(), c.String("validation-config"), options)
		if view.tui {
			return showCommandResult(c, view, commandDisplay{Title: "Diagnostic checks", Note: "Diagnostic reports grant no qualification signing authority."}, runErr)
		}
		if len(outputs) == 0 {
			return runErr
		}
		documents := make([]json.RawMessage, 0, len(outputs))
		for _, output := range outputs {
			raw, err := testresults.Encode(output)
			if err != nil {
				return errors.Join(runErr, e.Wrap(e.CodeInternal, err, "encoding validation output description"))
			}
			documents = append(documents, raw)
		}
		raw, err := canonical.Marshal(documents)
		if err != nil {
			return errors.Join(runErr, e.Wrap(e.CodeInternal, err, "encoding validation diagnostics"))
		}
		raw = append(raw, '\n')
		n, err := c.App.Writer.Write(raw)
		if err == nil && n != len(raw) {
			err = io.ErrShortWrite
		}
		if err != nil {
			return errors.Join(runErr, e.Wrap(e.CodeInternal, err, "writing validation output descriptions"))
		}
		return runErr
	}}
	return deprecatedNames(command, map[string]string{"validate": "test", "--config": "--validation-config"})
}
