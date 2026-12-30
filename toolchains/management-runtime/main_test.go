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
	"strconv"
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
	// Each invocation appends its argument count and NUL-terminated arguments to a file beside
	// the stub, so redirecting a call's output or its environment cannot hide it and argument
	// bytes cannot frame a second call.
	capture := filepath.Join(dir, "capture")
	stub := []byte("#!/bin/sh\nprintf '%s\\0' \"$#\" \"$@\" >> \"${0%/*}/capture\"\n")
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
	calls, err := invocations(out)
	if err != nil {
		return "", err
	}
	if len(calls) != 1 || len(calls[0]) == 0 {
		return "", fmt.Errorf("expected one BuildKit invocation, got %q", calls)
	}
	args := calls[0]
	dockerfiles, dockerfilesSeen := selected(args, "local", "dockerfile=")
	platforms, platformsSeen := selected(args, "opt", "platform=")
	filenames, filenamesSeen := selected(args, "opt", "filename=")
	// The pin is checked against this directory's Dockerfile, so require that BuildKit
	// reads exactly that file for exactly the requested platform.
	if args[0] != "build" || !dockerfilesSeen || !platformsSeen || !filenamesSeen ||
		!slices.Equal(dockerfiles, []string{"/src/toolchains/management-runtime"}) ||
		!slices.Equal(platforms, []string{"linux/" + arch}) || len(filenames) != 0 {
		return "", fmt.Errorf("build must read toolchains/management-runtime/Dockerfile for linux/%s only: %q", arch, args)
	}
	pins, pinsSeen := selected(args, "opt", "build-arg:GOLANG_IMAGE=")
	if !pinsSeen || len(pins) != 1 || !regexp.MustCompile(`^[^@\s]+@sha256:[0-9a-f]{64}$`).MatchString(pins[0]) {
		return "", fmt.Errorf("expected one digest-pinned compiler, got %q in %q", pins, args)
	}
	return pins[0], nil
}

// invocations reads stub calls framed as an argument count followed by that many
// NUL-terminated arguments.
func invocations(raw []byte) ([][]string, error) {
	fields := strings.Split(string(raw), "\x00")
	if fields[len(fields)-1] != "" {
		return nil, fmt.Errorf("truncated capture %q", raw)
	}
	fields = fields[:len(fields)-1]
	var calls [][]string
	for len(fields) > 0 {
		n, err := strconv.Atoi(fields[0])
		if err != nil || n < 0 || n > len(fields)-1 {
			return nil, fmt.Errorf("malformed capture %q", raw)
		}
		calls, fields = append(calls, fields[1:1+n]), fields[1+n:]
	}
	return calls, nil
}

// flagValues returns the values of a BuildKit flag in the spellings Go's flag package accepts:
// -name v, --name v, -name=v and --name=v. It does not know other flags' value slots or "--";
// selected covers the first, and the second only adds values, which fails closed.
func flagValues(args []string, name string) []string {
	var values []string
	for i := 0; i < len(args); i++ {
		flag, ok := strings.CutPrefix(args[i], "-")
		if !ok {
			continue
		}
		flag = strings.TrimPrefix(flag, "-")
		if value, ok := strings.CutPrefix(flag, name+"="); ok {
			values = append(values, value)
		} else if flag == name && i+1 < len(args) {
			values = append(values, args[i+1])
			i++
		}
	}
	return values
}

// selected returns the values of flag that start with key, with the key removed. Another
// flag's value slot can swallow a flag token (--progress --opt), so it also counts every
// argument carrying the key, bare or joined to the flag, and reports false when an argument
// the parser did not attribute to flag carries it.
func selected(args []string, flag, key string) ([]string, bool) {
	var values []string
	for _, value := range flagValues(args, flag) {
		if rest, ok := strings.CutPrefix(value, key); ok {
			values = append(values, rest)
		}
	}
	carried := 0
	for _, arg := range args {
		for _, prefix := range []string{"--" + flag + "=", "-" + flag + "="} {
			if rest, ok := strings.CutPrefix(arg, prefix); ok {
				arg = rest
				break
			}
		}
		if strings.HasPrefix(arg, key) {
			carried++
		}
	}
	return values, carried == len(values)
}

