// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"bytes"
	"context"
	"encoding/json"
	"reflect"
	"runtime"
	"slices"
	"strings"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/execution"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/heldfile"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
)

// LocalToolchainBinding declares compatibility, not image availability. Catalog
// is an explicit catalog metadata selector; compilation binds each match to its
// complete validated snapshot and exact predecessor pin. Equal image strings
// or catalog names alone never authorize another component.
type LocalToolchainBinding struct {
	Catalog string `json:"catalog"`
	Arch    string `json:"arch"`
	From    string `json:"from,omitempty"`
	FromRun bool   `json:"fromRun,omitempty"`
	// RuntimeProducers binds compatibility to exact logical producers, separately
	// from the measured replacement image that Scopes selects later.
	RuntimeProducers []ir.ProducedToolchain `json:"runtimeProducers,omitempty"`
	Components       []string               `json:"components"`
}

// LocalToolchainScope is one catalog overlay and its exact selected outputs.
type LocalToolchainScope struct {
	Outputs []string        `json:"outputs"`
	Overlay catalog.Overlay `json:"overlay"`
}

// LocalToolchainPreparation retains admitted input bytes privately. It describes
// local diagnostic substitutions; it is neither a runtime nor release receipt.
type LocalToolchainPreparation struct {
	baseline      *Plan
	groups        []LocalToolchainScope
	exportCatalog *catalog.Catalog
}

// LoadLocalToolchainBindings strictly reads a bounded compatibility declaration.
func LoadLocalToolchainBindings(ctx context.Context, path string) ([]LocalToolchainBinding, error) {
	if ctx == nil {
		return nil, e.New(e.CodeUsage, "local toolchain bindings require a context")
	}
	held, err := heldfile.OpenContext(ctx, path, heldfile.Options{Label: "local-toolchain-bindings", MaxBytes: 1 << 20})
	if err != nil {
		return nil, e.Wrap(e.CodeInvalidCatalog, err, "open local toolchain bindings")
	}
	raw, err := held.ReadAllContext(ctx, 1<<20)
	closeErr := held.Close()
	if err != nil {
		return nil, e.Wrap(e.CodeInvalidCatalog, err, "read local toolchain bindings")
	}
	if closeErr != nil {
		return nil, e.Wrap(e.CodeInvalidCatalog, closeErr, "close local toolchain bindings")
	}
	if err := canonical.ValidateFoldedJSONDocument(raw); err != nil {
		return nil, e.Wrap(e.CodeInvalidCatalog, err, "invalid local toolchain binding document")
	}
	var bindings []LocalToolchainBinding
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&bindings); err != nil {
		return nil, e.New(e.CodeInvalidCatalog, "invalid local toolchain bindings")
	}
	return bindings, nil
}

