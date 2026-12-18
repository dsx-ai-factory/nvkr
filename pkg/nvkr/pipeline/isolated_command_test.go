// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func isolatedFixture(t *testing.T) IsolatedCommand {
	t.Helper()
	root := filepath.Join(t.TempDir(), "space:comma,quote\"")
	return IsolatedCommand{
		Image: "go@sha256:" + strings.Repeat("a", 64), Platform: "linux/arm64",
		Source: filepath.Join(root, "source"), Cache: filepath.Join(root, "cache"), WorkingDirectory: "cli",
		Inputs:      []IsolatedMount{{Source: filepath.Join(root, "inputs", "executable", "nvkectl"), Target: "/inputs/executable/nvkectl"}},
		Command:     []string{"make", "test", "FLAGS=-count=1 -json"},
		Environment: []string{"GOCACHE=/cache/go-build", "NVKECTL=/inputs/executable/nvkectl"},
		Offline:     true, Timeout: time.Minute,
	}
}

func mountsOf(t *testing.T, args []string) map[string][]string {
	t.Helper()
	mounts := map[string][]string{}
	for i, arg := range args {
		if arg == "--mount" {
			fields, err := csv.NewReader(strings.NewReader(args[i+1])).Read()
			if err != nil {
				t.Fatal(err)
			}
			mounts[fields[2]] = fields
		}
	}
	return mounts
}

func flagValue(args []string, flag string) (string, bool) {
	index := slices.Index(args, flag)
	if index < 0 || index+1 >= len(args) {
		return "", false
	}
	return args[index+1], true
}

func TestIsolatedCommandArguments(t *testing.T) {
	for _, offline := range []bool{true, false} {
		t.Run(map[bool]string{true: "offline", false: "networked"}[offline], func(t *testing.T) {
			command := isolatedFixture(t)
			command.Offline = offline
			if offline {
				// Only the test phase gets a report directory.
				command.Reports = t.TempDir()
			} else {
				command.Inputs = nil
			}
			var args []string
			run := func(opts RunOptions, arguments ...string) error {
				if opts.Runtime != "docker" {
					t.Fatal(opts.Runtime)
				}
				args = append([]string{}, arguments...)
				return nil
			}
			if err := runIsolatedCommand(t.Context(), "nvkr-fixture", command, io.Discard, io.Discard, run, unexpectedCleanup(t)); err != nil {
				t.Fatal(err)
			}
			if args[0] != "run" || !slices.Contains(args, "--rm") || !slices.Contains(args, "--init") || !slices.Contains(args, "--read-only") {
				t.Fatal("isolation baseline lost", args)
			}
			for flag, value := range map[string]string{"--pull": "never", "--name": "nvkr-fixture", "--platform": "linux/arm64", "--cap-drop": "ALL",
				"--security-opt": "no-new-privileges", "--workdir": "/src/cli", "--tmpfs": "/tmp:rw,exec,mode=1777"} {
				if got, ok := flagValue(args, flag); !ok || got != value {
					t.Fatalf("%s = %q, want %q", flag, got, value)
				}
			}
			if user, ok := flagValue(args, "--user"); !ok || user != fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid()) {
				t.Fatal("container must run as the invoking user, not the image default", user)
			}
			// The test phase is offline; acquisition keeps the runtime's default network.
			network, _ := flagValue(args, "--network")
			networkFlags := slices.IndexFunc(args, func(arg string) bool { return strings.HasPrefix(arg, "--net") })
			if offline && network != "none" || !offline && networkFlags >= 0 {
				t.Fatalf("offline=%t but --network=%q", offline, network)
			}
			for _, value := range command.Environment {
				index := slices.Index(args, value)
				if index <= 0 || args[index-1] != "--env" {
					t.Fatalf("missing exact --env %s pair", value)
				}
			}
			// Docker's configured proxies never reach the container.
			for _, name := range dockerProxyVariables {
				index := slices.Index(args, name+"=")
				if index <= 0 || args[index-1] != "--env" {
					t.Fatalf("proxy variable %s not bound empty", name)
				}
			}
			mounts := mountsOf(t, args)
			want := map[string][]string{
				"dst=/src":   {"type=bind", "src=" + command.Source, "dst=/src", "readonly"},
				"dst=/cache": {"type=bind", "src=" + command.Cache, "dst=/cache"},
			}
			for _, input := range command.Inputs {
				want["dst="+input.Target] = []string{"type=bind", "src=" + input.Source, "dst=" + input.Target, "readonly"}
			}
			if command.Reports != "" {
				want["dst=/reports"] = []string{"type=bind", "src=" + command.Reports, "dst=/reports"}
			}
			if !reflect.DeepEqual(mounts, want) {
				t.Fatalf("mounts = %v, want %v", mounts, want)
			}
			// The executable replaces any image entrypoint; the remaining
			// arguments follow the image unchanged.
			tail := append([]string{"--entrypoint=" + command.Command[0], command.Image}, command.Command[1:]...)
			if !reflect.DeepEqual(args[len(args)-len(tail):], tail) {
				t.Fatal("entrypoint, image and argument vector must end the invocation unchanged", args)
			}
		})
	}
}

