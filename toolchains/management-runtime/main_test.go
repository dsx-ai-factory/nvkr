// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
)

func TestCompilerImageMatchesCatalog(t *testing.T) {
	resolved, err := catalog.LoadContext(t.Context(), catalog.Dir("../../inputs/catalogs/management-clusters"))
	if err != nil {
		t.Fatal(err)
	}
	command := strings.Join(resolved.Components["management-aicr-runtime"].BuildCommand, "\n")
	pins := regexp.MustCompile(`build-arg:GOLANG_IMAGE=([^'"\s]+@sha256:[0-9a-f]{64})['"\s]`).FindAllStringSubmatch(command, -1)
	if len(pins) != 1 {
		t.Fatal("expected one digest-pinned Go compiler in the management runtime build command")
	}
	dockerfile, err := os.ReadFile("Dockerfile")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(dockerfile), "\nARG GOLANG_IMAGE="+pins[0][1]+"\n") {
		t.Fatalf("standalone compiler must match the management catalog: %s", pins[0][1])
	}
}

func TestLauncherExit(t *testing.T) {
	for _, tc := range []struct {
		name    string
		args    []string
		status  int
		message string
	}{
		{"absent", nil, 64, "requires its mounted pinned executable"},
		{"environment only", []string{"HOME=/private", "LC_ALL=C"}, 64, "requires its mounted pinned executable"},
		{"outside mount", []string{"/bin/sh"}, 64, "requires its mounted pinned executable"},
		{"missing executable", []string{"HOME=/private", "/nvkr/tool/nvkr-test-absent", "arg=literal"}, 126, "execute pinned tool:"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			command := exec.CommandContext(t.Context(), os.Args[0], append([]string{"-test.run=^TestLauncherProcess$", "--"}, tc.args...)...)
			command.Env = append(os.Environ(), "NVKR_LAUNCHER_TEST=1")
			out, err := command.CombinedOutput()
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != tc.status || !strings.Contains(string(out), tc.message) {
				t.Fatalf("output=%q error=%v, want status %d", out, err, tc.status)
			}
		})
	}
}

func TestLauncherProcess(t *testing.T) {
	if os.Getenv("NVKR_LAUNCHER_TEST") != "1" {
		return
	}
	for i, argument := range os.Args {
		if argument == "--" {
			os.Args = append([]string{"nvkr-runtime"}, os.Args[i+1:]...)
			main()
			t.Fatal("launcher returned")
		}
	}
	t.Fatal("missing test argument separator")
}
