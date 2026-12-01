// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

import (
	"context"
	"encoding/csv"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func unexpectedArtifactCleanup(t *testing.T) reaperCleanupCommand {
	t.Helper()
	return func(context.Context, time.Duration, string, []string) error {
		t.Error("successful invocation requested cleanup")
		return nil
	}
}

type diagnosticClosedWriter struct{}

func (diagnosticClosedWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestArtifactDiagnosticReplayFailurePreservesPrimary(t *testing.T) {
	primary := errors.New("suite failed")
	for _, failed := range []bool{false, true} {
		t.Run(map[bool]string{true: "suite-failed", false: "suite-passed"}[failed], func(t *testing.T) {
			calls := 0
			err := runArtifactDiagnostic(t.Context(), ArtifactDiagnostic{Workspace: t.TempDir(), Artifact: "/staged/nvkectl", Image: "fixture", Version: "v1", Platform: "linux/amd64", Suite: "contract"}, diagnosticClosedWriter{}, io.Discard,
				func(opts RunOptions, _ ...string) error {
					calls++
					if calls == 1 {
						return nil
					}
					if _, err := io.WriteString(opts.Stdout, "retained events\n"); err != nil {
						return err
					}
					if failed {
						return primary
					}
					return nil
				}, func(context.Context, time.Duration, string, []string) error { return nil })
			if failed {
				if !errors.Is(err, primary) {
					t.Fatal("replay replaced suite failure", err)
				}
			} else {
				var coded *e.Error
				if !errors.Is(err, io.ErrClosedPipe) || !errors.As(err, &coded) || coded.Code != e.CodeBuildFailed {
					t.Fatal("replay failure was not coded", err)
				}
			}
		})
	}
}

func TestArtifactDiagnosticIsolationAndCommands(t *testing.T) {
	for _, suite := range []string{"contract", "cli"} {
		t.Run(suite, func(t *testing.T) {
			workspace := filepath.Join(t.TempDir(), "space:comma,quote\"")
			if err := os.Mkdir(workspace, 0o700); err != nil {
				t.Fatal(err)
			}
			input := ArtifactDiagnostic{Workspace: workspace, Artifact: filepath.Join(workspace, "binary:debug,\""), Image: "go@sha256:" + strings.Repeat("a", 64), Platform: "linux/arm64", Version: "v1", Suite: suite}
			var commands [][]string
			run := func(opts RunOptions, args ...string) error {
				commands = append(commands, append([]string{}, args...))
				if opts.Runtime != "docker" {
					t.Fatal(opts.Runtime)
				}
				if args[0] == "run" && slices.Contains(args, "none") {
					_, _ = io.WriteString(opts.Stdout, "raw test results\n")
				}
				return nil
			}
			if err := runArtifactDiagnostic(t.Context(), input, io.Discard, io.Discard, run, unexpectedArtifactCleanup(t)); err != nil {
				t.Fatal(err)
			}
			if len(commands) != 2 {
				t.Fatalf("commands: %v", commands)
			}
			acquire, offline := commands[0], commands[1]
			if slices.Contains(acquire, "NVKECTL=/inputs/executable/nvkectl") || strings.Contains(strings.Join(acquire, " "), "dst=/inputs") {
				t.Fatal("artifact exposed to acquisition")
			}
			if !reflect.DeepEqual(acquire[len(acquire)-4:], []string{"--entrypoint=go", input.Image, "mod", "download"}) {
				t.Fatal(acquire)
			}
			for _, command := range [][]string{acquire, offline} {
				for flag, value := range map[string]string{"--cap-drop": "ALL", "--security-opt": "no-new-privileges", "--platform": input.Platform} {
					index := slices.Index(command, flag)
					if index < 0 || index+1 >= len(command) || command[index+1] != value {
						t.Fatalf("missing exact %s %s pair", flag, value)
					}
				}
				for _, value := range []string{"GOTOOLCHAIN=local", "GOWORK=off", "GOFLAGS=-mod=readonly -modcacherw", "CGO_ENABLED=0", "GOCACHE=/cache/go-build", "GOPATH=/cache/go", "HOME=/tmp"} {
					index := slices.Index(command, value)
					if index <= 0 || command[index-1] != "--env" {
						t.Fatalf("missing exact --env %s pair", value)
					}
				}
			}
			if index := slices.Index(offline, "--network"); index < 0 || index+1 >= len(offline) || offline[index+1] != "none" {
				t.Fatal("offline execution lost --network none")
			}
			if !slices.Contains(offline, "GO_TEST_FLAGS=-count=1 -timeout=15m -json") {
				t.Fatal("upstream test flags changed")
			}
			for _, expected := range []string{"--read-only", "ALL", "no-new-privileges", "none", "GOPROXY=off", "GO=go", "NVKECTL=/inputs/executable/nvkectl", "NVKECTL_EXPECTED_VERSION=v1", "linux/arm64"} {
				if !slices.Contains(offline, expected) {
					t.Fatalf("missing %s", expected)
				}
			}
			target := "test-artifact"
			if suite == "cli" {
				target = "test"
			}
			if !slices.Contains(offline, target) {
				t.Fatal(offline)
			}
			mounts := map[string][]string{}
			for i, arg := range offline {
				if arg == "--mount" {
					fields, err := csv.NewReader(strings.NewReader(offline[i+1])).Read()
					if err != nil {
						t.Fatal(err)
					}
					mounts[fields[2]] = fields
				}
			}
			for target, source := range map[string]string{"/src": filepath.Join(workspace, "nvke"), "/inputs/executable/nvkectl": input.Artifact} {
				if !reflect.DeepEqual(mounts["dst="+target], []string{"type=bind", "src=" + source, "dst=" + target, "readonly"}) {
					t.Fatal(mounts)
				}
			}
			if !reflect.DeepEqual(mounts["dst=/cache"], []string{"type=bind", "src=" + filepath.Join(workspace, "cache"), "dst=/cache"}) {
				t.Fatal("writable cache mount changed", mounts)
			}
			entries, err := os.ReadDir(filepath.Join(workspace, "cache"))
			if err != nil || len(entries) != 0 {
				t.Fatal("cache not initially empty", err)
			}
			raw, err := os.ReadFile(filepath.Join(workspace, "tests.jsonl"))
			if err != nil || string(raw) != "raw test results\n" {
				t.Fatal(string(raw), err)
			}
		})
	}
}

// Both phases pass the isolated-command checks before any workspace or runtime work.
func TestArtifactDiagnosticValidatesBothPhases(t *testing.T) {
	for name, change := range map[string]func(*ArtifactDiagnostic){
		"relative-workspace": func(input *ArtifactDiagnostic) { input.Workspace = "workspace" },
		"relative-artifact":  func(input *ArtifactDiagnostic) { input.Artifact = "nvkectl" },
		"option-image":       func(input *ArtifactDiagnostic) { input.Image = "--privileged" },
	} {
		t.Run(name, func(t *testing.T) {
			// Run from a parent holding an existing relative "workspace" so a refusal
			// that still created a cache there would be seen.
			parent := t.TempDir()
			t.Chdir(parent)
			if err := os.Mkdir("workspace", 0o700); err != nil {
				t.Fatal(err)
			}
			workspace := t.TempDir()
			input := ArtifactDiagnostic{Workspace: workspace, Artifact: "/staged/nvkectl", Image: "image", Version: "v1", Platform: "linux/amd64", Suite: "contract"}
			change(&input)
			if !filepath.IsAbs(input.Workspace) {
				workspace = filepath.Join(parent, input.Workspace)
			}
			err := runArtifactDiagnostic(t.Context(), input, io.Discard, io.Discard, func(RunOptions, ...string) error {
				t.Fatal("invalid command reached the runtime")
				return nil
			}, unexpectedArtifactCleanup(t))
			var coded *e.Error
			if !errors.As(err, &coded) || coded.Code != e.CodeUsage {
				t.Fatalf("got %v, want usage", err)
			}
			if _, statErr := os.Stat(filepath.Join(workspace, "cache")); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatal("refusal created the cache")
			}
		})
	}
}

func TestArtifactDiagnosticCleanupAndPrimaryFailure(t *testing.T) {
	for _, phase := range []int{1, 2} {
		t.Run(string(rune('0'+phase)), func(t *testing.T) {
			primary := errors.New("primary process failure")
			calls, cleaned := 0, 0
			err := runArtifactDiagnostic(t.Context(), ArtifactDiagnostic{Workspace: t.TempDir(), Artifact: "/staged/nvkectl", Image: "image", Version: "v1", Platform: "linux/amd64", Suite: "contract"}, io.Discard, io.Discard,
				func(_ RunOptions, _ ...string) error {
					calls++
					if calls == phase {
						return primary
					}
					return nil
				}, func(ctx context.Context, grace time.Duration, runtime string, names []string) error {
					cleaned++
					if ctx.Err() != nil || grace <= 0 || grace > reaperTerminationGrace || runtime != "docker" || len(names) != 1 {
						t.Error("cleanup lost its independent context, reserved grace or owned name")
					}
					return errors.New("cleanup failure")
				})
			if !errors.Is(err, primary) || cleaned != 1 {
				t.Fatalf("error=%v cleaned=%d", err, cleaned)
			}
		})
	}
}

func TestArtifactDiagnosticTimeoutCleanup(t *testing.T) {
	cleaned := false
	err := runArtifactDiagnostic(t.Context(), ArtifactDiagnostic{Workspace: t.TempDir(), Artifact: "/staged/nvkectl", Image: "image", Version: "v1", Platform: "linux/amd64", Suite: "contract", Timeout: time.Millisecond}, io.Discard, io.Discard,
		func(opts RunOptions, _ ...string) error {
			<-opts.ctx().Done()
			return opts.ctx().Err()
		}, func(ctx context.Context, _ time.Duration, _ string, _ []string) error {
			cleaned = true
			return ctx.Err()
		})
	var coded *e.Error
	if !errors.As(err, &coded) || coded.Code != e.CodeTimeout || !cleaned {
		t.Fatalf("%v cleaned=%t", err, cleaned)
	}
}

func TestArtifactDiagnosticIndependentWorkspaceNames(t *testing.T) {
	names := map[string]bool{}
	for range 2 {
		workspace := filepath.Join(t.TempDir(), "same-basename")
		if err := os.Mkdir(workspace, 0o700); err != nil {
			t.Fatal(err)
		}
		var name string
		err := runArtifactDiagnostic(t.Context(), ArtifactDiagnostic{Workspace: workspace, Artifact: "/staged/nvkectl", Image: "image", Version: "v1", Platform: "linux/amd64", Suite: "contract"}, io.Discard, io.Discard,
			func(_ RunOptions, args ...string) error {
				if args[0] == "run" {
					for i, argument := range args {
						if argument == "--name" {
							if name != "" && name != args[i+1] {
								t.Fatal("phases changed invocation ownership")
							}
							name = args[i+1]
						}
					}
				}
				return nil
			}, unexpectedArtifactCleanup(t))
		if err != nil || name == "" || names[name] {
			t.Fatalf("invocations share container ownership: %q %v", name, err)
		}
		names[name] = true
	}
}

func TestArtifactDiagnosticSeparateAcquisitionBudget(t *testing.T) {
	input := ArtifactDiagnostic{Workspace: t.TempDir(), Artifact: "/supplied", Image: "go@sha256:" + strings.Repeat("a", 64), Platform: "linux/amd64", Version: "v1", Suite: "contract", Timeout: time.Minute, DependencyTimeout: 30 * time.Minute}
	phase := 0
	run := func(options RunOptions, _ ...string) error {
		deadline, ok := options.Ctx.Deadline()
		if !ok {
			t.Fatal("unbounded phase")
		}
		remaining := time.Until(deadline)
		expected := 30 * time.Minute
		if phase == 1 {
			expected = time.Minute
		}
		if remaining > expected || remaining < expected-time.Second {
			t.Fatalf("phase %d budget %s, want %s", phase, remaining, expected)
		}
		phase++
		return nil
	}
	if err := runArtifactDiagnostic(t.Context(), input, io.Discard, io.Discard, run, unexpectedArtifactCleanup(t)); err != nil {
		t.Fatal(err)
	}
	if phase != 2 {
		t.Fatal(phase)
	}
}
