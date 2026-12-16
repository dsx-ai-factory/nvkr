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
	if os.Getenv("NVKR_NIGHTLY_PREFLIGHT_KEEP") != "1" {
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

// removePreflightAttempt removes the attempt directory and toolchain image one run
// creates, so repeated make ci-check runs do not accumulate several GiB each.
// Removal is best effort: a leftover is logged with its path, not a failure.
func removePreflightAttempt(t *testing.T, env []string, repository, attempt string) {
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