// CompileLocalToolchainPreparation checks complete image coverage before callers
// build a replacement. A speculative in-memory recompile uses an inert local ID;
// the ordinary ImageUses owner admits all remaining consumers and access routes.
func CompileLocalToolchainPreparation(ctx context.Context, plan *Plan, bindings []LocalToolchainBinding, arch string) (*LocalToolchainPreparation, error) {
	if ctx == nil || plan == nil || (arch != "amd64" && arch != "arm64") {
		return nil, e.New(e.CodeUsage, "local toolchain preparation requires a Plan, context and native architecture")
	}
	if err := plan.Validate(); err != nil {
		return nil, err
	}
	if plan.Composition != nil || plan.Environment.Publication != nil || plan.Environment.Signing != nil {
		return nil, e.New(e.CodeEngineCapability, "local toolchain preparation requires a plain unsigned diagnostic Definition")
	}
	raw, err := canonical.Marshal(plan)
	if err != nil {
		return nil, err
	}
	var baseline Plan
	if err := json.Unmarshal(raw, &baseline); err != nil {
		return nil, e.Wrap(e.CodeInternal, err, "retain preparation Plan")
	}
	p := &LocalToolchainPreparation{baseline: &baseline, exportCatalog: plan.exportCatalog}
	if len(plan.Definition.Exports) != 0 && p.exportCatalog == nil {
		// A disk Plan has no private lock state. Load the selected root lock.
		var selected *catalog.Stack
		if plan.RuntimeInputs != nil {
			state := newInputState()
			for _, file := range plan.RuntimeInputs.Files {
				state.files[file.Path] = slices.Clone(file.Data)
			}
			for _, directory := range plan.RuntimeInputs.Directories {
				state.directories[directory.Path] = slices.Clone(directory.Entries)
			}
			for _, tree := range plan.RuntimeInputs.Trees {
				state.trees[tree.Path] = tree
			}
			selected, err = state.loadStack(ctx, plan.DefinitionPath, plan.Definition.Catalog)
		} else {
			selected, err = loadFactoryCatalogStack(ctx, plan.DefinitionPath, plan.Definition.Catalog)
		}
		if err != nil {
			return nil, err
		}
		p.exportCatalog = selected.Catalog
	}
	for _, node := range baseline.Graph.Nodes {
		use, err := baseline.executionForProducer(node)
		if err != nil {
			return nil, err
		}
		if use.Container == localPreparationProbe {
			return nil, e.New(e.CodeEngineCapability, "local preparation cannot use its reserved probe ID as an input")
		}
	}
	rules := map[string]LocalToolchainBinding{}
	for _, binding := range bindings {
		if binding.Catalog == "" || strings.TrimSpace(binding.Catalog) != binding.Catalog || (binding.Arch != "amd64" && binding.Arch != "arm64") || len(binding.Components) == 0 || !slices.IsSorted(binding.Components) {
			return nil, e.New(e.CodeInvalidCatalog, "local toolchain binding requires catalog, architecture and sorted explicit components")
		}
		if binding.FromRun == (binding.From != "") {
			return nil, e.New(e.CodeInvalidCatalog, "local binding requires exactly one static predecessor or in-Run producer")
		}
		if binding.FromRun != (len(binding.RuntimeProducers) != 0) {
			return nil, e.New(e.CodeInvalidCatalog, "in-Run local binding requires explicit compatible runtime Build identities")
		}
		for i, producer := range binding.RuntimeProducers {
			if !canonical.IsDigest(producer.BuildDigest) || producer.Component == "" || slices.Contains(binding.RuntimeProducers[:i], producer) {
				return nil, e.New(e.CodeInvalidCatalog, "local binding has an invalid or repeated runtime producer")
			}
		}
		predecessor := binding.From
		if binding.FromRun {
			// Reuse the overlay owner's component-list validation without a
			// no-op substitution. This placeholder never selects runtime bytes.
			predecessor = "sha256:" + strings.Repeat("1", 64)
		}
		probe := catalog.Overlay{APIVersion: catalog.OverlayAPIVersion, Kind: catalog.OverlayKind, Name: "local-binding", RequiresCatalogDigest: localPreparationProbe, ToolchainSubstitutions: []catalog.ToolchainSubstitution{{Arch: binding.Arch, From: predecessor, To: localPreparationProbe, Components: binding.Components}}}
		if err := probe.Validate(); err != nil {
			return nil, err
		}
		for _, component := range binding.Components {
			key := binding.Catalog + "\x00" + binding.Arch + "\x00" + component
			if _, exists := rules[key]; exists {
				return nil, e.New(e.CodeInvalidCatalog, "ambiguous local toolchain binding for %s/%s", binding.Catalog, component)
			}
			rules[key] = binding
		}
	}
	groups := map[string]*LocalToolchainScope{}
	for _, build := range baseline.Builds {
		for _, name := range build.Components {
			rule, ok := rules[build.CatalogSnapshot.Metadata.Name+"\x00"+arch+"\x00"+name]
			if !ok {
				continue
			}
			component := build.CatalogSnapshot.Components[name]
			// A native-Packer overlay may already have replaced this one consumer.
			if rule.FromRun && !component.ToolchainFromRun {
				if err := admitPreparedNativePacker(ctx, &baseline, component, arch); err != nil {
					return nil, err
				}
				continue
			}
			if rule.FromRun {
				matched := false
				for _, node := range build.Graph.Nodes {
					if node.Component == name && node.Kind == ir.KindBuild && node.ProducedToolchain != nil {
						matched = slices.Contains(rule.RuntimeProducers, *node.ProducedToolchain)
					}
				}
				if !matched {
					return nil, e.New(e.CodeUnverifiedRef, "local toolchain runtime predecessor differs for %s/%s", build.Name, name)
				}
			}
			if !component.FromSource || (!rule.FromRun && component.ToolchainImages[arch] != rule.From) {
				return nil, e.New(e.CodeUnverifiedRef, "local toolchain predecessor differs for %s/%s: expected %q, observed %q", build.Name, name, rule.From, component.ToolchainImages[arch])
			}
			group := groups[build.CatalogDigest]
			if group == nil {
				group = &LocalToolchainScope{Overlay: catalog.Overlay{APIVersion: catalog.OverlayAPIVersion, Kind: catalog.OverlayKind, Name: "local-toolchain-" + arch, RequiresCatalogDigest: build.CatalogDigest}}
				groups[build.CatalogDigest] = group
			}
			if !slices.Contains(group.Outputs, build.Name) {
				group.Outputs = append(group.Outputs, build.Name)
			}
			if rule.FromRun {
				component.ToolchainFromRun, component.ToolchainImages, component.ToolchainImage = false, nil, localPreparationProbe
				if component.BuilderType == catalog.BuilderVMImage {
					host := execution.HostPlatform("linux/" + arch)
					if component.BuildRequirements == nil || !slices.Contains(component.BuildRequirements.AllowedHostPlatforms, host) {
						return nil, e.New(e.CodeEngineCapability, "local runtime replacement requires an admitted native host for %s", name)
					}
					component.BuildRequirements = execution.Clone(component.BuildRequirements)
					component.BuildRequirements.AllowedHostPlatforms = []execution.HostPlatform{host}
					component.ToolchainImages = map[string]string{arch: localPreparationProbe}
				}
				if group.Overlay.Components == nil {
					group.Overlay.Components = make(map[string]catalog.ComponentReplacement)
				}
				group.Overlay.Components[name] = catalog.ComponentReplacement{Component: &component}
				continue
			}
			index := slices.IndexFunc(group.Overlay.ToolchainSubstitutions, func(s catalog.ToolchainSubstitution) bool { return s.From == rule.From })
			if index < 0 {
				group.Overlay.ToolchainSubstitutions = append(group.Overlay.ToolchainSubstitutions, catalog.ToolchainSubstitution{Arch: arch, From: rule.From})
				index = len(group.Overlay.ToolchainSubstitutions) - 1
			}
			substitution := &group.Overlay.ToolchainSubstitutions[index]
			if !slices.Contains(substitution.Components, name) {
				substitution.Components = append(substitution.Components, name)
			}
		}
	}
	for _, key := range sortedKeys(groups) {
		group := groups[key]
		slices.Sort(group.Outputs)
		slices.SortFunc(group.Overlay.ToolchainSubstitutions, func(a, b catalog.ToolchainSubstitution) int { return strings.Compare(a.From, b.From) })
		for i := range group.Overlay.ToolchainSubstitutions {
			slices.Sort(group.Overlay.ToolchainSubstitutions[i].Components)
		}
		p.groups = append(p.groups, *group)
	}
	candidate, _, err := p.substitute(ctx, localPreparationProbe)
	if err != nil {
		return nil, err
	}
	uses, err := candidate.ImageUses("local")
	if err != nil {
		return nil, err
	}
	for _, use := range uses {
		if use.Route == ImageMeasuredLocal && use.Reference != localPreparationProbe {
			return nil, e.New(e.CodeEngineCapability, "local image consumer %q has no declared materialization binding", use.ConsumerID)
		}
	}
	return p, nil
}

