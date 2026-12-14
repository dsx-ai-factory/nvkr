// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	authored "github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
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
			environment.RunsOn, environment.UtilityPlatform = "ubuntu-24.04-arm", "linux/arm64"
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

func writeCLIPlan(t *testing.T, plan *Plan) string {
	t.Helper()
	raw, err := canonical.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "plan.json")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestCLIArtifactTestToolchains(t *testing.T) {
	for _, arch := range []string{"amd64", "arm64"} {
		for _, mode := range []string{"scalar", "map", "precedence", "fallback", "relocated", "local-image"} {
			t.Run(arch+"/"+mode, func(t *testing.T) {
				plan := cliTestPlan(t, arch, mode, 1)
				inputs, err := LoadCLIArtifactTestInputs(t.Context(), writeCLIPlan(t, plan), "")
				if err != nil {
					t.Fatal(err)
				}
				want := "source.example/cli@sha256:" + strings.Repeat("a", 64)
				if mode == "relocated" {
					want = "mirror.example/tools/cli@sha256:" + strings.Repeat("a", 64)
				}
				if mode == "local-image" {
					want = "sha256:" + strings.Repeat("a", 64)
				}
				if inputs.ToolchainImage != want || inputs.Platform != "linux/"+arch || inputs.Output != "renamed-cli" || inputs.ExpectedVersion != "v1" {
					t.Fatalf("unexpected inputs: %+v", inputs)
				}
			})
		}
	}
}

func TestCLIArtifactTestSelection(t *testing.T) {
	path := writeCLIPlan(t, cliTestPlan(t, "amd64", "scalar", 2))
	for _, output := range []string{"", "missing"} {
		inputs, err := LoadCLIArtifactTestInputs(t.Context(), path, output)
		assertFactoryErrorCode(t, err, e.CodeUsage)
		if inputs != nil {
			t.Fatal("ambiguous or missing target returned inputs")
		}
		if output == "" {
			for _, hint := range []string{"multiple CLI build targets", "other-cli", "renamed-cli"} {
				if !strings.Contains(err.Error(), hint) {
					t.Fatalf("ambiguity error omits available target or reason %q: %v", hint, err)
				}
			}
		}
	}
	for _, output := range []string{"other-cli", "renamed-cli"} {
		inputs, err := LoadCLIArtifactTestInputs(t.Context(), path, output)
		if err != nil || inputs.Output != output {
			t.Fatalf("explicit selection %q: %+v, %v", output, inputs, err)
		}
	}
}

func TestCLIArtifactTestMixedPlatformSelection(t *testing.T) {
	path := writeCLIPlan(t, cliTestPlan(t, "arm64", "mixed-platforms", 2))
	for _, test := range []struct {
		name   string
		output string
		code   e.Code
		hints  []string
	}{
		{"ambiguous", "", e.CodeUsage, []string{"multiple CLI build targets", "matching Plan targets", "other-cli", "renamed-cli", "support is checked after selection"}},
		{"supported Linux target", "renamed-cli", "", nil},
		{"unsupported Darwin target", "other-cli", e.CodeEngineCapability, []string{"CLI artifact tests require Linux AMD64 or ARM64"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			inputs, err := LoadCLIArtifactTestInputs(t.Context(), path, test.output)
			if test.code == "" {
				if err != nil || inputs == nil || inputs.Output != test.output || inputs.Platform != "linux/arm64" {
					t.Fatalf("Linux selection: %+v, %v", inputs, err)
				}
				return
			}
			assertFactoryErrorCode(t, err, test.code)
			if inputs != nil {
				t.Fatal("refused selection returned inputs")
			}
			for _, hint := range test.hints {
				if !strings.Contains(err.Error(), hint) {
					t.Fatalf("selection error omits %q: %v", hint, err)
				}
			}
		})
	}
}

func TestCLIArtifactTestRejectsChangedTransport(t *testing.T) {
	plan := cliTestPlan(t, "amd64", "relocated", 1)
	for i := range plan.Builds[0].Graph.Nodes {
		node := &plan.Builds[0].Graph.Nodes[i]
		if node.Kind == ir.KindBuild {
			node.Toolchain = "unauthorized.example/cli@sha256:" + strings.Repeat("a", 64)
		}
	}
	inputs, err := LoadCLIArtifactTestInputs(t.Context(), writeCLIPlan(t, plan), "")
	assertFactoryErrorCode(t, err, e.CodePipelineDrift)
	if inputs != nil {
		t.Fatal("changed transport emitted diagnostic inputs")
	}
}

func TestCLIArtifactTestRequiresVersion(t *testing.T) {
	for _, mode := range []string{"missing-version", "empty-version"} {
		t.Run(mode, func(t *testing.T) {
			plan := cliTestPlan(t, "amd64", mode, 1)
			inputs, err := LoadCLIArtifactTestInputs(t.Context(), writeCLIPlan(t, plan), "")
			assertFactoryErrorCode(t, err, e.CodeInvalidCatalog)
			if inputs != nil {
				t.Fatal("missing expected version emitted inputs")
			}
		})
	}
}

