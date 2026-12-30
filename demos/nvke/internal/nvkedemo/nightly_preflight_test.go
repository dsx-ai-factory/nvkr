// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nvkedemo

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestNightlyPreflight stops at substitution coverage. Use the catalog pins
// rather than following NVKE main or admitting a deployment on the build host.
// Keep default input selection, resolution and the runner in sync with
// buildArtifacts in build.go. Its VM and qualification checks do not apply here.
func TestNightlyPreflight(t *testing.T) {
	enabled, err := nativeE2EOptIn("NVKR_NIGHTLY_PREFLIGHT", os.Getenv("NVKR_NIGHTLY_PREFLIGHT"))
	if err != nil {
		t.Fatal(err)
	}
	if !enabled {
		t.Skip("run make nightly-preflight on native Linux with Docker")
	}
	// Reject a bad keep value before the slower preparation steps.
	keep, err := nativeE2EOptIn("NVKR_NIGHTLY_PREFLIGHT_KEEP", os.Getenv("NVKR_NIGHTLY_PREFLIGHT_KEEP"))
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "linux" {
		t.Fatal("nightly preflight requires native Linux")
	}
	// Leave time to stop and join the active child before the test binary exits.
	deadline, ok := t.Deadline()
	if !ok || time.Until(deadline) <= time.Minute {
		t.Fatal("nightly preflight requires a test timeout longer than one minute")
	}
	signals, stop := signal.NotifyContext(t.Context(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithDeadline(signals, deadline.Add(-time.Minute))
	defer cancel()
	build, _, _, err := nativeE2EConfig(ctx, func(key string) string {
		if key == "NVKR_NVKE_E2E_CONFIG" {
			return "demos/nightly-nvke.yaml"
		}
		return ""
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := AdmitDemoBuild(ctx, build); err != nil {
		t.Fatal(err)
	}
	platform := runtime.GOOS + "/" + runtime.GOARCH
	selected, err := defaultNativeBuild(&build, platform, build.DemoExecutable)
	if err != nil {
		t.Fatal(err)
	}
	if !selected {
		t.Fatal("nightly preflight requires the default native build")
	}
	build.Repository, err = resolveExisting(build.Repository)
	if err != nil {
		t.Fatal(err)
	}
	if err := resolveSelectedBuild(ctx, build.Repository, &build); err != nil {
		t.Fatal(err)
	}
	env, err := localBuildEnvironment(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// Keep repeated checks separate from each other and the nightly attempt.
	build.AttemptPrefix = fmt.Sprintf("preflight-%d", time.Now().UnixNano())
	if !keep {
		// Keep a failed attempt for inspection.
		t.Cleanup(func() {
			if !t.Failed() {
				removePreflightAttempt(t, env, build.Repository, build.AttemptPrefix)
			}
		})
	}
	runner := Runner{Env: env, Progress: build.Progress, output: build.Progress, privateCaptureStdout: true}
	// Recompile both plans within the remaining test budget, even on a warm builder.
	if err := prepareDefaultNativeBuild(ctx, runner, &build, platform, 0); err != nil {
		t.Fatal(err)
	}
}

// TestNightlyPreflightRejectsKeepFirst reruns the preflight in a child test binary.
// The later platform check (on macOS) or deadline check (on Linux, from the short
// timeout) fails if reached, so the bad keep value must stop the run first.
func TestNightlyPreflightRejectsKeepFirst(t *testing.T) {
	child := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestNightlyPreflight$", "-test.timeout=30s")
	child.Env = append(os.Environ(), "NVKR_NIGHTLY_PREFLIGHT=1", "NVKR_NIGHTLY_PREFLIGHT_KEEP=false")
	output, err := child.CombinedOutput()
	if err == nil {
		t.Fatalf("preflight accepted NVKR_NIGHTLY_PREFLIGHT_KEEP=false:\n%s", output)
	}
	if want := "[NVKR-E-USAGE] NVKR_NIGHTLY_PREFLIGHT_KEEP must be unset, 0 or 1"; !strings.Contains(string(output), want) {
		t.Fatalf("preflight output lacks %q:\n%s", want, output)
	}
	for _, later := range []string{"nightly preflight requires native Linux", "nightly preflight requires a test timeout"} {
		if strings.Contains(string(output), later) {
			t.Fatalf("preflight continued past the keep error to %q:\n%s", later, output)
		}
	}
}

// removePreflightAttempt removes the attempt directory and toolchain image one run
// creates, so repeated make nightly-preflight runs do not accumulate several GiB each.
// Removal is best effort: a leftover is logged with its path, not a failure.
func removePreflightAttempt(t testing.TB, env []string, repository, attempt string) {
	t.Helper()
	if err := os.RemoveAll(filepath.Join(repository, ".nvkr", "native-build", attempt)); err != nil {
		t.Logf("remove preflight attempt: %v", err)
	}
	// The test reserves one minute before the binary times out.
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	tag := "localhost/nvkr-packer-toolchain:laptop-" + attempt
	// Use the build's environment, so this reaches the daemon that built the image.
	remove := exec.CommandContext(ctx, "docker", "image", "rm", tag)
	remove.Env = env
	if output, err := remove.CombinedOutput(); err != nil {
		t.Logf("remove preflight toolchain image %s: %v: %s", tag, err, output)
	}
}

func TestRemovePreflightAttempt(t *testing.T) {
	repo := t.TempDir()
	for _, name := range []string{"preflight-1", "preflight-2"} {
		if err := os.MkdirAll(filepath.Join(repo, ".nvkr", "native-build", name, "work"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	bin, record := t.TempDir(), filepath.Join(t.TempDir(), "docker.args")
	// A failing fake daemon client: removal is best effort, so the test must still pass.
	script := "#!/bin/sh\necho \"$* $BUILD_ENV\" > \"$RECORD\"\nexit 1\n"
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	logs := &logRecorder{TB: t}
	removePreflightAttempt(logs, []string{"BUILD_ENV=build-daemon", "RECORD=" + record}, repo, "preflight-1")
	// The documented way to find a leftover is this log line and its tag.
	if want := "remove preflight toolchain image localhost/nvkr-packer-toolchain:laptop-preflight-1: exit status 1"; len(logs.lines) != 1 || !strings.HasPrefix(logs.lines[0], want) {
		t.Fatalf("cleanup logs = %q, want one line starting %q", logs.lines, want)
	}
	got, err := os.ReadFile(record)
	if err != nil {
		t.Fatal(err)
	}
	if want := "image rm localhost/nvkr-packer-toolchain:laptop-preflight-1 build-daemon\n"; string(got) != want {
		t.Fatalf("docker call = %q, want %q", got, want)
	}
	if _, err := os.Stat(filepath.Join(repo, ".nvkr", "native-build", "preflight-1")); !os.IsNotExist(err) {
		t.Fatalf("attempt directory still present: %v", err)
	}
	if _, err := os.Stat(filepath.Join(repo, ".nvkr", "native-build", "preflight-2")); err != nil {
		t.Fatalf("sibling attempt removed: %v", err)
	}
}

// logRecorder keeps the lines a helper logs, so a test can assert its diagnostics.
type logRecorder struct {
	testing.TB
	lines []string
}

func (r *logRecorder) Logf(format string, args ...any) {
	r.lines = append(r.lines, fmt.Sprintf(format, args...))
}
