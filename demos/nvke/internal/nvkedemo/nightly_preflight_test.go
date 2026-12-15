// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nvkedemo

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"runtime"
	"syscall"
	"testing"
	"time"
)

// TestNightlyPreflight stops at substitution coverage. Use the catalog pins
// rather than following NVKE main or admitting a deployment on the build host.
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
	signals, stop := signal.NotifyContext(t.Context(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(signals, 18*time.Minute)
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
	runner := Runner{Env: env, Progress: build.Progress, output: build.Progress, privateCaptureStdout: true}
	if err := prepareDefaultNativeBuild(ctx, runner, &build, platform); err != nil {
		t.Fatal(err)
	}
}