func TestCLIArtifactTestUnsupportedProducers(t *testing.T) {
	for _, mode := range []string{"nix", "acquired", "image", "no-cli"} {
		t.Run(mode, func(t *testing.T) {
			plan := cliTestPlan(t, "amd64", mode, 1)
			inputs, err := LoadCLIArtifactTestInputs(t.Context(), writeCLIPlan(t, plan), "")
			code := e.CodeEngineCapability
			if mode == "no-cli" {
				code = e.CodeUsage
			}
			assertFactoryErrorCode(t, err, code)
			if inputs != nil {
				t.Fatal("unsupported producer emitted inputs")
			}
		})
	}
}

func TestCLIArtifactTestVersionAliasAdmission(t *testing.T) {
	for _, tc := range []struct {
		name, mode string
		code       e.Code
	}{
		{"legacy version", "scalar", ""},
		{"current version", "alias", ""},
		{"equal versions", "equal-alias", ""},
		{"conflicting versions", "conflicting-alias", e.CodeInvalidCatalog},
		{"empty current version", "empty-alias", e.CodeInvalidCatalog},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan := cliTestPlan(t, "amd64", tc.mode, 1)
			inputs, err := LoadCLIArtifactTestInputs(t.Context(), writeCLIPlan(t, plan), "")
			if tc.code != "" {
				assertFactoryErrorCode(t, err, tc.code)
				if inputs != nil {
					t.Fatal("invalid version stamps emitted diagnostic inputs")
				}
				return
			}
			if err != nil || inputs.ExpectedVersion != "v1" {
				t.Fatalf("admitted version stamps: %+v, %v", inputs, err)
			}
		})
	}
}

func TestCLIArtifactTestValidatesUnselectedOutput(t *testing.T) {
	plan := cliTestPlan(t, "amd64", "scalar", 2)
	for i := range plan.Builds[0].Graph.Nodes {
		if plan.Builds[0].Graph.Nodes[i].Kind == ir.KindBuild {
			plan.Builds[0].Graph.Nodes[i].Toolchain = "tampered@sha256:" + strings.Repeat("b", 64)
		}
	}
	inputs, err := LoadCLIArtifactTestInputs(t.Context(), writeCLIPlan(t, plan), "renamed-cli")
	assertFactoryErrorCode(t, err, e.CodeUnverifiedRef)
	if inputs != nil {
		t.Fatal("invalid unselected output emitted inputs")
	}
}

func TestCLIArtifactTestCatalogVariants(t *testing.T) {
	for _, name := range []string{"nvkectl", "nvkectl-module-tags", "nvkectl-local-site", "nvkectl-native-site", "nvkectl-unknown"} {
		t.Run(name, func(t *testing.T) {
			plan := cliTestPlan(t, "amd64", "component:"+name, 1)
			inputs, err := LoadCLIArtifactTestInputs(t.Context(), writeCLIPlan(t, plan), "renamed-cli")
			if name == "nvkectl-unknown" {
				assertFactoryErrorCode(t, err, e.CodeUsage)
				if inputs != nil {
					t.Fatal("unknown recipe emitted diagnostic inputs")
				}
				return
			}
			if err != nil || inputs.Output != "renamed-cli" || inputs.ExpectedVersion != "v1" || inputs.Commit != plan.Builds[0].CatalogSnapshot.Components[name].Commit {
				t.Fatalf("variant diagnostic inputs: %+v, %v", inputs, err)
			}
		})
	}
}

func TestSelectCLIArtifactTestInputsFromHeldPlan(t *testing.T) {
	plan := cliTestPlan(t, "arm64", "scalar", 2)
	want, err := LoadCLIArtifactTestInputs(t.Context(), writeCLIPlan(t, plan), "renamed-cli")
	if err != nil {
		t.Fatal(err)
	}
	got, err := SelectCLIArtifactTestInputs(plan, "renamed-cli", ArtifactTestComponent)
	if err != nil || *got != *want {
		t.Fatalf("held-Plan selection differs: %+v, %v", got, err)
	}
	// A caller binding a named output never falls back to the sole CLI output.
	for _, tc := range []struct {
		name   string
		plan   *Plan
		output string
	}{
		{"nil-plan", nil, "renamed-cli"},
		{"implicit-output", plan, ""},
		{"unknown-output", plan, "missing"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inputs, err := SelectCLIArtifactTestInputs(tc.plan, tc.output, ArtifactTestComponent)
			assertFactoryErrorCode(t, err, e.CodeUsage)
			if inputs != nil {
				t.Fatal("refusal returned inputs")
			}
		})
	}
}

// Selection admits CLI recipe variants, but a caller binding one component
// never receives a variant's inputs.
func TestSelectCLIArtifactTestInputsRequiresComponent(t *testing.T) {
	plan := cliTestPlan(t, "amd64", "component:nvkectl-local-site", 1)
	if _, err := SelectCLIArtifactTestInputs(plan, "renamed-cli", "nvkectl-local-site"); err != nil {
		t.Fatal(err)
	}
	inputs, err := SelectCLIArtifactTestInputs(plan, "renamed-cli", ArtifactTestComponent)
	assertFactoryErrorCode(t, err, e.CodeEngineCapability)
	if inputs != nil {
		t.Fatal("variant returned inputs")
	}
	inputs, err = SelectCLIArtifactTestInputs(plan, "renamed-cli", "")
	assertFactoryErrorCode(t, err, e.CodeUsage)
	if inputs != nil {
		t.Fatal("implicit component returned inputs")
	}
}
