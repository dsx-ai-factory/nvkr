// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"fmt"
	"strings"

	client "github.com/dsx-ai-factory/nvkr/client/v1"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/validation"
	"github.com/urfave/cli/v2"
)

// shippedValidatorCatalog resolves against the working directory, like other repository-relative defaults.
const shippedValidatorCatalog = "inputs/testing/validator-catalog"

func cmdValidators() *cli.Command {
	discovery := func(describe bool) *cli.Command {
		name := "list"
		if describe {
			name = "describe"
		}
		usage, argsUsage := "list provisional validators without execution", " "
		if describe {
			usage, argsUsage = "describe one exact validator ID without execution", "<validator-id>"
		}
		return &cli.Command{Name: name, Usage: usage, ArgsUsage: argsUsage, Flags: []cli.Flag{&cli.StringFlag{Name: "validator-catalog", Value: shippedValidatorCatalog, Usage: "validator catalog directory; a complete replacement for the shipped catalog"}}, Action: func(c *cli.Context) error {
			if (!describe && c.Args().Present()) || (describe && c.Args().Len() != 1) {
				return e.New(e.CodeUsage, "invalid validator discovery arguments")
			}
			if c.String("validator-catalog") == "" {
				return e.New(e.CodeUsage, "validators %s requires a non-empty --validator-catalog", name)
			}
			sdk := client.New()
			var result any
			if describe {
				description, err := sdk.DescribeValidator(c.Context, c.String("validator-catalog"), c.Args().First())
				if err != nil {
					return err
				}
				result = description
			} else {
				descriptions, err := sdk.ListValidators(c.Context, c.String("validator-catalog"))
				if err != nil {
					return err
				}
				result = descriptions
			}
			return writeValidatorJSON(c, result)
		}}
	}
	return &cli.Command{Name: "validators", Hidden: true, Usage: "discover and run provisional imported CLI diagnostics", Subcommands: []*cli.Command{
		discovery(false), discovery(true), cmdValidatorsRun(),
	}}
}

// runValidators is the SDK call `validators run` delegates to; tests replace it.
var runValidators = func(ctx context.Context, request client.ValidationRequest) (*client.ValidationResult, error) {
	return client.New().RunValidators(ctx, request)
}

func cmdValidatorsRun() *cli.Command {
	return &cli.Command{Name: "run", Usage: "run selected validators against a completed or newly built local Run (unqualified)",
		ArgsUsage: "VALIDATOR-ID|PARENT-PATH...",
		Flags: []cli.Flag{
			&cli.StringFlag{Name: "validator-catalog", Value: shippedValidatorCatalog, Usage: "validator catalog directory; a complete replacement for the shipped catalog"},
			&cli.StringFlag{Name: "test-env", Value: "local", Usage: "test environment"},
			&cli.StringFlag{Name: "run", Usage: "existing completed local Run attempt directory"},
			&cli.StringFlag{Name: "definition", Usage: "build first: Definition YAML, repository-relative"},
			&cli.StringFlag{Name: "environment", Usage: "build first: Environment YAML, repository-relative"},
			&cli.StringFlag{Name: "attempt", Usage: "build first: new immutable attempt name"},
			&cli.StringFlag{Name: "attempts-root", Usage: "build first: attempts root (default: .nvkr/runs)"},
			&cli.GenericFlag{Name: "parameters", Value: &verbatimList{}, Usage: "run-scoped value as name=value for the selected suites that declare it (repeatable); values are recorded and printed in full, so never pass secrets"},
			&cli.GenericFlag{Name: "metadata", Value: &verbatimList{}, Usage: "a fact about this run as key=value, repeatable: at most 16 entries, keys of lowercase letters, digits, '.', '_', '-' and '/' up to 64 characters, values of 1 to 256 bytes of UTF-8 text without control or format characters or non-ASCII separators. Values are recorded and printed in full, so never pass secrets"},
			&cli.StringFlag{Name: "out", Usage: "a directory that must not exist: receives result.json and, in reports/, a copy of the report each suite declared and wrote"},
			&cli.StringFlag{Name: "workspace-root", Usage: "parent directory for private suite workspaces (default: .nvkr/validations)"},
		},
		Action: func(c *cli.Context) error {
			if !c.Args().Present() {
				return e.New(e.CodeUsage, "validators run requires validator selections")
			}
			workspace := c.String("workspace-root")
			if !c.IsSet("workspace-root") {
				workspace = ".nvkr/validations"
			}
			parameters, err := splitParameters(verbatimValues(c, "parameters"))
			if err != nil {
				return err
			}
			metadata, err := validation.ParseMetadata(verbatimValues(c, "metadata"))
			if err != nil {
				return err
			}
			// An unset shell variable must not silently retain nothing.
			if c.IsSet("out") && c.String("out") == "" {
				return e.New(e.CodeUsage, "validators run requires a non-empty --out")
			}
			request := client.ValidationRequest{Catalog: c.String("validator-catalog"), Selections: c.Args().Slice(), TestEnvironment: c.String("test-env"),
				Parameters: parameters, Metadata: metadata, Out: c.String("out"), WorkspaceRoot: workspace, Stdout: c.App.ErrWriter, Stderr: c.App.ErrWriter}
			building := c.IsSet("definition") || c.IsSet("environment") || c.IsSet("attempt") || c.IsSet("attempts-root")
			switch {
			case c.IsSet("run") && building:
				return e.New(e.CodeUsage, "--run cannot be combined with --definition, --environment, --attempt or --attempts-root")
			case c.IsSet("run"):
				if c.String("run") == "" {
					return e.New(e.CodeUsage, "validators run requires a non-empty --run")
				}
				request.Run = c.String("run")
			case building:
				if c.String("definition") == "" || c.String("environment") == "" || c.String("attempt") == "" {
					return e.New(e.CodeUsage, "building first requires --definition, --environment and --attempt")
				}
				request.Build = &client.ValidationBuildRequest{Definition: c.String("definition"), Environment: c.String("environment"), Attempt: c.String("attempt"),
					AttemptsRoot: c.String("attempts-root"), GeneratorVersion: factoryGeneratorVersion(), Stdout: c.App.ErrWriter, Stderr: c.App.ErrWriter}
			default:
				return e.New(e.CodeUsage, "validators run requires --run or --definition, --environment and --attempt")
			}
			result, err := runValidators(c.Context, request)
			if result != nil {
				// Print the record even when a suite did not pass; the suite's error stays primary.
				if writeErr := writeValidatorJSON(c, result); writeErr != nil && err == nil {
					err = writeErr
				}
			}
			return err
		}}
}

// splitParameters splits each name=value at its first '=', so a value may hold
// '=' and commas and may be empty. A refusal never repeats the value.
func splitParameters(values []string) ([]client.ValidationParameter, error) {
	parameters := make([]client.ValidationParameter, 0, len(values))
	for _, value := range values {
		name, text, ok := strings.Cut(value, "=")
		if !ok {
			return nil, e.New(e.CodeUsage, "--parameters requires name=value")
		}
		parameters = append(parameters, client.ValidationParameter{Name: name, Value: text})
	}
	return parameters, nil
}

func writeValidatorJSON(c *cli.Context, value any) error {
	raw, err := canonical.Marshal(value)
	if err != nil {
		return e.Wrap(e.CodeInternal, err, "encoding validator metadata")
	}
	if _, err := fmt.Fprintln(c.App.Writer, string(raw)); err != nil {
		return e.Wrap(e.CodeInternal, err, "writing validator metadata")
	}
	return nil
}