const localPreparationProbe = "sha256:0000000000000000000000000000000000000000000000000000000000000000"

func admitPreparedNativePacker(ctx context.Context, plan *Plan, component catalog.Component, arch string) error {
	requirements := component.BuildRequirements
	native, ok := plan.Environment.Runtime.NativeToolchains[component.ToolchainImage]
	if !ok || runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" || arch != "arm64" || !component.FromSource || component.BuilderType != catalog.BuilderVMImage || component.Packer == nil ||
		component.Packer.GuestSBOMFile != "" || component.ToolchainImages[arch] != component.ToolchainImage || requirements == nil ||
		!slices.Equal(requirements.AllowedHostPlatforms, []execution.HostPlatform{execution.HostPlatformDarwinARM64}) || len(requirements.Capabilities) != 1 ||
		requirements.Capabilities[0].Name != execution.CapabilityHVF ||
		(requirements.Capabilities[0].Policy != execution.CapabilityRequired && requirements.Capabilities[0].Policy != execution.CapabilityForbidden) {
		return e.New(e.CodeUnverifiedRef, "in-Run local compatibility cannot skip an unrelated static toolchain")
	}
	toolchain, err := openNativePackerBundle(ctx, native.Layout, native.Bundle, component.ToolchainImage, runtime.GOOS+"/"+runtime.GOARCH)
	if err != nil {
		return err
	}
	if err := toolchain.Close(); err != nil {
		return e.Wrap(e.CodeVerifyFailed, err, "closing prepared native Packer compatibility check")
	}
	return nil
}

// Scopes produces predecessor-bound overlays for the measured image ID. Runtime
// bytes must still be authenticated by the local image execution owner.
func (p *LocalToolchainPreparation) Scopes(ctx context.Context, image string) ([]LocalToolchainScope, error) {
	_, scopes, err := p.substitute(ctx, image)
	return scopes, err
}

