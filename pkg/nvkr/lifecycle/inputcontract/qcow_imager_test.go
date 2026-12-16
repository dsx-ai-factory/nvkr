// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package inputcontract_test

import (
	"errors"
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/execution"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/lifecycle"
)

// The experiment's Definition compiles only with an Environment that grants
// the nested profile. This checks the authored inputs, not a build.
func TestCompileQCOWImagerExperiment(t *testing.T) {
	t.Chdir("../../../..")
	t.Setenv("PATH", t.TempDir()) // Pinned inputs must not need Git.
	const dir = "inputs/experiments/qcow-imager/"
	for _, tc := range []struct {
		arch, name, environment string
		granted                 bool
	}{
		{"amd64", "granted", dir + "environment-local-amd64.yaml", true},
		{"amd64", "not granted", "inputs/environments/local-linux-amd64-kvm.yaml", false},
		{"arm64", "granted", dir + "environment-local-arm64.yaml", true},
		{"arm64", "not granted", "inputs/environments/local-linux-arm64-kvm.yaml", false},
	} {
		t.Run(tc.arch+"/"+tc.name, func(t *testing.T) {
			definition := dir + "definition-" + tc.arch + ".yaml"
			plan, err := lifecycle.CompileFiles(t.Context(), definition, tc.environment, "test")
			if !tc.granted {
				coded, ok := errors.AsType[*e.Error](err)
				want := `Environment does not allow BuildKit profile "rootless-nested-build-v1" for qcow-imager-` + tc.arch
				if plan != nil || !ok || coded.Code != e.CodeEngineCapability || !strings.Contains(err.Error(), want) {
					t.Fatalf("want an engine capability refusal containing %q, got %v", want, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(plan.Builds) != 1 || plan.Builds[0].Platform != "linux/"+tc.arch {
				t.Fatalf("want one linux/%s build, got %+v", tc.arch, plan.Builds)
			}
			output := plan.Definition.Outputs[0]
			if output.Imager == nil || output.Imager.Member != "qcow-imager.efi" || output.Imager.Profile != "qcow-imager-v1" {
				t.Fatalf("output lost its imager declaration: %+v", output)
			}
			builds := 0
			for _, node := range plan.Builds[0].Graph.Nodes {
				if node.Kind != ir.KindBuild {
					continue
				}
				builds++
				if node.Component != "qcow-imager-"+tc.arch || node.BuilderType != ir.BuilderBuildKit ||
					node.BuildKitProfile != execution.RootlessNestedBuildProfile || node.BuildKitProfileGrant != node.BuildKitProfile ||
					!node.SourceReadOnly || node.WriteDir != "nvkr-output" || len(node.Materials) != 0 || node.ToolchainProducer != nil {
					t.Fatalf("unexpected nested build node: %+v", node)
				}
			}
			if builds != 1 {
				t.Fatalf("want one build node, got %d", builds)
			}
			if _, err := plan.ImageUses("local"); err != nil {
				t.Fatalf("Environment does not admit the Run images: %v", err)
			}
		})
	}
}
