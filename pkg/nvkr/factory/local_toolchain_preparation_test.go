// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	authored "github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/execution"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
)

func localPreparationFixture(t *testing.T) (*Plan, []LocalToolchainBinding) {
	t.Helper()
	definition, environment, base := vmFactoryInputs(t, "linux/amd64", execution.CapabilityRequired)
	output := definition.Outputs[0]
	definition.Outputs = nil
	stacks := map[string]*catalog.Stack{}
	bindings := []LocalToolchainBinding{}
	for i := range 4 {
		copy, err := catalog.ApplyStack(base.Catalog)
		if err != nil {
			t.Fatal(err)
		}
		copy.Catalog.Metadata.Name = fmt.Sprintf("catalog-%d", i)
		component := copy.Catalog.Components["image"]
		component.ToolchainImages["amd64"] = "sha256:" + strings.Repeat("a", 64)
		copy.Catalog.Components["image"] = component
		copy.Catalog.Components["unselected"] = component
		stack, err := catalog.ApplyStack(copy.Catalog)
		if err != nil {
			t.Fatal(err)
		}
		selected := output
		selected.Name = fmt.Sprintf("arbitrary-output-%d", i)
		selected.Catalog = &authored.Catalog{Base: fmt.Sprintf("catalog-%d", i)}
		definition.Outputs = append(definition.Outputs, selected)
		stacks[selected.Name] = stack
		bindings = append(bindings, LocalToolchainBinding{Catalog: stack.Catalog.Metadata.Name, Arch: "amd64", From: component.ToolchainImages["amd64"], Components: []string{"image"}})
	}
	plan, err := compileWithTargetStacks(t.Context(), definition, environment, base, stacks, "test", "definition.json", "environment.json")
	if err != nil {
		t.Fatal(err)
	}
	return plan, bindings
}

func TestLocalToolchainPreparationCatalogList(t *testing.T) {
	baseline, bindings := localPreparationFixture(t)
	def := baseline.Definition.Clone()
	spec := *def.Outputs[0].Catalog
	def.Catalogs = []authored.Catalog{spec}
	def.Outputs[0].Catalog = nil
	stacks := map[string]*catalog.Stack{}
	for _, build := range baseline.Builds {
		stacks[build.Name] = &catalog.Stack{Catalog: build.CatalogSnapshot, Digest: build.CatalogDigest, Applied: build.AppliedOverlays}
	}
	first := baseline.Builds[0]
	candidates := []CatalogCandidate{{Selection: spec, CatalogSnapshot: first.CatalogSnapshot, CatalogDigest: first.CatalogDigest, AppliedOverlays: first.AppliedOverlays}}
	plan, err := compileWithTargetStacksFor(t.Context(), def, baseline.Environment, &catalog.Stack{Catalog: baseline.CatalogSnapshot, Digest: baseline.CatalogDigest}, stacks, "test", "definition.json", "environment.json", nil, candidates)
	if err != nil {
		t.Fatal(err)
	}
	preparation, err := CompileLocalToolchainPreparation(t.Context(), plan, bindings, "amd64")
	if err != nil {
		t.Fatal(err)
	}
	image := "sha256:" + strings.Repeat("b", 64)
	for _, tamper := range []bool{false, true} {
		t.Run(fmt.Sprint("candidate-tamper=", tamper), func(t *testing.T) {
			selected, _, err := preparation.substitute(t.Context(), image)
			if err != nil {
				t.Fatal(err)
			}
			selected.Definition.Catalogs[0].Base = "../relocated/catalog-0"
			selected.CatalogCandidates[0].Selection.Base = selected.Definition.Catalogs[0].Base
			selected.DefinitionDigest, err = selected.Definition.Digest()
			if err != nil {
				t.Fatal(err)
			}
			if tamper {
				selected.CatalogCandidates[0].CatalogSnapshot.Metadata.Description = "changed"
				selected.CatalogCandidates[0].CatalogDigest, err = selected.CatalogCandidates[0].CatalogSnapshot.SnapshotDigest()
				if err != nil {
					t.Fatal(err)
				}
			}
			err = preparation.Verify(t.Context(), selected, image)
			if tamper {
				assertFactoryErrorCode(t, err, e.CodeVerifyFailed)
			} else if err != nil {
				t.Fatal(err)
			}
		})
	}
	t.Run("unused candidate membership", func(t *testing.T) {
		selected, _, err := preparation.substitute(t.Context(), image)
		if err != nil {
			t.Fatal(err)
		}
		unused, err := catalog.ApplyStack(selected.CatalogCandidates[0].CatalogSnapshot)
		if err != nil {
			t.Fatal(err)
		}
		delete(unused.Catalog.Components, "image")
		unused, err = catalog.ApplyStack(unused.Catalog)
		if err != nil {
			t.Fatal(err)
		}
		spec := authored.Catalog{Base: "unused"}
		selected.Definition.Catalogs = append(selected.Definition.Catalogs, spec)
		selected.CatalogCandidates = append(selected.CatalogCandidates, CatalogCandidate{Selection: spec, CatalogSnapshot: unused.Catalog, CatalogDigest: unused.Digest})
		selected.DefinitionDigest, err = selected.Definition.Digest()
		if err != nil {
			t.Fatal(err)
		}
		if err := selected.Validate(); err != nil {
			t.Fatalf("membership fixture must otherwise validate: %v", err)
		}
		err = preparation.Verify(t.Context(), selected, image)
		assertFactoryErrorCode(t, err, e.CodeVerifyFailed)
		if !strings.Contains(err.Error(), "candidate membership") {
			t.Fatalf("wrong verification boundary: %v", err)
		}
	})

}