// A proxy the command sets explicitly is kept; the rest stay empty.
func TestIsolatedCommandKeepsExplicitProxy(t *testing.T) {
	command := isolatedFixture(t)
	command.Environment = append(command.Environment, "HTTPS_PROXY=http://proxy.example.test:3128")
	args := command.arguments("nvkr-fixture")
	if slices.Contains(args, "HTTPS_PROXY=") || !slices.Contains(args, "HTTPS_PROXY=http://proxy.example.test:3128") || !slices.Contains(args, "https_proxy=") {
		t.Fatal("explicit proxy binding not kept alone", args)
	}
}

func TestIsolatedCommandRefusesBeforeRuntime(t *testing.T) {
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	for _, tc := range []struct {
		name   string
		ctx    context.Context
		mutate func(*IsolatedCommand)
		code   e.Code
	}{
		{"nil-context", nil, func(*IsolatedCommand) {}, e.CodeUsage},
		{"canceled", canceled, func(*IsolatedCommand) {}, e.CodeTimeout},
		{"platform", t.Context(), func(c *IsolatedCommand) { c.Platform = "darwin/arm64" }, e.CodeUsage},
		{"empty-image", t.Context(), func(c *IsolatedCommand) { c.Image = "" }, e.CodeUsage},
		{"option-image", t.Context(), func(c *IsolatedCommand) { c.Image = "--privileged" }, e.CodeUsage},
		{"relative-source", t.Context(), func(c *IsolatedCommand) { c.Source = "source" }, e.CodeUsage},
		{"relative-cache", t.Context(), func(c *IsolatedCommand) { c.Cache = "cache" }, e.CodeUsage},
		{"relative-reports", t.Context(), func(c *IsolatedCommand) { c.Reports = "reports" }, e.CodeUsage},
		{"reports-target", t.Context(), func(c *IsolatedCommand) { c.Inputs[0].Target = "/reports/nvkectl" }, e.CodeUsage},
		{"escaping-directory", t.Context(), func(c *IsolatedCommand) { c.WorkingDirectory = "../cli" }, e.CodeUsage},
		{"absolute-directory", t.Context(), func(c *IsolatedCommand) { c.WorkingDirectory = "/cli" }, e.CodeUsage},
		{"unclean-directory", t.Context(), func(c *IsolatedCommand) { c.WorkingDirectory = "cli/" }, e.CodeUsage},
		{"empty-command", t.Context(), func(c *IsolatedCommand) { c.Command = nil }, e.CodeUsage},
		{"empty-executable", t.Context(), func(c *IsolatedCommand) { c.Command = []string{""} }, e.CodeUsage},
		{"unnamed-environment", t.Context(), func(c *IsolatedCommand) { c.Environment = []string{"=value"} }, e.CodeUsage},
		{"option-environment", t.Context(), func(c *IsolatedCommand) { c.Environment = []string{"--privileged"} }, e.CodeUsage},
		{"relative-input", t.Context(), func(c *IsolatedCommand) { c.Inputs[0].Source = "nvkectl" }, e.CodeUsage},
		{"relative-target", t.Context(), func(c *IsolatedCommand) { c.Inputs[0].Target = "inputs/nvkectl" }, e.CodeUsage},
		{"source-target", t.Context(), func(c *IsolatedCommand) { c.Inputs[0].Target = "/src/cli/nvkectl" }, e.CodeUsage},
		{"cache-target", t.Context(), func(c *IsolatedCommand) { c.Inputs[0].Target = "/cache" }, e.CodeUsage},
		{"tmp-target", t.Context(), func(c *IsolatedCommand) { c.Inputs[0].Target = "/tmp/nvkectl" }, e.CodeUsage},
		{"root-target", t.Context(), func(c *IsolatedCommand) { c.Inputs[0].Target = "/" }, e.CodeUsage},
		{"system-target", t.Context(), func(c *IsolatedCommand) { c.Inputs[0].Target = "/etc/passwd" }, e.CodeUsage},
		{"inputs-root-target", t.Context(), func(c *IsolatedCommand) { c.Inputs[0].Target = "/inputs" }, e.CodeUsage},
		{"inputs-prefix-target", t.Context(), func(c *IsolatedCommand) { c.Inputs[0].Target = "/inputsx/nvkectl" }, e.CodeUsage},
		{"escaping-target", t.Context(), func(c *IsolatedCommand) { c.Inputs[0].Target = "/inputs/../etc/passwd" }, e.CodeUsage},
		{"duplicate-target", t.Context(), func(c *IsolatedCommand) { c.Inputs = append(c.Inputs, c.Inputs[0]) }, e.CodeUsage},
		{"no-timeout", t.Context(), func(c *IsolatedCommand) { c.Timeout = 0 }, e.CodeUsage},
	} {
		t.Run(tc.name, func(t *testing.T) {
			command := isolatedFixture(t)
			tc.mutate(&command)
			err := runIsolatedCommand(tc.ctx, "nvkr-fixture", command, io.Discard, io.Discard, func(RunOptions, ...string) error {
				t.Fatal("refused command reached the runtime")
				return nil
			}, unexpectedCleanup(t))
			var coded *e.Error
			if !errors.As(err, &coded) || coded.Code != tc.code {
				t.Fatalf("got %v, want %s", err, tc.code)
			}
		})
	}
}

