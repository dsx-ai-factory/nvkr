// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
)

func TestCompilerImageMatchesCatalog(t *testing.T) {
	resolved, err := catalog.LoadContext(t.Context(), catalog.Dir("../../inputs/catalogs/management-clusters"))
	if err != nil {
		t.Fatal(err)
	}
	command := resolved.Components["management-aicr-runtime"].BuildCommand
	dockerfile, err := os.ReadFile("Dockerfile")
	if err != nil {
		t.Fatal(err)
	}
	const from = "FROM ${GOLANG_IMAGE} AS compiler"
	source := string(dockerfile)
	for _, arch := range []string{"amd64", "arm64"} {
		pin := compilerBuildArg(t, command, arch)
		for _, tc := range []struct {
			name, source string
			want         bool
		}{
			{"catalog compiler", source, true},
			{"disconnected pin", strings.Replace(source, from, "FROM ubuntu AS compiler", 1), false},
			{"overridden default", strings.Replace(source, from, "ARG GOLANG_IMAGE=ubuntu\n"+from, 1), false},
		} {
			t.Run(arch+"/"+tc.name, func(t *testing.T) {
				// Require the global default and the compiler FROM as the first two instructions.
				var instructions []string
				for line := range strings.SplitSeq(tc.source, "\n") {
					line = strings.TrimSpace(line)
					if line != "" && !strings.HasPrefix(line, "#") {
						instructions = append(instructions, line)
					}
				}
				matches := len(instructions) >= 2 && instructions[0] == "ARG GOLANG_IMAGE="+pin && instructions[1] == from
				if matches != tc.want {
					t.Fatalf("compiler stage uses %s: got %t, want %t", pin, matches, tc.want)
				}
			})
		}
	}
}

// Capture the arguments passed to BuildKit, not text in comments or unexecuted shell branches.
func compilerBuildArg(t *testing.T, command []string, arch string) string {
	t.Helper()
	if len(command) != 3 || command[0] != "sh" || command[1] != "-euc" {
		t.Fatal("expected a management runtime shell recipe")
	}
	dir := t.TempDir()
	stub := []byte("#!/bin/sh\nprintf '%s\\0' \"$@\"\n")
	if err := os.WriteFile(filepath.Join(dir, "buildctl-daemonless.sh"), stub, 0o700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "sh", "-euc", strings.ReplaceAll(command[2], "{{.Arch}}", arch))
	cmd.Dir, cmd.Env = dir, []string{"PATH=" + dir}
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	// The pin is checked against this directory's Dockerfile, so require that BuildKit
	// reads exactly that file for the requested platform.
	if !strings.Contains(string(out), "\x00--local\x00dockerfile=/src/toolchains/management-runtime\x00") ||
		!strings.Contains(string(out), "\x00--opt\x00platform=linux/"+arch+"\x00") ||
		strings.Contains(string(out), "filename=") {
		t.Fatalf("build must read toolchains/management-runtime/Dockerfile for linux/%s: %q", arch, out)
	}
	pins := compilerPins(strings.Split(string(out), "\x00"))
	// Any other spelling of the build argument would hide a second pin, so count those too.
	if len(pins) != 1 || strings.Count(string(out), "build-arg:GOLANG_IMAGE=") != 1 || !regexp.MustCompile(`^[^@\s]+@sha256:[0-9a-f]{64}$`).MatchString(pins[0]) {
		t.Fatalf("expected one digest-pinned compiler, got %q in %q", pins, out)
	}
	return pins[0]
}

// compilerPins returns GOLANG_IMAGE values from both BuildKit spellings:
// --opt build-arg:GOLANG_IMAGE=<ref> and --opt=build-arg:GOLANG_IMAGE=<ref>.
func compilerPins(args []string) []string {
	var pins []string
	for i, arg := range args {
		if pin, ok := strings.CutPrefix(arg, "--opt=build-arg:GOLANG_IMAGE="); ok {
			pins = append(pins, pin)
		} else if pin, ok := strings.CutPrefix(arg, "build-arg:GOLANG_IMAGE="); ok && i > 0 && args[i-1] == "--opt" {
			pins = append(pins, pin)
		}
	}
	return pins
}

func TestCompilerPins(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		want []string
	}{
		{"split", []string{"build", "--opt", "build-arg:GOLANG_IMAGE=a"}, []string{"a"}},
		{"joined", []string{"build", "--opt=build-arg:GOLANG_IMAGE=a"}, []string{"a"}},
		{"split and joined", []string{"--opt", "build-arg:GOLANG_IMAGE=a", "--opt=build-arg:GOLANG_IMAGE=b"}, []string{"a", "b"}},
		{"not an option", []string{"build-arg:GOLANG_IMAGE=a"}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := compilerPins(tc.args); !slices.Equal(got, tc.want) {
				t.Fatalf("compilerPins(%q) = %q, want %q", tc.args, got, tc.want)
			}
		})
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