func TestLocalToolchainPreparationCompleteCompiledSelections(t *testing.T) {
	for _, sameImage := range []bool{false, true} {
		t.Run(fmt.Sprint("already-measured=", sameImage), func(t *testing.T) {
			plan, bindings := localPreparationFixture(t)
			preparation, err := CompileLocalToolchainPreparation(t.Context(), plan, bindings, "amd64")
			if err != nil {
				t.Fatal(err)
			}
			image := "sha256:" + strings.Repeat("b", 64)
			if sameImage {
				image = bindings[0].From
			}
			scopes, err := preparation.Scopes(t.Context(), image)
			if err != nil {
				t.Fatal(err)
			}
			if sameImage && len(scopes) != 0 || !sameImage && len(scopes) != 4 {
				t.Fatalf("scopes=%d", len(scopes))
			}
			for _, scope := range scopes {
				if len(scope.Outputs) != 1 || len(scope.Overlay.ToolchainSubstitutions) != 1 || !slices.Equal(scope.Overlay.ToolchainSubstitutions[0].Components, []string{"image"}) {
					t.Fatalf("overbroad scope: %+v", scope)
				}
			}
			// Apply the emitted overlays independently, then use the ordinary compiler.
			stacks := map[string]*catalog.Stack{}
			for _, build := range plan.Builds {
				var overlays []catalog.Overlay
				for _, scope := range scopes {
					if slices.Contains(scope.Outputs, build.Name) {
						overlays = append(overlays, scope.Overlay)
					}
				}
				stack, err := catalog.ApplyStack(build.CatalogSnapshot, overlays...)
				if err != nil {
					t.Fatal(err)
				}
				if stack.Catalog.Components["unselected"].ToolchainImages["amd64"] != bindings[0].From {
					t.Fatal("equal image authorized an unselected component")
				}
				stacks[build.Name] = stack
			}
			selected, err := compileWithTargetStacks(t.Context(), plan.Definition, plan.Environment, &catalog.Stack{Catalog: plan.CatalogSnapshot, Digest: plan.CatalogDigest}, stacks, "test", "selected.json", "environment.json")
			if err != nil {
				t.Fatal(err)
			}
			for _, build := range selected.Builds {
				for _, node := range build.Graph.Nodes {
					if node.Kind == ir.KindBuild && node.Toolchain != image {
						t.Fatalf("fourth/multiple disk consumer omitted: %s/%s", build.Name, node.ID)
					}
				}
			}
			if err := preparation.Verify(t.Context(), selected, image); err != nil {
				t.Fatal(err)
			}
			if !sameImage {
				assertFactoryErrorCode(t, preparation.Verify(t.Context(), plan, image), e.CodeVerifyFailed)
			}
		})
	}
}