func TestIsolatedCommandRefusesRoot(t *testing.T) {
	for _, tc := range []struct {
		uid     int
		refused bool
	}{{0, true}, {1, false}, {501, false}, {65534, false}} {
		err := admitIsolatedUser(tc.uid)
		var coded *e.Error
		if tc.refused != (err != nil) || (err != nil && (!errors.As(err, &coded) || coded.Code != e.CodeEngineCapability)) {
			t.Fatalf("uid %d: %v", tc.uid, err)
		}
	}
	if os.Getuid() == 0 {
		// Under root the public entry point must refuse before any runtime work.
		err := RunIsolatedCommand(t.Context(), isolatedFixture(t), io.Discard, io.Discard)
		var coded *e.Error
		if !errors.As(err, &coded) || coded.Code != e.CodeEngineCapability {
			t.Fatalf("root was admitted: %v", err)
		}
	}
}

func TestIsolatedCommandPreservesExitStatus(t *testing.T) {
	exit := exec.Command("sh", "-c", "exit 3").Run()
	cleaned := 0
	err := runIsolatedFixture(t, isolatedFixture(t), func(RunOptions, ...string) error { return exit },
		func(_ context.Context, _ time.Duration, _ string, names []string) error {
			cleaned++
			if len(names) != 1 || names[0] != "nvkr-fixture" {
				t.Errorf("cleanup lost the owned name: %v", names)
			}
			return nil
		})
	var status *exec.ExitError
	if !errors.As(err, &status) || status.ExitCode() != 3 {
		t.Fatalf("exit status not preserved: %v", err)
	}
	if cleaned != 1 {
		t.Fatal("failed container was not reaped")
	}
	if errors.Is(err, ErrContainerNotRemoved) {
		t.Fatal("confirmed removal reported as a cleanup failure", err)
	}
}

