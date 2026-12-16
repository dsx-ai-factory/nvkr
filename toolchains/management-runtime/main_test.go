// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"fmt"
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

func compilerBuildArg(t *testing.T, command []string, arch string) string {
	t.Helper()
	pin, err := compilerBuild(t.Context(), t.TempDir(), command, arch)
	if err != nil {
		t.Fatal(err)
	}
	return pin
}

// compilerBuild runs the recipe with a stub BuildKit and returns the compiler pin of its
// single build call. It captures the arguments passed to BuildKit, not text in comments or
// unexecuted shell branches.
func compilerBuild(ctx context.Context, dir string, command []string, arch string) (string, error) {
	if len(command) != 3 || command[0] != "sh" || command[1] != "-euc" {
		return "", errors.New("expected a management runtime shell recipe")
	}
	// One line of NUL-terminated arguments per invocation, appended to a file so that
	// redirecting a call's output cannot hide it.
	capture := filepath.Join(dir, "capture")
	stub := []byte("#!/bin/sh\n{ printf '%s\\0' \"$@\"; printf '\\n'; } >> '" + capture + "'\n")
	if err := os.WriteFile(filepath.Join(dir, "buildctl-daemonless.sh"), stub, 0o700); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "sh", "-euc", strings.ReplaceAll(command[2], "{{.Arch}}", arch))
	cmd.Dir, cmd.Env = dir, []string{"PATH=" + dir}
	if output, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("run recipe: %w: %s", err, output)
	}
	out, err := os.ReadFile(capture)
	if err != nil {
		return "", fmt.Errorf("expected one BuildKit invocation: %w", err)
	}
	calls := strings.Split(strings.TrimSuffix(string(out), "\x00\n"), "\x00\n")
	if len(calls) != 1 {
		return "", fmt.Errorf("expected one BuildKit invocation, got %d: %q", len(calls), out)
	}
	args := strings.Split(calls[0], "\x00")
	count := func(substr string) int {
		n := 0
		for _, arg := range args {
			n += strings.Count(arg, substr)
		}
		return n
	}
	// The pin is checked against this directory's Dockerfile, so require that BuildKit
	// reads exactly that file for exactly the requested platform.
	if args[0] != "build" || count("dockerfile=") != 1 || count("platform=") != 1 || count("filename=") != 0 ||
		!slices.Contains(pairs(args), "--local dockerfile=/src/toolchains/management-runtime") ||
		!slices.Contains(pairs(args), "--opt platform=linux/"+arch) {
		return "", fmt.Errorf("build must read toolchains/management-runtime/Dockerfile for linux/%s only: %q", arch, args)
	}
	pins := compilerPins(args)
	// Any other spelling of the build argument would hide a second pin, so count those too.
	if len(pins) != 1 || count("build-arg:GOLANG_IMAGE=") != 1 || !regexp.MustCompile(`^[^@\s]+@sha256:[0-9a-f]{64}$`).MatchString(pins[0]) {
		return "", fmt.Errorf("expected one digest-pinned compiler, got %q in %q", pins, args)
	}
	return pins[0], nil
}

// pairs joins each argument with the one after it, so a flag and its value compare as one string.
func pairs(args []string) []string {
	var joined []string
	for i := 1; i < len(args); i++ {
		joined = append(joined, args[i-1]+" "+args[i])
	}
	return joined
}

func TestCompilerBuildRejects(t *testing.T) {
	resolved, err := catalog.LoadContext(t.Context(), catalog.Dir("../../inputs/catalogs/management-clusters"))
	if err != nil {
		t.Fatal(err)
	}
	command := resolved.Components["management-aicr-runtime"].BuildCommand
	if _, err := compilerBuild(t.Context(), t.TempDir(), command, "amd64"); err != nil {
		t.Fatalf("catalog recipe: %v", err)
	}
	const pin = "--opt 'build-arg:GOLANG_IMAGE="
	if len(command) != 3 || strings.Count(command[2], pin) != 1 || strings.Count(command[2], "--output") != 1 {
		t.Fatal("unexpected management runtime recipe shape")
	}
	const (
		selector = "build must read toolchains/management-runtime/Dockerfile"
		calls    = "expected one BuildKit invocation"
	)
	for _, tc := range []struct{ name, old, new, want string }{
		{"conflicting platform", "--output", "--opt 'platform=linux/ppc64le' --output", selector},
		{"second dockerfile", "--output", "--local dockerfile=/src --output", selector},
		{"filename selector", "--output", "--opt filename=Other.Dockerfile --output", selector},
		{"joined second pin", "--output", "--opt=build-arg:GOLANG_IMAGE=docker.io/library/ubuntu@sha256:" + strings.Repeat("b", 64) + " --output", "expected one digest-pinned compiler"},
		{"pin in a second call", pin, "\nbuildctl-daemonless.sh build " + pin, calls},
		{"hidden second call", "--output", "--output x\nbuildctl-daemonless.sh build >/dev/null; : --output", calls},
		{"no call", "buildctl-daemonless.sh build", ": build", calls},
	} {
		t.Run(tc.name, func(t *testing.T) {
			changed := []string{command[0], command[1], strings.Replace(command[2], tc.old, tc.new, 1)}
			if _, err := compilerBuild(t.Context(), t.TempDir(), changed, "amd64"); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want an error containing %q for %q", err, tc.want, changed[2])
			}
		})
	}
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