func TestLocalToolchainPreparationFailsClosed(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*Plan, *[]LocalToolchainBinding)
		code   e.Code
	}{
		{"uncovered fourth catalog", func(_ *Plan, b *[]LocalToolchainBinding) { *b = (*b)[:3] }, e.CodeEngineCapability},
		{"missing exact catalog", func(_ *Plan, b *[]LocalToolchainBinding) { (*b)[3].Catalog = "another" }, e.CodeEngineCapability},
		{"wrong predecessor", func(_ *Plan, b *[]LocalToolchainBinding) { (*b)[3].From = "sha256:" + strings.Repeat("c", 64) }, e.CodeUnverifiedRef},
		{"wrong component despite equal image", func(_ *Plan, b *[]LocalToolchainBinding) { (*b)[3].Components = []string{"unselected"} }, e.CodeEngineCapability},
		{"ambiguous binding", func(_ *Plan, b *[]LocalToolchainBinding) { *b = append(*b, (*b)[0]) }, e.CodeInvalidCatalog},
		{"unclassified bootstrap image", func(p *Plan, _ *[]LocalToolchainBinding) {
			p.Environment.ToolchainAccess = nil
			digest, err := p.Environment.Digest()
			if err != nil {
				t.Fatal(err)
			}
			p.EnvironmentDigest = digest
		}, e.CodeEngineCapability},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan, bindings := localPreparationFixture(t)
			tc.mutate(plan, &bindings)
			prepared, err := CompileLocalToolchainPreparation(t.Context(), plan, bindings, "amd64")
			assertFactoryErrorCode(t, err, tc.code)
			if prepared != nil {
				t.Fatal("failed admission returned a preparation")
			}
		})
	}
}

func TestLocalToolchainPreparationRejectsImageIDs(t *testing.T) {
	plan, bindings := localPreparationFixture(t)
	preparation, err := CompileLocalToolchainPreparation(t.Context(), plan, bindings, "amd64")
	if err != nil {
		t.Fatal(err)
	}
	for _, image := range []string{"", "local:tag", "registry.example/tool@sha256:" + strings.Repeat("a", 64), "sha256:" + strings.Repeat("A", 64)} {
		t.Run(image, func(t *testing.T) {
			_, err := preparation.Scopes(t.Context(), image)
			assertFactoryErrorCode(t, err, e.CodeVerifyFailed)
		})
	}
}

func TestLocalToolchainPreparationMultiplePinsInOneCatalog(t *testing.T) {
	definition, environment, base := vmFactoryInputs(t, "linux/amd64", execution.CapabilityRequired)
	base.Catalog.Metadata.Name = "shared"
	component := base.Catalog.Components["image"]
	first := component.ToolchainImages["amd64"]
	component.ToolchainImages = map[string]string{"amd64": "sha256:" + strings.Repeat("d", 64), "arm64": component.ToolchainImages["arm64"]}
	base.Catalog.Components["second"] = component
	other := definition.Outputs[0]
	other.Name = "renamed-second-disk"
	other.Components = []string{"second"}
	definition.Outputs = append(definition.Outputs, other)
	stack, err := catalog.ApplyStack(base.Catalog)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := Compile(t.Context(), definition, environment, stack, "test")
	if err != nil {
		t.Fatal(err)
	}
	bindings := []LocalToolchainBinding{
		{Catalog: "shared", Arch: "amd64", From: first, Components: []string{"image"}},
		{Catalog: "shared", Arch: "amd64", From: component.ToolchainImages["amd64"], Components: []string{"second"}},
	}
	prepared, err := CompileLocalToolchainPreparation(t.Context(), plan, bindings, "amd64")
	if err != nil {
		t.Fatal(err)
	}
	image := "sha256:" + strings.Repeat("e", 64)
	scopes, err := prepared.Scopes(t.Context(), image)
	if err != nil {
		t.Fatal(err)
	}
	if len(scopes) != 1 || len(scopes[0].Outputs) != 2 || len(scopes[0].Overlay.ToolchainSubstitutions) != 2 {
		t.Fatalf("different predecessors collapsed: %+v", scopes)
	}
	applied, err := catalog.ApplyStack(stack.Catalog, scopes[0].Overlay)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"image", "second"} {
		if applied.Catalog.Components[name].ToolchainImages["amd64"] != image {
			t.Fatal("component omitted", name)
		}
	}
	// Returned descriptions cannot mutate the retained binding.
	scopes[0].Overlay.ToolchainSubstitutions[0].Components[0] = "forged"
	scopes, err = prepared.Scopes(t.Context(), image)
	if err != nil || scopes[0].Overlay.ToolchainSubstitutions[0].Components[0] == "forged" {
		t.Fatal("mutable description changed preparation", err)
	}
}

func TestLoadLocalToolchainBindingsRejectsAmbiguity(t *testing.T) {
	for _, tc := range []struct{ name, raw string }{
		{"duplicate catalog", `[{"catalog":"one","catalog":"two"}]`},
		{"folded duplicate", `[{"catalog":"one","Catalog":"two"}]`},
		{"unknown field", `[{"wildcard":true}]`},
		{"trailing value", `[] []`},
		{"malformed", `[`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "bindings.json")
			if err := os.WriteFile(path, []byte(tc.raw), 0600); err != nil {
				t.Fatal(err)
			}
			_, err := LoadLocalToolchainBindings(t.Context(), path)
			assertFactoryErrorCode(t, err, e.CodeInvalidCatalog)
		})
	}
}

