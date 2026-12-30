// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"maps"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	authored "github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/provenance"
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

// cliProducer returns the producer facts PlanProducers records for one output.
func cliProducer(t *testing.T, plan *Plan, output string) (provenance.Output, provenance.Producer) {
	t.Helper()
	outputs, _, err := PlanProducers(plan)
	if err != nil {
		t.Fatal(err)
	}
	for _, out := range outputs {
		if out.Name == output {
			if len(out.Producers) != 1 {
				t.Fatalf("output %q producers: %+v", output, out.Producers)
			}
			return out, out.Producers[0]
		}
	}
	t.Fatalf("no producer facts for %q", output)
	return provenance.Output{}, provenance.Producer{}
}

// Validation binds a CLI's toolchain image from these facts, for every way
// the catalog can pin and the Environment can relocate it.
func TestCLIPlanProducerToolchains(t *testing.T) {
	for _, arch := range []string{"amd64", "arm64"} {
		for _, mode := range []string{"scalar", "map", "precedence", "fallback", "relocated", "local-image"} {
			t.Run(arch+"/"+mode, func(t *testing.T) {
				out, p := cliProducer(t, cliTestPlan(t, arch, mode, 1), "renamed-cli")
				want := "source.example/cli@sha256:" + strings.Repeat("a", 64)
				if mode == "relocated" {
					want = "mirror.example/tools/cli@sha256:" + strings.Repeat("a", 64)
				}
				if mode == "local-image" {
					want = "sha256:" + strings.Repeat("a", 64)
				}
				if p.ToolchainImage != want || p.ToolchainBuild != "" || out.Platform != "linux/"+arch || out.Format != authored.OutputExecutable ||
					p.VersionStamps["NKECTL_VERSION"] != "v1" || p.Source == nil {
					t.Fatalf("unexpected facts: %+v %+v", out, p)
				}
			})
		}
	}
}

// Facts are recorded per named output and platform; nothing falls back to another output.
func TestCLIPlanProducerOutputs(t *testing.T) {
	for _, output := range []string{"other-cli", "renamed-cli"} {
		if out, _ := cliProducer(t, cliTestPlan(t, "amd64", "scalar", 2), output); out.Name != output {
			t.Fatalf("selected %q for %q", out.Name, output)
		}
	}
	plan := cliTestPlan(t, "arm64", "mixed-platforms", 2)
	if out, _ := cliProducer(t, plan, "renamed-cli"); out.Platform != "linux/arm64" {
		t.Fatalf("Linux output platform %q", out.Platform)
	}
	if out, _ := cliProducer(t, plan, "other-cli"); out.Platform != "darwin/arm64" {
		t.Fatalf("Darwin output platform %q", out.Platform)
	}
}

func TestCLIPlanProducerRejectsChangedTransport(t *testing.T) {
	plan := cliTestPlan(t, "amd64", "relocated", 1)
	for i := range plan.Builds[0].Graph.Nodes {
		node := &plan.Builds[0].Graph.Nodes[i]
		if node.Kind == ir.KindBuild {
			node.Toolchain = "unauthorized.example/cli@sha256:" + strings.Repeat("a", 64)
		}
	}
	outputs, _, err := PlanProducers(plan)
	assertFactoryErrorCode(t, err, e.CodePipelineDrift)
	if outputs != nil {
		t.Fatal("changed transport emitted producer facts")
	}
}

func TestCLIPlanProducerValidatesUnselectedOutput(t *testing.T) {
	plan := cliTestPlan(t, "amd64", "scalar", 2)
	for i := range plan.Builds[0].Graph.Nodes {
		if plan.Builds[0].Graph.Nodes[i].Kind == ir.KindBuild {
			plan.Builds[0].Graph.Nodes[i].Toolchain = "tampered@sha256:" + strings.Repeat("b", 64)
		}
	}
	outputs, _, err := PlanProducers(plan)
	assertFactoryErrorCode(t, err, e.CodeUnverifiedRef)
	if outputs != nil {
		t.Fatal("invalid unselected output emitted producer facts")
	}
}

// The stamps are recorded as rendered; validation's v1 rules judge them.
func TestCLIPlanProducerVersionStamps(t *testing.T) {
	for _, tc := range []struct {
		mode  string
		wants map[string]string
	}{
		{"scalar", map[string]string{"NKECTL_VERSION": "v1"}},
		{"alias", map[string]string{"NVKECTL_VERSION": "v1"}},
		{"equal-alias", map[string]string{"NKECTL_VERSION": "v1", "NVKECTL_VERSION": "v1"}},
		{"conflicting-alias", map[string]string{"NKECTL_VERSION": "v1", "NVKECTL_VERSION": "v2"}},
		{"empty-alias", map[string]string{"NKECTL_VERSION": "v1", "NVKECTL_VERSION": ""}},
		{"empty-version", map[string]string{"NKECTL_VERSION": ""}},
		{"missing-version", nil},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			_, p := cliProducer(t, cliTestPlan(t, "amd64", tc.mode, 1), "renamed-cli")
			if !maps.Equal(p.VersionStamps, tc.wants) {
				t.Fatalf("stamps %v, want %v", p.VersionStamps, tc.wants)
			}
		})
	}
}

// Facts distinguish the producers validation must refuse.
func TestCLIPlanProducerKinds(t *testing.T) {
	for _, tc := range []struct {
		mode  string
		check func(provenance.Output, provenance.Producer) bool
	}{
		{"acquired", func(_ provenance.Output, p provenance.Producer) bool {
			return p.Source == nil && p.AcquisitionDigest != "" && p.ToolchainImage == ""
		}},
		{"image", func(out provenance.Output, _ provenance.Producer) bool { return out.Format == authored.OutputOCI }},
		{"no-cli", func(_ provenance.Output, p provenance.Producer) bool { return p.Component == "containerd" }},
		{"nix", func(_ provenance.Output, p provenance.Producer) bool {
			return p.Source != nil && p.ToolchainImage == "nixos/nix@sha256:"+strings.Repeat("c", 64)
		}},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			out, p := cliProducer(t, cliTestPlan(t, "amd64", tc.mode, 1), "renamed-cli")
			if !tc.check(out, p) {
				t.Fatalf("unexpected facts: %+v %+v", out, p)
			}
		})
	}
}

func TestCLIPlanProducerCatalogVariants(t *testing.T) {
	for _, name := range []string{"nvkectl", "nvkectl-module-tags", "nvkectl-local-site", "nvkectl-native-site"} {
		t.Run(name, func(t *testing.T) {
			plan := cliTestPlan(t, "amd64", "component:"+name, 1)
			_, p := cliProducer(t, plan, "renamed-cli")
			if p.Component != name || p.Source == nil || p.Source.Commit != plan.Builds[0].CatalogSnapshot.Components[name].Commit {
				t.Fatalf("variant facts: %+v", p)
			}
		})
	}
}
