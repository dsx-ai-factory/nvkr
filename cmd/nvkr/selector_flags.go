// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"flag"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/target"
	"github.com/urfave/cli/v2"
)

// singleSelectorFlag uses scalar parsing without relaxing the existing refusal
// of repeated catalog filters. Count each parser assignment, then refuse before
// the command action so errors retain the coded, empty-stdout contract.
type singleSelectorFlag struct {
	*cli.StringFlag
	count int
}

func (f *singleSelectorFlag) Apply(set *flag.FlagSet) error {
	f.count = 0
	if err := f.StringFlag.Apply(set); err != nil {
		return err
	}
	for _, name := range f.Names() {
		value := set.Lookup(name)
		value.Value = &selectorValue{Value: value.Value, count: &f.count}
	}
	return nil
}

func (f *singleSelectorFlag) RunAction(c *cli.Context) error {
	if f.count > 1 {
		return e.New(e.CodeUsage, "--%s may be given only once", f.Name)
	}
	return f.StringFlag.RunAction(c)
}

type selectorValue struct {
	flag.Value
	count *int
}

func (v *selectorValue) Set(value string) error {
	*v.count++
	return v.Value.Set(value)
}

func artifactPinArchitectures(c *cli.Context) ([]string, error) {
	if c.IsSet("arch") && c.IsSet("platform") {
		return nil, e.New(e.CodeUsage, "--arch and --platform cannot be combined")
	}
	if !c.IsSet("platform") {
		return c.StringSlice("arch"), nil
	}
	platforms := c.StringSlice("platform")
	if len(platforms) == 0 {
		return nil, e.New(e.CodeUsage, "--platform requires a value")
	}
	arches := make([]string, 0, len(platforms))
	for _, platform := range platforms {
		if err := target.ValidatePlatform(platform); err != nil {
			return nil, e.Wrap(e.CodeUsage, err, "invalid --platform")
		}
		arches = append(arches, target.Arch(platform))
	}
	return arches, nil
}