func (p *LocalToolchainPreparation) substitute(ctx context.Context, image string) (*Plan, []LocalToolchainScope, error) {
	if p == nil || p.baseline == nil || !canonical.IsDigest(image) {
		return nil, nil, e.New(e.CodeVerifyFailed, "local toolchain replacement requires an exact measured image ID")
	}
	if ctx == nil {
		return nil, nil, e.New(e.CodeUsage, "local toolchain preparation requires a context")
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, e.Wrap(e.CodeTimeout, err, "local toolchain preparation canceled")
	}
	baseline := p.baseline
	stacks := map[string]*catalog.Stack{}
	scopes := []LocalToolchainScope{}
	for _, group := range p.groups {
		// Returned descriptions must not share mutable component maps with the retained Plan.
		raw, err := canonical.Marshal(group.Overlay)
		if err != nil {
			return nil, nil, err
		}
		var overlay catalog.Overlay
		if err := canonical.UnmarshalExact(raw, &overlay); err != nil {
			return nil, nil, err
		}
		for _, replacement := range overlay.Components {
			replacement.Component.ToolchainImage = image
			for arch := range replacement.Component.ToolchainImages {
				replacement.Component.ToolchainImages[arch] = image
			}
		}
		overlay.ToolchainSubstitutions = nil
		for _, original := range group.Overlay.ToolchainSubstitutions {
			if original.From == image {
				continue
			}
			original.To = image
			original.Components = slices.Clone(original.Components)
			overlay.ToolchainSubstitutions = append(overlay.ToolchainSubstitutions, original)
		}
		if len(overlay.ToolchainSubstitutions) == 0 && len(overlay.Components) == 0 {
			continue
		}
		index := slices.IndexFunc(baseline.Builds, func(b BuildPlan) bool { return b.CatalogDigest == overlay.RequiresCatalogDigest })
		stack, err := catalog.ApplyStack(baseline.Builds[index].CatalogSnapshot, overlay)
		if err != nil {
			return nil, nil, err
		}
		for _, output := range group.Outputs {
			buildIndex := slices.IndexFunc(baseline.Builds, func(b BuildPlan) bool { return b.Name == output })
			stacks[output] = &catalog.Stack{Catalog: stack.Catalog, Digest: stack.Digest, Applied: append(slices.Clone(baseline.Builds[buildIndex].AppliedOverlays), stack.Applied...)}
		}
		scopes = append(scopes, LocalToolchainScope{Outputs: slices.Clone(group.Outputs), Overlay: overlay})
	}
	for _, build := range baseline.Builds {
		if stacks[build.Name] == nil {
			stacks[build.Name] = &catalog.Stack{Catalog: build.CatalogSnapshot, Digest: build.CatalogDigest, Applied: build.AppliedOverlays}
		}
	}
	definition := baseline.Definition.Clone()
	for _, scope := range scopes {
		for i := range definition.Outputs {
			if !slices.Contains(scope.Outputs, definition.Outputs[i].Name) {
				continue
			}
			for name := range scope.Overlay.Components {
				delete(definition.Outputs[i].RuntimeTools, name)
			}
		}
	}
	removeReplacedLocalRuntimeTools(&definition, baseline.Definition)
	// Explicit target stacks keep default-catalog siblings independently scoped.
	for i := range definition.Outputs {
		if definition.Outputs[i].Catalog == nil {
			selection := definition.Catalog
			if len(baseline.CatalogCandidates) != 0 {
				candidate, err := selectCatalogCandidate(definition.Outputs[i], baseline.CatalogCandidates)
				if err != nil {
					return nil, nil, err
				}
				selection = candidate.Selection
			}
			definition.Outputs[i].Catalog = &selection
		}
	}
	base := &catalog.Stack{Catalog: baseline.CatalogSnapshot, Digest: baseline.CatalogDigest, Applied: baseline.AppliedOverlays}
	candidate, err := compileWithTargetStacksForExports(ctx, definition, baseline.Environment, base, stacks, baseline.GeneratorVersion, CompileOptions{Exports: baseline.Exports, exportCatalog: p.exportCatalog}, baseline.DefinitionPath, baseline.EnvironmentPath, nil, baseline.CatalogCandidates, baseline.RuntimeSourceCommit)
	return candidate, scopes, err
}

