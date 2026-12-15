// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/execution"
)

// Reach the real pipeline deadline through the factory helper with an admitted,
// compiled local Plan. The runtime blocks before any source or build can start.
func TestLocalProducerTimeoutBoundsNode(t *testing.T) {
	for _, local := range []bool{false, true} {
		name := "execute-node"
		if local {
			name = "local Run helper"
		}
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			marker := filepath.Join(root, "started")
			t.Setenv("NVKR_TEST_LOCAL_TIMEOUT_START", marker)
			runtime := filepath.Join(root, "docker")
			if err := os.WriteFile(runtime, []byte("#!/bin/sh\nprintf started > \"$NVKR_TEST_LOCAL_TIMEOUT_START\"\nexec sleep 30\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			base, err := catalog.LoadContext(t.Context(), testCatalogProvider(t))
			if err != nil {
				t.Fatal(err)
			}
			// Allow runtime startup under the full suite's subprocess load,
			// while bounding the blocking 30-second runtime well before completion.
			c := base.Components["kubelet"]
			c.BuildRequirements = &execution.Requirements{TimeoutSeconds: 3}
			base.Components["kubelet"] = c
			stack, err := catalog.ApplyStack(base)
			if err != nil {
				t.Fatal(err)
			}
			d, env := fixtureInputs("local-timeout", "worker", "")
			t.Setenv("PATH", root+string(os.PathListSeparator)+os.Getenv("PATH"))
			env.Runtime.Runtime = "docker"
			plan, err := Compile(t.Context(), d, env, stack, "test")
			if err != nil {
				t.Fatal(err)
			}
			if err := admitLocalPlanBase(t.Context(), plan); err != nil {
				t.Fatal(err)
			}
			n, err := plan.ExecutionFor(planNode(plan, "worker/build-kubelet"))
			if err != nil || n.ExecutionBinding != nil || !execution.TimeoutOnly(n.Requirements) {
				t.Fatalf("local timeout projection: %+v, %v", n, err)
			}
			t.Chdir(root)
			run := ExecuteNode
			if local {
				run = ExecuteLocalNode
			}
			started := time.Now()
			err = run(context.WithoutCancel(t.Context()), plan, n.ID, nil, nil)
			assertFactoryErrorCode(t, err, e.CodeTimeout)
			if _, err := os.Stat(marker); err != nil {
				t.Fatalf("node never reached runtime: %v", err)
			}
			if elapsed := time.Since(started); elapsed > 6*time.Second {
				t.Fatalf("node ignored timeout: %s", elapsed)
			}
			_, artifacts := planIndex(plan)
			if _, err := os.Stat(artifacts["result/worker/kubelet"].Path); !os.IsNotExist(err) {
				t.Fatalf("timeout wrote producer success: %v", err)
			}
		})
	}
}

func TestLocalProducerTimeoutAdmissionRejectsOtherShapes(t *testing.T) {
	for _, tc := range []struct {
		name    string
		request *execution.Requirements
		bound   bool
		want    bool
	}{
		{"one second", &execution.Requirements{TimeoutSeconds: 1}, false, true},
		{"one hour", &execution.Requirements{TimeoutSeconds: 3600}, false, true},
		{"zero", &execution.Requirements{}, false, false},
		{"over hour", &execution.Requirements{TimeoutSeconds: 3601}, false, false},
		{"overflow", &execution.Requirements{TimeoutSeconds: ^uint64(0)}, false, false},
		{"resources", &execution.Requirements{TimeoutSeconds: 1, Resources: &execution.ResourceRequest{CPUMillis: 1}}, false, false},
		{"empty resources", &execution.Requirements{TimeoutSeconds: 1, Resources: &execution.ResourceRequest{}}, false, false},
		{"host", &execution.Requirements{TimeoutSeconds: 1, AllowedHostPlatforms: []execution.HostPlatform{execution.HostPlatformLinuxAMD64}}, false, false},
		{"empty hosts", &execution.Requirements{TimeoutSeconds: 1, AllowedHostPlatforms: []execution.HostPlatform{}}, false, false},
		{"capability", &execution.Requirements{TimeoutSeconds: 1, Capabilities: []execution.CapabilityRequirement{{Name: execution.CapabilityKVM, Policy: execution.CapabilityRequired}}}, false, false},
		{"empty capabilities", &execution.Requirements{TimeoutSeconds: 1, Capabilities: []execution.CapabilityRequirement{}}, false, false},
		{"class binding", &execution.Requirements{TimeoutSeconds: 1}, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan, instruction, _ := arcTimeoutProbe(t, "build", tc.request)
			plan.Environment.GitHubARC = ""
			// This fixture's VM retains its separate host-admission contract.
			if tc.bound {
				instruction.ExecutionBinding = &execution.Binding{}
			}
			err := rejectUnsupportedLocalPlanRequirements(plan, "local test")
			if tc.want {
				if err != nil {
					t.Fatal(err)
				}
			} else {
				assertFactoryErrorCode(t, err, e.CodeEngineCapability)
			}
		})
	}
}