func TestIsolatedCommandReportsUnremovedContainer(t *testing.T) {
	exit := exec.Command("sh", "-c", "exit 3").Run()
	timedOut := func(opts RunOptions, _ ...string) error {
		<-opts.ctx().Done()
		return opts.ctx().Err()
	}
	for _, tc := range []struct {
		name string
		run  func(RunOptions, ...string) error
		code e.Code
	}{
		{"failed", func(RunOptions, ...string) error { return exit }, ""},
		{"timeout", timedOut, e.CodeTimeout},
		{"launch-error", func(RunOptions, ...string) error { return e.New(e.CodeBuildFailed, "runtime unavailable") }, e.CodeBuildFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			command := isolatedFixture(t)
			if tc.code == e.CodeTimeout {
				command.Timeout = isolatedTestTimeout
			}
			// The cleanup client itself exits 1, as `docker rm` does when it fails.
			cleanupExit := exec.Command("sh", "-c", "exit 1").Run()
			err := runIsolatedFixture(t, command, tc.run, func(context.Context, time.Duration, string, []string) error {
				return cleanupExit
			})
			if !errors.Is(err, ErrContainerNotRemoved) {
				t.Fatalf("unremoved container not reported: %v", err)
			}
			// The run's own outcome stays primary, and the cleanup client's exit
			// status is never visible as the run's.
			var status *exec.ExitError
			var coded *e.Error
			switch {
			case tc.code == "" && (!errors.As(err, &status) || status.ExitCode() != 3):
				t.Fatalf("exit status lost: %v", err)
			case tc.code != "" && (!errors.As(err, &coded) || coded.Code != tc.code):
				t.Fatalf("got %v, want %s", err, tc.code)
			case tc.code != "" && errors.As(err, &status):
				t.Fatalf("cleanup exit status %d exposed as the run's: %v", status.ExitCode(), err)
			}
		})
	}
}

// fakeDocker writes a runtime stand-in: `rm` exits with rmStatus, `ps` prints
// listed and exits with psStatus.
func fakeDocker(t *testing.T, rmStatus int, listed string, psStatus int) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "docker")
	script := fmt.Sprintf("#!/bin/sh\ncase \"$1\" in\nrm) [ \"$2\" = -fv ] || exit 98; exit %d ;;\nps) printf '%%s' '%s'; exit %d ;;\nesac\nexit 99\n", rmStatus, listed, psStatus)
	if err := os.WriteFile(path, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestRemoveIsolatedContainerConfirmsAbsence(t *testing.T) {
	for _, tc := range []struct {
		name               string
		rmStatus, psStatus int
		listed             string
		removed            bool
	}{
		{"removed", 0, 0, "", true},
		{"removed-without-listing", 0, 1, "", true},
		{"already-removed", 1, 0, "", true},
		{"other-name-only", 1, 0, "nvkr-fixture-2\n", true},
		{"still-present", 1, 0, "nvkr-fixture-2\nnvkr-fixture\n", false},
		{"listing-failed", 1, 1, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			docker := fakeDocker(t, tc.rmStatus, tc.listed, tc.psStatus)
			err := removeIsolatedContainer(t.Context(), time.Second, docker, []string{"nvkr-fixture"})
			if tc.removed != (err == nil) {
				t.Fatalf("removed=%t, got %v", tc.removed, err)
			}
		})
	}
}

func TestIsolatedCommandTimeoutStopsAndReaps(t *testing.T) {
	command := isolatedFixture(t)
	command.Timeout = isolatedTestTimeout
	cleaned := false
	err := runIsolatedFixture(t, command, func(opts RunOptions, _ ...string) error {
		<-opts.ctx().Done()
		return opts.ctx().Err()
	}, func(ctx context.Context, _ time.Duration, _ string, _ []string) error {
		cleaned = ctx.Err() == nil
		return nil
	})
	var coded *e.Error
	if !errors.As(err, &coded) || coded.Code != e.CodeTimeout || !cleaned {
		t.Fatalf("%v cleaned=%t", err, cleaned)
	}
}

