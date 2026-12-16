// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	authored "github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/testinput"
)

func cliTestPlan(t *testing.T, arch, mode string, outputs int) *Plan {
	t.Helper()
	base, err := catalog.LoadContext(t.Context(), testCatalogProvider(t))
	if err != nil {
		t.Fatal(err)
	}
	component := base.Components["containerd"]
	component.Platforms = []string{"linux/amd64", "linux/arm64"}
	if mode == "mixed-platforms" {
		component.Platforms = []string{"darwin/arm64", "linux/amd64", "linux/arm64"}
	}
	component.VersionStamp = map[string]string{"NKECTL_VERSION": "v1"}
	if mode == "missing-version" {
		component.VersionStamp = nil
	}
	if mode == "empty-version" {
		component.VersionStamp["NKECTL_VERSION"] = ""
	}
	image := "source.example/cli@sha256:" + strings.Repeat("a", 64)
	if mode == "local-image" {
		image = "sha256:" + strings.Repeat("a", 64)
	}
	component.ToolchainImage = image
	if mode == "map" || mode == "precedence" || mode == "fallback" {
		component.ToolchainImages = map[string]string{arch: image}
		component.ToolchainImage = ""
		if mode == "fallback" {
			component.ToolchainImages = map[string]string{map[string]string{"amd64": "arm64", "arm64": "amd64"}[arch]: image}
			component.ToolchainImage = image
		}
		if mode == "precedence" {
			component.ToolchainImage = "fallback@sha256:" + strings.Repeat("b", 64)
		}
	}
	switch mode {
	case "alias", "equal-alias", "conflicting-alias", "empty-alias":
		component.VersionStamp["NVKECTL_VERSION"] = "v1"
		if mode == "alias" {
			delete(component.VersionStamp, "NKECTL_VERSION")
		}
		if mode == "conflicting-alias" {
			component.VersionStamp["NVKECTL_VERSION"] = "v2"
		}
		if mode == "empty-alias" {
			component.VersionStamp["NVKECTL_VERSION"] = ""
		}
	case "nix":
		component.BuilderType = ir.BuilderNix
		component.Flake = &catalog.FlakePin{Ref: "github:example/tool?rev=" + component.Commit, Output: "packages.x86_64-linux.default", LockDigest: "sha256:" + strings.Repeat("b", 64), Image: "nixos/nix@sha256:" + strings.Repeat("c", 64)}
	case "acquired":
		component = catalog.Component{Platforms: []string{"linux/amd64"}, Tag: "v1.0.0", SourceDate: 1700000000, OutputType: "host-package", VersionStamp: map[string]string{"NKECTL_VERSION": "v1"}, Prebuilt: &catalog.Prebuilt{URL: "https://supplier.example/tool", Evidence: &catalog.ExternalEvidence{None: true}, Digests: map[string]string{"amd64": "sha256:" + strings.Repeat("d", 64)}}}
	case "image":
		component.OutputType = "oci-image"
	}
	name := "nvkectl"
	if selected, ok := strings.CutPrefix(mode, "component:"); ok {
		name = selected
	}
	base.Components[name] = component
	definition, environment := fixtureInputs("cli-test", "renamed-cli", DefaultRunsOn)
	environment.ToolchainAccess.PublicRoots = append(environment.ToolchainAccess.PublicRoots, "mirror.example/tools", "source.example/cli")
	definition.Outputs[0].Components = []string{name}
	definition.Outputs[0].Platform = "linux/" + arch
	if mode == "image" {
		definition.Outputs[0].Format = authored.OutputOCI
	}
	if mode == "no-cli" {
		definition.Outputs[0].Components = []string{"containerd"}
	}
	if outputs == 2 {
		other := definition.Outputs[0]
		other.Name = "other-cli"
		if mode == "mixed-platforms" {
			other.Platform = "darwin/arm64"
		}
		definition.Outputs = append([]authored.DefinitionOutput{other}, definition.Outputs...)
	}
	if mode == "relocated" {
		environment.Runtime.ImageLocations = map[string]string{"source.example/cli": "mirror.example/tools/cli"}
	}
	stack, err := catalog.ApplyStack(base)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := Compile(t.Context(), definition, environment, stack, "test")
	if err != nil {
		t.Fatal(err)
	}
	return plan
}

// cliProducer projects a CLI Plan and returns the renamed CLI output and its producer.
func cliProducer(t *testing.T, plan *Plan) (testinput.Output, testinput.Producer) {
	t.Helper()
	record, err := TestInputs(plan)
	if err != nil {
		t.Fatal(err)
	}
	for _, out := range record.Outputs {
		if out.Name == "renamed-cli" && len(out.Producers) == 1 {
			return out, out.Producers[0]
		}
	}
	t.Fatalf("no renamed-cli output in %+v", record.Outputs)
	return testinput.Output{}, testinput.Producer{}
}

// The projection records the compiled node's toolchain, including a permitted
// relocation or local image, never one it reconstructs.
func TestCLITestInputToolchains(t *testing.T) {
	for _, arch := range []string{"amd64", "arm64"} {
		for _, mode := range []string{"scalar", "map", "precedence", "fallback", "relocated", "local-image"} {
			t.Run(arch+"/"+mode, func(t *testing.T) {
				out, producer := cliProducer(t, cliTestPlan(t, arch, mode, 1))
				want := "source.example/cli@sha256:" + strings.Repeat("a", 64)
				if mode == "relocated" {
					want = "mirror.example/tools/cli@sha256:" + strings.Repeat("a", 64)
				}
				if mode == "local-image" {
					want = "sha256:" + strings.Repeat("a", 64)
				}
				if producer.ToolchainImage != want || !producer.ToolchainLocal || producer.ToolchainRefusal != "" ||
					out.Platform != "linux/"+arch || producer.VersionStamps["NKECTL_VERSION"] != "v1" {
					t.Fatalf("unexpected test input: %+v %+v", out, producer)
				}
			})
		}
	}
}

func TestCLITestInputsRejectChangedTransport(t *testing.T) {
	plan := cliTestPlan(t, "amd64", "relocated", 1)
	for i := range plan.Builds[0].Graph.Nodes {
		node := &plan.Builds[0].Graph.Nodes[i]
		if node.Kind == ir.KindBuild {
			node.Toolchain = "unauthorized.example/cli@sha256:" + strings.Repeat("a", 64)
		}
	}
	_, err := TestInputs(plan)
	assertFactoryErrorCode(t, err, e.CodePipelineDrift)
}

func TestCLITestInputsValidateEveryOutput(t *testing.T) {
	plan := cliTestPlan(t, "amd64", "scalar", 2)
	for i := range plan.Builds[0].Graph.Nodes {
		if plan.Builds[0].Graph.Nodes[i].Kind == ir.KindBuild {
			plan.Builds[0].Graph.Nodes[i].Toolchain = "tampered@sha256:" + strings.Repeat("b", 64)
		}
	}
	_, err := TestInputs(plan)
	assertFactoryErrorCode(t, err, e.CodeUnverifiedRef)
}
