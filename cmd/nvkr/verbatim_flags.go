// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"strings"

	"github.com/urfave/cli/v2"
)

// verbatimList collects each occurrence of a repeatable flag exactly as given.
// The standard string-slice flag splits a value at every comma, which would cut a
// value that holds a list, such as two image overrides or a parameter with a
// comma, into pieces that are not assignments.
type verbatimList []string

func (v *verbatimList) Set(value string) error {
	*v = append(*v, value)
	return nil
}

func (v *verbatimList) String() string {
	if v == nil {
		return ""
	}
	return strings.Join(*v, " ")
}

// verbatimValues returns each occurrence of the named verbatimList flag in the
// order given, or none when the command declares no such flag.
func verbatimValues(c *cli.Context, name string) []string {
	list, ok := c.Generic(name).(*verbatimList)
	if !ok || list == nil {
		return nil
	}
	return append([]string(nil), *list...)
}