// The first of the command's timeout and the caller's cancellation or deadline
// decides the cause, even when the other arrives during cleanup.
func TestIsolatedCommandKeepsFirstStopCause(t *testing.T) {
	stopped := func(opts RunOptions, _ ...string) error {
		<-opts.ctx().Done()
		return opts.ctx().Err()
	}
	for _, tc := range []struct {
		name     string
		timeout  time.Duration
		caller   func(context.Context) (context.Context, context.CancelFunc)
		late     bool // cancel the caller during cleanup
		timedOut bool
	}{
		{"own-timeout", isolatedTestTimeout, context.WithCancel, false, true},
		{"own-timeout-then-caller-cancel", isolatedTestTimeout, context.WithCancel, true, true},
		{"caller-cancel", time.Hour, func(ctx context.Context) (context.Context, context.CancelFunc) {
			ctx, cancel := context.WithCancel(ctx)
			cancel()
			return ctx, cancel
		}, false, false},
		{"caller-deadline", time.Hour, func(ctx context.Context) (context.Context, context.CancelFunc) {
			return context.WithTimeout(ctx, time.Millisecond)
		}, false, false},
		{"caller-cause-before-start", time.Hour, func(ctx context.Context) (context.Context, context.CancelFunc) {
			ctx, cancel := context.WithCancelCause(ctx)
			cancel(errSuperseded)
			return ctx, func() { cancel(nil) }
		}, false, false},
		{"caller-cause-while-running", time.Hour, func(ctx context.Context) (context.Context, context.CancelFunc) {
			ctx, cancel := context.WithCancelCause(ctx)
			time.AfterFunc(time.Millisecond, func() { cancel(errSuperseded) })
			return ctx, func() { cancel(nil) }
		}, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			command := isolatedFixture(t)
			command.Timeout = tc.timeout
			ctx, cancel := tc.caller(t.Context())
			defer cancel()
			err := runBoundedContainer(ctx, "nvkr-fixture", command.Timeout, command.arguments("nvkr-fixture"), io.Discard, io.Discard, stopped,
				func(context.Context, time.Duration, string, []string) error {
					if tc.late {
						cancel()
					}
					return nil
				})
			var coded *e.Error
			if !errors.As(err, &coded) || coded.Code != e.CodeTimeout || errors.Is(err, ErrCommandTimedOut) != tc.timedOut {
				t.Fatalf("got %v, want own timeout %t", err, tc.timedOut)
			}
			// A caller's own cause must still read as its cancellation or deadline.
			if !tc.timedOut && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("caller stop lost: %v", err)
			}
		})
	}
}

var errSuperseded = errors.New("request superseded")

// A command refused before start because the caller stopped with its own cause
// keeps that cause and still reads as a cancellation.
func TestIsolatedCommandKeepsCallerCauseBeforeStart(t *testing.T) {
	ctx, cancel := context.WithCancelCause(t.Context())
	cancel(errSuperseded)
	err := runIsolatedCommand(ctx, "nvkr-fixture", isolatedFixture(t), io.Discard, io.Discard,
		func(RunOptions, ...string) error { t.Fatal("command started after cancellation"); return nil },
		unexpectedCleanup(t))
	var coded *e.Error
	if !errors.As(err, &coded) || coded.Code != e.CodeTimeout || !errors.Is(err, context.Canceled) || !errors.Is(err, errSuperseded) {
		t.Fatalf("got %v", err)
	}
}

// A registration refused after the caller stopped with its own cause still
// reads as a cancellation, so setup is recorded as canceled.
func TestRegisterContainerKeepsCallerStop(t *testing.T) {
	ctx, cancel := context.WithCancelCause(t.Context())
	cancel(errSuperseded)
	err := registerContainer(RunOptions{Ctx: ctx}, "nvkr-fixture")
	var coded *e.Error
	if !errors.As(err, &coded) || coded.Code != e.CodeTimeout || !errors.Is(err, context.Canceled) || !errors.Is(err, errSuperseded) {
		t.Fatalf("got %v", err)
	}
}

// isolatedTestTimeout is the command timeout for tests that need it to fire.
// The timeout starts only after the container is registered, so it never
// preempts the fake runtime.
const isolatedTestTimeout = time.Millisecond

// A command that returned successfully stays successful when the caller
// cancels before cleanup; the invocation reports the cancellation.
func TestIsolatedCommandKeepsSuccessBeforeLateCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	command := isolatedFixture(t)
	err := runBoundedContainer(ctx, "nvkr-fixture", command.Timeout, command.arguments("nvkr-fixture"), io.Discard, io.Discard,
		func(RunOptions, ...string) error {
			cancel()
			return nil
		}, func(context.Context, time.Duration, string, []string) error { return nil })
	if err != nil {
		t.Fatalf("successful command replaced by a later cancellation: %v", err)
	}
}

// runIsolatedFixture runs the fixture under a fixed owned name.
func runIsolatedFixture(t *testing.T, command IsolatedCommand, run func(RunOptions, ...string) error, cleanup reaperCleanupCommand) error {
	t.Helper()
	return runIsolatedCommand(t.Context(), "nvkr-fixture", command, io.Discard, io.Discard, run, cleanup)
}

func unexpectedCleanup(t *testing.T) reaperCleanupCommand {
	t.Helper()
	return func(context.Context, time.Duration, string, []string) error {
		t.Error("successful invocation requested cleanup")
		return nil
	}
}
