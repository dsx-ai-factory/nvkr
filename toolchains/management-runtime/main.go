// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// The runtime entrypoint replaces itself with the separately pinned executable.
// It provides the fixed umask/environment boundary without a shell or base OS.
package main

import (
	"fmt"
	"os"
	"strings"
	"syscall"
)

func main() {
	arguments := os.Args[1:]
	var environment []string
	for len(arguments) > 0 && strings.Contains(arguments[0], "=") {
		environment = append(environment, arguments[0])
		arguments = arguments[1:]
	}
	if len(arguments) == 0 || !strings.HasPrefix(arguments[0], "/nvkr/tool/") {
		fmt.Fprintln(os.Stderr, "runtime requires its mounted pinned executable")
		os.Exit(64)
	}
	syscall.Umask(0o022)
	if err := syscall.Exec(arguments[0], arguments, environment); err != nil {
		fmt.Fprintln(os.Stderr, "execute pinned tool:", err)
		os.Exit(126)
	}
}
