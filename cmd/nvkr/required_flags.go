// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"strings"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/urfave/cli/v2"
)

// urfave/cli prints help to stdout and returns an uncoded error for missing
// required flags, before OnUsageError or Before. Preserve the declarations and
// parsing interfaces, but perform that check in our coded Before adapter.
type codedRequiredString struct{ *cli.StringFlag }

func (codedRequiredString) IsRequired() bool { return false }

type codedRequiredStrings struct{ *cli.StringSliceFlag }

func (codedRequiredStrings) IsRequired() bool { return false }

func requiredFlagDeclaration(flag cli.Flag) (cli.RequiredFlag, bool) {
	switch f := flag.(type) {
	case codedRequiredString:
		return f.StringFlag, true
	case codedRequiredStrings:
		return f.StringSliceFlag, true
	default:
		required, ok := flag.(cli.RequiredFlag)
		return required, ok
	}
}

func configureRequiredFlags(command *cli.Command) {
	var required []cli.RequiredFlag
	for i, flag := range command.Flags {
		switch f := flag.(type) {
		case *cli.StringFlag:
			if f.Required {
				required = append(required, f)
				command.Flags[i] = codedRequiredString{f}
			}
		case *cli.StringSliceFlag:
			if f.Required {
				required = append(required, f)
				command.Flags[i] = codedRequiredStrings{f}
			}
		}
	}
	if len(required) == 0 {
		return
	}
	before := command.Before
	command.Before = func(c *cli.Context) error {
		var missing []string
		for _, flag := range required {
			set := false
			for _, name := range flag.Names() {
				set = set || c.IsSet(name)
			}
			if !set {
				missing = append(missing, "--"+flag.Names()[0])
			}
		}
		if len(missing) != 0 {
			return e.New(e.CodeUsage, "required flags missing: %s", strings.Join(missing, ", "))
		}
		if before != nil {
			return before(c)
		}
		return nil
	}
}