func TestCompilerBuildRejects(t *testing.T) {
	// A controlled recipe, so the mutations do not depend on the catalog's shell spelling;
	// TestCompilerImageMatchesCatalog checks the catalog recipe itself.
	const recipe = "buildctl-daemonless.sh build --frontend dockerfile.v0 \\\n" +
		"  --local context=/src --local dockerfile=/src/toolchains/management-runtime \\\n" +
		"  --opt 'platform=linux/{{.Arch}}' --opt 'build-arg:GOLANG_IMAGE=golang@sha256:" +
		"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa' \\\n" +
		"  --output type=oci,dest=/src/out/management-runtime.oci.tar\n"
	const (
		pin      = "--opt 'build-arg:GOLANG_IMAGE="
		selector = "build must read toolchains/management-runtime/Dockerfile"
		calls    = "expected one BuildKit invocation"
	)
	for _, tc := range []struct{ name, old, new, want string }{
		{"controlled recipe", "", "", ""},
		{"joined pin spelling", pin, "--opt='build-arg:GOLANG_IMAGE=", ""},
		{"selector text in another value", "--output", "--opt 'build-arg:EXTRA=platform=linux/ppc64le' --output", ""},
		{"argument starting with a newline", "--output", "--opt '\nx' --output", ""},
		{"conflicting platform", "--output", "--opt 'platform=linux/ppc64le' --output", selector},
		{"single-dash platform", "--output", "-opt=platform=linux/ppc64le --output", selector},
		{"second dockerfile", "--output", "--local dockerfile=/src --output", selector},
		{"filename selector", "--output", "--opt filename=Other.Dockerfile --output", selector},
		{"pin hidden in a value slot", "--output", "--progress --opt --opt=build-arg:GOLANG_IMAGE=docker.io/library/ubuntu@sha256:" + strings.Repeat("b", 64) + " --progress plain --output", "expected one digest-pinned compiler"},
		{"platform hidden in a value slot", "--output", "--frontend --opt --opt=platform=linux/ppc64le --frontend dockerfile.v0 --output", selector},
		{"dockerfile hidden in a value slot", "--output", "--progress --local --local=dockerfile=/evil --progress plain --output", selector},
		{"filename hidden in a value slot", "--output", "--progress --opt --opt=filename=Other --progress plain --output", selector},
		{"tag pin", "@sha256:", ":latest #", "expected one digest-pinned compiler"},
		{"no pin", pin, "--opt 'build-arg:OTHER=", "expected one digest-pinned compiler"},
		{"capture redirected", "--output", "--output x\nCAPTURE=/dev/null buildctl-daemonless.sh build; : --output", calls},
		{"joined second pin", "--output", "--opt=build-arg:GOLANG_IMAGE=docker.io/library/ubuntu@sha256:" + strings.Repeat("b", 64) + " --output", "expected one digest-pinned compiler"},
		{"pin in a second call", pin, "\nbuildctl-daemonless.sh build " + pin, calls},
		{"hidden second call", "--output", "--output x\nbuildctl-daemonless.sh build >/dev/null; : --output", calls},
		{"no call", "buildctl-daemonless.sh build", ": build", calls},
	} {
		t.Run(tc.name, func(t *testing.T) {
			changed := strings.Replace(recipe, tc.old, tc.new, 1)
			if tc.old != "" && changed == recipe {
				t.Fatalf("mutation %q does not apply", tc.old)
			}
			_, err := compilerBuild(t.Context(), t.TempDir(), []string{"sh", "-euc", changed}, "amd64")
			if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Fatalf("got %v, want an error containing %q for %q", err, tc.want, changed)
			}
		})
	}
}

func TestFlagValues(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		want []string
	}{
		{"split", []string{"build", "--opt", "a"}, []string{"a"}},
		{"joined", []string{"build", "--opt=a"}, []string{"a"}},
		{"single dash", []string{"-opt", "a", "-opt=b"}, []string{"a", "b"}},
		{"value that looks like a flag", []string{"--opt", "--opt=a"}, []string{"--opt=a"}},
		{"other flag", []string{"--optional", "a", "--local", "b"}, nil},
		{"not a flag", []string{"opt", "a"}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := flagValues(tc.args, "opt"); !slices.Equal(got, tc.want) {
				t.Fatalf("flagValues(%q) = %q, want %q", tc.args, got, tc.want)
			}
		})
	}
}

func TestInvocations(t *testing.T) {
	for _, tc := range []struct {
		name, raw string
		want      [][]string
		ok        bool
	}{
		{"one call", "2\x00build\x00\na\x00", [][]string{{"build", "\na"}}, true},
		{"two calls", "1\x00build\x000\x00", [][]string{{"build"}, {}}, true},
		{"truncated", "1\x00build", nil, false},
		{"short", "2\x00build\x00", nil, false},
		{"not a count", "build\x00", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := invocations([]byte(tc.raw))
			if (err == nil) != tc.ok || !slices.EqualFunc(got, tc.want, slices.Equal) {
				t.Fatalf("invocations(%q) = %q, %v", tc.raw, got, err)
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