func TestLocalToolchainPreparationInternalToolCatalogListAdmission(t *testing.T) {
	_, baseline := internalToolPlanFixture(t)
	def := baseline.Definition.Clone()
	def.Catalogs = []authored.Catalog{def.Catalog}
	stack := &catalog.Stack{Catalog: baseline.CatalogSnapshot, Digest: baseline.CatalogDigest}
	candidates := []CatalogCandidate{{Selection: def.Catalog, CatalogSnapshot: stack.Catalog, CatalogDigest: stack.Digest}}
	stacks := map[string]*catalog.Stack{}
	for _, build := range baseline.Builds {
		stacks[build.Name] = stack
	}
	for _, publication := range []bool{true, false} {
		t.Run(fmt.Sprint("publication=", publication), func(t *testing.T) {
			env := baseline.Environment.Clone()
			if !publication {
				env.Publication, env.Signing = nil, nil
			}
			plan, err := compileWithTargetStacksFor(t.Context(), def, env, stack, stacks, "test", "definition.json", "environment.json", nil, candidates)
			if err != nil {
				t.Fatal(err)
			}
			_, err = CompileLocalToolchainPreparation(t.Context(), plan, nil, "amd64")
			if publication {
				assertFactoryErrorCode(t, err, e.CodeEngineCapability)
			} else if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestLocalToolchainPreparationReplacesRuntimeSelection(t *testing.T) {
	for _, arch := range []string{"amd64", "arm64"} {
		t.Run(arch, func(t *testing.T) {
			_, baseline := internalRuntimePlanFixture(t, "linux/"+arch)
			env := baseline.Environment.Clone()
			env.Publication, env.Signing = nil, nil
			stack := &catalog.Stack{Catalog: baseline.CatalogSnapshot, Digest: baseline.CatalogDigest}
			plan, err := Compile(t.Context(), baseline.Definition, env, stack, "test")
			if err != nil {
				t.Fatal(err)
			}
			if runtime.GOOS != "linux" || runtime.GOARCH != arch {
				assertFactoryErrorCode(t, admitLocalInternalTools(plan), e.CodeEngineCapability)
			}
			producer := ir.ProducedToolchain{BuildDigest: plan.InternalTools[0].BuildDigest, Component: plan.InternalTools[0].Component}
			bindings := []LocalToolchainBinding{{Catalog: stack.Catalog.Metadata.Name, Arch: arch, FromRun: true, RuntimeProducers: []ir.ProducedToolchain{producer}, Components: []string{"image"}}}
			t.Run("different valid runtime producer", func(t *testing.T) {
				changedCatalog := *stack.Catalog
				changedCatalog.Components = make(map[string]catalog.Component, len(stack.Catalog.Components))
				for name, component := range stack.Catalog.Components {
					changedCatalog.Components[name] = component
				}
				changed := changedCatalog.Components[producer.Component]
				changed.BuildCommand = []string{"buildctl-daemonless.sh", "build", "--opt", "build-arg:COMPATIBILITY=changed"}
				changedCatalog.Components[producer.Component] = changed
				changedStack, err := catalog.ApplyStack(&changedCatalog)
				if err != nil {
					t.Fatal(err)
				}
				foreign, err := Compile(t.Context(), plan.Definition, env, changedStack, "test")
				if err != nil {
					t.Fatal(err)
				}
				if foreign.InternalTools[0].BuildDigest == producer.BuildDigest {
					t.Fatal("fixture did not change runtime producer")
				}
				_, err = CompileLocalToolchainPreparation(t.Context(), foreign, bindings, arch)
				assertFactoryErrorCode(t, err, e.CodeUnverifiedRef)
			})
			for _, wrong := range []struct {
				name      string
				producers []ir.ProducedToolchain
				code      e.Code
			}{
				{"missing producer", nil, e.CodeInvalidCatalog},
				{"foreign valid Build", []ir.ProducedToolchain{{BuildDigest: "sha256:" + strings.Repeat("f", 64), Component: producer.Component}}, e.CodeUnverifiedRef},
				{"foreign component", []ir.ProducedToolchain{{BuildDigest: producer.BuildDigest, Component: "foreign"}}, e.CodeUnverifiedRef},
			} {
				t.Run(wrong.name, func(t *testing.T) {
					rules := slices.Clone(bindings)
					rules[0].RuntimeProducers = wrong.producers
					_, err := CompileLocalToolchainPreparation(t.Context(), plan, rules, arch)
					assertFactoryErrorCode(t, err, wrong.code)
				})
			}
			preparation, err := CompileLocalToolchainPreparation(t.Context(), plan, bindings, arch)
			if err != nil {
				t.Fatal(err)
			}
			image := "sha256:" + strings.Repeat("e", 64)
			selected, scopes, err := preparation.substitute(t.Context(), image)
			if err != nil {
				t.Fatal(err)
			}
			t.Run("unrelated static consumer", func(t *testing.T) {
				_, err := CompileLocalToolchainPreparation(t.Context(), selected, bindings, arch)
				assertFactoryErrorCode(t, err, e.CodeUnverifiedRef)
			})
			if len(selected.InternalTools) != 0 || len(selected.Definition.Outputs[0].RuntimeTools) != 0 || len(scopes) != 1 {
				t.Fatal("local replacement retained an unused in-Run producer or lost its exact scope")
			}
			if len(plan.InternalTools) != 1 || !plan.Builds[0].CatalogSnapshot.Components["image"].ToolchainFromRun {
				t.Fatal("preparation mutated the original Plan")
			}
			if err := preparation.Verify(t.Context(), selected, image); err != nil {
				t.Fatal(err)
			}
			// The CLI verifies a serialized Plan, where omitempty removes the
			// emptied runtime maps and internal-tool membership slice.
			raw, err := json.Marshal(selected)
			if err != nil {
				t.Fatal(err)
			}
			var restored Plan
			if err := json.Unmarshal(raw, &restored); err != nil {
				t.Fatal(err)
			}
			if err := preparation.Verify(t.Context(), &restored, image); err != nil {
				t.Fatal(err)
			}
			restored.Definition.Metadata.Description += " changed contract"
			restored.DefinitionDigest, err = restored.Definition.Digest()
			if err != nil {
				t.Fatal(err)
			}
			if err := restored.Validate(); err != nil {
				t.Fatalf("changed contract must otherwise validate: %v", err)
			}
			assertFactoryErrorCode(t, preparation.Verify(t.Context(), &restored, image), e.CodeVerifyFailed)
			scopes[0].Overlay.Components["image"].Component.ToolchainImage = "sha256:" + strings.Repeat("f", 64)
			if err := preparation.Verify(t.Context(), selected, image); err != nil {
				t.Fatalf("returned scope mutated retained preparation: %v", err)
			}
		})
	}
}

func TestLocalToolchainPreparedNativePackerException(t *testing.T) {
	if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" {
		t.Skip("native Mac Packer compatibility")
	}
	layout, digest := nativePackerBundleFixture(t, "packer-toolchain", runtime.GOOS, runtime.GOARCH)
	plan := &Plan{Environment: authored.Environment{Runtime: authored.Runtime{NativeToolchains: map[string]authored.NativeToolchain{digest: {Layout: layout, Bundle: "packer-tools"}}}}}
	for _, scenario := range []string{"exact", "arbitrary static", "wrong host", "missing bundle"} {
		t.Run(scenario, func(t *testing.T) {
			component := catalog.Component{FromSource: true, BuilderType: catalog.BuilderVMImage, ToolchainImage: digest, ToolchainImages: map[string]string{"arm64": digest}, Packer: &catalog.PackerConfig{},
				BuildRequirements: &execution.Requirements{AllowedHostPlatforms: []execution.HostPlatform{execution.HostPlatformDarwinARM64}, Capabilities: []execution.CapabilityRequirement{{Name: execution.CapabilityHVF, Policy: execution.CapabilityForbidden}}}}
			switch scenario {
			case "arbitrary static":
				component.ToolchainImage = "sha256:" + strings.Repeat("f", 64)
			case "wrong host":
				component.BuildRequirements.AllowedHostPlatforms = []execution.HostPlatform{execution.HostPlatform("linux/arm64")}
			case "missing bundle":
				copy := *plan
				copy.Environment = plan.Environment.Clone()
				copy.Environment.Runtime.NativeToolchains[digest] = authored.NativeToolchain{Layout: layout, Bundle: "foreign"}
				err := admitPreparedNativePacker(t.Context(), &copy, component, "arm64")
				assertFactoryErrorCode(t, err, e.CodeUnverifiedRef)
				return
			}
			err := admitPreparedNativePacker(t.Context(), plan, component, "arm64")
			if scenario == "exact" {
				if err != nil {
					t.Fatal(err)
				}
			} else {
				assertFactoryErrorCode(t, err, e.CodeUnverifiedRef)
			}
		})
	}
}
