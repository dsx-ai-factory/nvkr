// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	nvkrerr "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/execution"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
)

func TestExecNodeTimeoutOnlyBoundsRuntimePreparation(t *testing.T) {
	for _, parentFirst := range []bool{false, true} {
		name := "producer deadline"
		if parentFirst {
			name = "earlier parent"
		}
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			marker := filepath.Join(root, "started")
			t.Setenv("NVKR_TEST_TIMEOUT_START", marker)
			runtime := filepath.Join(root, "docker")
			if err := os.WriteFile(runtime, []byte("#!/bin/sh\nprintf started > \"$NVKR_TEST_TIMEOUT_START\"\nexec sleep 30\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			toolchain := "example.test/toolchain@sha256:" + strings.Repeat("c", 64)
			fetch := testFetchNode("fetch-source", "https://example.test/source", testSourceCommit, testSourceTree, "source", toolchain, "")
			// Allow runtime startup under the full suite's subprocess load,
			// while bounding the blocking 30-second runtime well before completion.
			build := completeTestBuild(ir.Node{ID: "build-artifact", Kind: ir.KindBuild, Component: "artifact",
				Requirements: &execution.Requirements{TimeoutSeconds: 3}}, fetch)
			ctx := t.Context()
			if parentFirst {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, 100*time.Millisecond)
				defer cancel()
			}
			started := time.Now()
			result, err := (Local{}).ExecNode(build, RunOptions{Ctx: ctx, Launch: true, Runtime: runtime,
				ImageAccess: ImagePreparedOnly, SourceRoot: filepath.Join(root, "src")})
			if code(err) != nvkrerr.CodeTimeout || result != nil {
				t.Fatalf("runtime preparation returned result=%v, err=%v", result, err)
			}
			if _, err := os.Stat(marker); !parentFirst && err != nil {
				t.Fatalf("timeout-only request failed before reaching runtime: %v", err)
			}
			limit := 6 * time.Second
			if parentFirst {
				limit = time.Second
			}
			if elapsed := time.Since(started); elapsed > limit {
				t.Fatalf("runtime preparation ignored deadline for %s", elapsed)
			}
		})
	}
}

func TestCurrentPipelineAdaptersRejectExecutionRequirements(t *testing.T) {
	toolchain := "example.test/toolchain@sha256:" + strings.Repeat("c", 64)
	fetch := testFetchNode("fetch-source", "https://example.test/source", testSourceCommit, testSourceTree,
		"source", toolchain, "")
	build := completeTestBuild(ir.Node{ID: "build-artifact", Kind: ir.KindBuild, Component: "artifact",
		Requirements: &execution.Requirements{
			Resources: &execution.ResourceRequest{
				CPUMillis: 2000, MemoryMiB: 4096, EphemeralStorageMiB: 8192,
			},
			AllowedHostPlatforms: []execution.HostPlatform{execution.HostPlatformLinuxAMD64},
			Capabilities: []execution.CapabilityRequirement{{
				Name: execution.CapabilityKVM, Policy: execution.CapabilityPreferred,
			}},
			TimeoutSeconds: 7200,
		},
	}, fetch)
	tests := []struct {
		name string
		run  func() error
	}{
		{name: "direct node", run: func() error {
			_, err := (Local{}).ExecNode(build, RunOptions{Ctx: context.Background(), DryRun: true})
			return err
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if err := test.run(); code(err) != nvkrerr.CodeEngineCapability {
				t.Fatalf("adapter returned %v, want %s", err, nvkrerr.CodeEngineCapability)
			}
		})
	}
}