// Verify recompiles the expected substitutions and checks every named output,
// complete catalog, image consumer and unchanged authored output contract. A
// valid digest-shaped ID alone is not evidence that a substitution was applied.
func (p *LocalToolchainPreparation) Verify(ctx context.Context, selected *Plan, image string) error {
	expected, _, err := p.substitute(ctx, image)
	if err != nil {
		return err
	}
	if selected == nil {
		return e.New(e.CodeVerifyFailed, "missing recompiled local Plan")
	}
	if err := selected.Validate(); err != nil {
		return err
	}
	if selected.EnvironmentDigest != expected.EnvironmentDigest || selected.RuntimeSourceCommit != expected.RuntimeSourceCommit || selected.CatalogDigest != expected.CatalogDigest || !reflect.DeepEqual(selected.AppliedOverlays, expected.AppliedOverlays) || selected.Composition != nil || len(selected.Builds) != len(expected.Builds) {
		return e.New(e.CodeVerifyFailed, "local toolchain preparation changed Environment or output membership")
	}
	if !reflect.DeepEqual(selected.Exports, expected.Exports) {
		return e.New(e.CodeVerifyFailed, "local toolchain preparation changed export captures")
	}
	actualDefinition := selected.Definition.Clone()
	expectedDefinition := expected.Definition.Clone()
	actualDefinition.Catalog = expectedDefinition.Catalog
	actualDefinition.Catalogs = expectedDefinition.Catalogs
	if len(selected.CatalogCandidates) != len(expected.CatalogCandidates) {
		return e.New(e.CodeVerifyFailed, "local preparation changed candidate membership")
	}
	for i, candidate := range selected.CatalogCandidates {
		want := expected.CatalogCandidates[i]
		if candidate.CatalogDigest != want.CatalogDigest || !reflect.DeepEqual(candidate.AppliedOverlays, want.AppliedOverlays) {
			return e.New(e.CodeVerifyFailed, "local preparation changed candidate %d", i)
		}
	}
	for i := range actualDefinition.Outputs {
		actualDefinition.Outputs[i].Catalog = nil
	}
	for i := range expectedDefinition.Outputs {
		expectedDefinition.Outputs[i].Catalog = nil
	}
	// Compare the persisted contract: omitempty makes emptied runtime maps and
	// membership slices identical to omitted fields after a Plan round trip.
	actualContract, err := canonical.Marshal(actualDefinition)
	if err != nil {
		return err
	}
	expectedContract, err := canonical.Marshal(expectedDefinition)
	if err != nil {
		return err
	}
	if !bytes.Equal(actualContract, expectedContract) {
		return e.New(e.CodeVerifyFailed, "local toolchain preparation changed output contracts")
	}
	for i, build := range selected.Builds {
		want := expected.Builds[i]
		if build.Name != want.Name || build.CatalogDigest != want.CatalogDigest || build.BuildDigest != want.BuildDigest || !reflect.DeepEqual(build.AppliedOverlays, want.AppliedOverlays) {
			return e.New(e.CodeVerifyFailed, "local substitution coverage differs for output %q", build.Name)
		}
	}
	actualUses, err := selected.ImageUses("local")
	if err != nil {
		return err
	}
	expectedUses, err := expected.ImageUses("local")
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(actualUses, expectedUses) {
		return e.New(e.CodeVerifyFailed, "local image consumer coverage changed after recompilation")
	}
	return nil
}

// DescribeLocalToolchainPreparation is the common CLI adapter boundary. Without
// image it performs admission only; with selected it verifies the final Plan.
func DescribeLocalToolchainPreparation(ctx context.Context, planPath, bindingsPath, arch, image, selectedPath string) ([]LocalToolchainScope, error) {
	plan, err := LoadPlanContext(ctx, planPath)
	if err != nil {
		return nil, err
	}
	bindings, err := LoadLocalToolchainBindings(ctx, bindingsPath)
	if err != nil {
		return nil, err
	}
	preparation, err := CompileLocalToolchainPreparation(ctx, plan, bindings, arch)
	if err != nil {
		return nil, err
	}
	if image == "" {
		if selectedPath != "" {
			return nil, e.New(e.CodeUsage, "selected Plan verification requires an image ID")
		}
		image = localPreparationProbe
	}
	if selectedPath != "" {
		selected, err := LoadPlanContext(ctx, selectedPath)
		if err != nil {
			return nil, err
		}
		if err := preparation.Verify(ctx, selected, image); err != nil {
			return nil, err
		}
	}
	scopes, err := preparation.Scopes(ctx, image)
	if err != nil {
		return nil, e.Wrap(e.CodeVerifyFailed, err, "prepare local %s substitutions", arch)
	}
	return scopes, nil
}
