// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	authored "github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

// CompileDocuments resolves authored catalog paths and returns the complete Run
// plan, including required outputs, environment routes, and production evidence.
func CompileDocuments(ctx context.Context, definitionPath string, definition authored.Definition,
	environmentPath string, delivery authored.Environment, generatorVersion string, options ...CompileOptions,
) (*Plan, error) {
	if err := definition.ValidateAuthored(); err != nil {
		return nil, err
	}
	return compileDocumentsForExports(ctx, definitionPath, definition, environmentPath, delivery, generatorVersion, compileOptions(options),
		func(ctx context.Context, spec authored.Catalog) (*catalog.Stack, error) {
			return loadFactoryCatalogStack(ctx, definitionPath, spec)
		}, nil)
}

func compileDocumentsWithLoader(ctx context.Context, definitionPath string, definition authored.Definition,
	environmentPath string, delivery authored.Environment, generatorVersion string,
	loadStack func(context.Context, authored.Catalog) (*catalog.Stack, error),
	runtimeSourceCommit ...string,
) (*Plan, error) {
	return compileDocumentsFor(ctx, definitionPath, definition, environmentPath, delivery, generatorVersion, loadStack, nil, runtimeSourceCommit...)
}

// compileDocumentsFor compiles a plain Definition (nil record) or a composite's
// effective Definition, binding the composition record before Plan validation.
// Each distinct catalog stack loads once per compile.
func compileDocumentsFor(ctx context.Context, definitionPath string, definition authored.Definition,
	environmentPath string, delivery authored.Environment, generatorVersion string,
	loadStack func(context.Context, authored.Catalog) (*catalog.Stack, error), record *CompositionRecord,
	runtimeSourceCommit ...string,
) (*Plan, error) {
	return compileDocumentsForExports(ctx, definitionPath, definition, environmentPath, delivery, generatorVersion, CompileOptions{}, loadStack, record, runtimeSourceCommit...)
}

func compileDocumentsForExports(ctx context.Context, definitionPath string, definition authored.Definition,
	environmentPath string, delivery authored.Environment, generatorVersion string, options CompileOptions,
	loadStack func(context.Context, authored.Catalog) (*catalog.Stack, error), record *CompositionRecord,
	runtimeSourceCommit ...string,
) (*Plan, error) {
	if err := options.validate(); err != nil {
		return nil, err
	}
	if ctx == nil {
		return nil, e.New(e.CodeUsage, "definition compilation requires a context")
	}
	if err := admitExportFetch(definition, delivery, options); err != nil {
		return nil, err
	}
	if err := admitInputs(definition, delivery); err != nil {
		return nil, err
	}
	if err := delivery.ValidateDiskEvidenceOutputs(definition); err != nil {
		return nil, err
	}
	if err := admitDefinitionForm(delivery, record); err != nil {
		return nil, err
	}
	// Equal selections share one *catalog.Stack for this compile. Consumers treat
	// it as read-only and clone or snapshot catalog state before changing it.
	stacks := map[string]*catalog.Stack{}
	load := loadStack
	loadStack = func(ctx context.Context, spec authored.Catalog) (*catalog.Stack, error) {
		// Quote every element so no overlay list aliases another (nil and [""] differ).
		key := fmt.Sprintf("%q", append([]string{spec.Base}, spec.Overlays...))
		if stack, ok := stacks[key]; ok {
			return stack, nil
		}
		stack, err := load(ctx, spec)
		if err != nil {
			return nil, err
		}
		stacks[key] = stack
		return stack, nil
	}
	stack, err := loadStack(ctx, definition.Catalog)
	if err != nil {
		return nil, err
	}
	candidates, err := loadCatalogCandidates(ctx, definition.Catalogs, loadStack)
	if err != nil {
		return nil, err
	}
	targetStacks := make(map[string]*catalog.Stack)
	for _, target := range definition.Outputs {
		if target.Derived != nil {
			continue
		}
		if target.Catalog == nil {
			if len(candidates) != 0 {
				selected, err := selectCatalogCandidate(target, candidates)
				if err != nil {
					return nil, err
				}
				targetStacks[target.Name] = selected.stack()
			}
			continue
		}
		targetStack, err := loadStack(ctx, *target.Catalog)
		if err != nil {
			return nil, wrapCatalogLoadError(err, "loading catalog stack for build %q", target.Name)
		}
		targetStacks[target.Name] = targetStack
	}
	for _, tool := range definition.InternalTools {
		if tool.Catalog == nil {
			if len(candidates) != 0 {
				selected, err := selectCatalogCandidate(internalToolSelection(tool), candidates)
				if err != nil {
					return nil, err
				}
				targetStacks[internalToolSelection(tool).Name] = selected.stack()
			}
			continue
		}
		selected, err := loadStack(ctx, *tool.Catalog)
		if err != nil {
			return nil, wrapCatalogLoadError(err, "loading internal tool %q catalog", tool.Name)
		}
		targetStacks[internalToolSelection(tool).Name] = selected
	}
	return compileWithTargetStacksForExports(ctx, definition, delivery, stack, targetStacks, generatorVersion, options,
		filepath.ToSlash(filepath.Clean(definitionPath)), filepath.ToSlash(filepath.Clean(environmentPath)), record, candidates, runtimeSourceCommit...)

}

func wrapCatalogLoadError(err error, message string, args ...any) error {
	code := e.CodeInvalidCatalog
	var coded *e.Error
	if errors.As(err, &coded) && coded.Code == e.CodeEngineCapability {
		code = coded.Code
	}
	return e.Wrap(code, err, message, args...)
}

func loadFactoryCatalogStack(ctx context.Context, definitionPath string, catalogSpec authored.Catalog) (*catalog.Stack, error) {
	basePath := catalogSpec.Base
	if !filepath.IsAbs(basePath) {
		basePath = filepath.Join(filepath.Dir(definitionPath), basePath)
	}
	provider := catalog.Dir(basePath)
	base, err := catalog.LoadContext(ctx, provider)
	if err != nil {
		return nil, err
	}
	overlays := make([]catalog.Overlay, 0, len(catalogSpec.Overlays))
	for _, overlayPath := range catalogSpec.Overlays {
		if !filepath.IsAbs(overlayPath) {
			overlayPath = filepath.Join(filepath.Dir(definitionPath), overlayPath)
		}
		overlay, err := catalog.LoadOverlayContext(ctx, overlayPath)
		if err != nil {
			return nil, err
		}
		overlays = append(overlays, overlay)
	}
	stack, err := catalog.ApplyStack(base, overlays...)
	if err != nil {
		return nil, err
	}
	return stack, nil
}

// Compile derives the complete Run plan from admitted inputs and a resolved catalog.
// Catalog overrides require CompileDocuments so each path has an explicit base.
func Compile(ctx context.Context, definition authored.Definition, delivery authored.Environment, stack *catalog.Stack, generatorVersion string, options ...CompileOptions) (*Plan, error) {
	if err := definition.ValidateAuthored(); err != nil {
		return nil, err
	}
	if len(definition.Catalogs) != 0 {
		return nil, e.New(e.CodeUsage, "catalog lists require CompileDocuments")
	}
	for _, target := range definition.Outputs {
		if target.Catalog != nil {
			return nil, e.New(e.CodeUsage,
				"factory build target %q has a catalog override; compile it through CompileDocuments", target.Name)
		}
	}
	for _, tool := range definition.InternalTools {
		if tool.Catalog != nil {
			return nil, e.New(e.CodeUsage, "internal tool %q has a catalog override; compile it through CompileDocuments", tool.Name)
		}
	}
	return compileWithTargetStacksForExports(ctx, definition, delivery, stack, nil, generatorVersion, compileOptions(options), "", "", nil, nil)
}

func compileWithTargetStacks(ctx context.Context, definition authored.Definition, delivery authored.Environment, stack *catalog.Stack,
	targetStacks map[string]*catalog.Stack, generatorVersion, definitionPath, environmentPath string, runtimeSourceCommit ...string) (*Plan, error) {
	return compileWithTargetStacksFor(ctx, definition, delivery, stack, targetStacks, generatorVersion, definitionPath, environmentPath, nil, nil, runtimeSourceCommit...)
}

func compileWithTargetStacksFor(ctx context.Context, definition authored.Definition, delivery authored.Environment, stack *catalog.Stack,
	targetStacks map[string]*catalog.Stack, generatorVersion, definitionPath, environmentPath string, record *CompositionRecord, candidates []CatalogCandidate,
	runtimeSourceCommit ...string) (*Plan, error) {
	return compileWithTargetStacksForExports(ctx, definition, delivery, stack, targetStacks, generatorVersion, CompileOptions{}, definitionPath, environmentPath, record, candidates, runtimeSourceCommit...)
}

func compileWithTargetStacksForExports(ctx context.Context, definition authored.Definition, delivery authored.Environment, stack *catalog.Stack,
	targetStacks map[string]*catalog.Stack, generatorVersion string, options CompileOptions, definitionPath, environmentPath string, record *CompositionRecord, candidates []CatalogCandidate,
	runtimeSourceCommit ...string) (*Plan, error) {
	if err := options.validate(); err != nil {
		return nil, err
	}
	if ctx == nil {
		return nil, e.New(e.CodeUsage, "factory compilation requires a context")
	}
	if err := ctx.Err(); err != nil {
		return nil, e.Wrap(e.CodeTimeout, err, "factory compilation canceled")
	}
	if stack == nil || stack.Catalog == nil {
		return nil, e.New(e.CodeInvalidCatalog, "factory compilation requires a resolved catalog stack")
	}
	if err := admitExportFetch(definition, delivery, options); err != nil {
		return nil, err
	}
	if err := admitInputs(definition, delivery); err != nil {
		return nil, err
	}
	if err := admitDefinitionForm(delivery, record); err != nil {
		return nil, err
	}
	if len(candidates) != len(definition.Catalogs) {
		return nil, e.New(e.CodeUsage, "factory compilation requires every declared catalog candidate")
	}
	// Hold independent authored input values so callers cannot change executable identity.
	definition = definition.Clone()
	delivery = delivery.Clone()
	definitionDigest, err := definition.Digest()
	if err != nil {
		return nil, err
	}
	environmentDigest, err := delivery.Digest()
	if err != nil {
		return nil, err
	}
	snapshot, err := catalog.ApplyStack(stack.Catalog)
	if err != nil {
		return nil, err
	}
	ownedCandidates := make([]CatalogCandidate, len(candidates))
	for i, candidate := range candidates {
		owned, err := catalog.ApplyStack(candidate.CatalogSnapshot)
		if err != nil {
			return nil, err
		}
		candidate.CatalogSnapshot = owned.Catalog
		candidate.Selection.Overlays = append([]string(nil), candidate.Selection.Overlays...)
		candidate.AppliedOverlays = append([]catalog.AppliedOverlay(nil), candidate.AppliedOverlays...)
		ownedCandidates[i] = candidate
	}
	plan := &Plan{CatalogCandidates: ownedCandidates, Actions: cloneActionPins(stack.Catalog.Actions), SchemaVersion: PlanSchemaVersion, Name: definition.Metadata.Name,
		GeneratorVersion: generatorVersion, Qualification: planTier(delivery),
		DefinitionDigest: definitionDigest, EnvironmentDigest: environmentDigest, Definition: definition, Environment: delivery,
		DefinitionPath: definitionPath, EnvironmentPath: environmentPath,
		CatalogDigest: stack.Digest, CatalogSnapshot: snapshot.Catalog, AppliedOverlays: append([]catalog.AppliedOverlay(nil), stack.Applied...),
		Graph: ArtifactGraph{SchemaVersion: ArtifactGraphSchema}}
	exportCatalog := stack.Catalog
	if options.exportCatalog != nil {
		exportCatalog = options.exportCatalog
	}
	if options.refuseExports && len(definition.Exports) != 0 {
		return nil, e.New(e.CodeEngineCapability, "exports need a generated Run bundle; select an explicit Environment")
	}
	if options.generatedExportRoot != nil && len(definition.Exports) != 0 {
		engine := EngineGitHub
		if delivery.GitLab != nil {
			engine = EngineGitLab
		} else if delivery.Tekton != nil {
			engine = EngineTekton
		}
		options, err = GeneratedExportOptions(ctx, *options.generatedExportRoot, engine, delivery)
		if err != nil {
			return nil, err
		}
	}
	plan.Exports, err = compileExports(ctx, definition, exportCatalog, options)
	if err != nil {
		return nil, err
	}
	push, err := effectiveExportPush(definition.Exports, delivery)
	if err != nil {
		return nil, err
	}
	for i := range plan.Exports {
		plan.Exports[i].Push = push[plan.Exports[i].Name]
	}
	if len(plan.Exports) != 0 {
		retained, err := catalog.ApplyStack(exportCatalog)
		if err != nil {
			return nil, err
		}
		plan.exportCatalog = retained.Catalog
	}
	if len(runtimeSourceCommit) > 1 {
		return nil, e.New(e.CodeUsage, "compilation accepts one exact runtime source commit")
	}
	if len(runtimeSourceCommit) == 1 {
		plan.RuntimeSourceCommit = runtimeSourceCommit[0]
	}
	var internalBuilds []BuildPlan
	for _, tool := range definition.InternalTools {
		selection := internalToolSelection(tool)
		selectedStack := stack
		if selected := targetStacks[selection.Name]; selected != nil {
			selectedStack = selected
		}
		build, err := compileOutputBuild(selection, delivery, selectedStack)
		if err != nil {
			return nil, err
		}
		internalBuilds = append(internalBuilds, build)
	}
	runtimes, err := runtimeProducerSelections(definition, internalBuilds)
	if err != nil {
		return nil, err
	}
	plan.InternalTools, err = requiredInternalTools(definition, internalBuilds)
	if err != nil {
		return nil, err
	}
	// Inventory inputs can name only chart/image packages. Compile those exact
	// output requirements before binding inventory-containing bundle graphs.
	buildsByOutput := make(map[string][]BuildPlan, len(definition.Outputs))
	for pass := 0; pass < 2; pass++ {
		for _, target := range definition.Outputs {
			if err := ctx.Err(); err != nil {
				return nil, e.Wrap(e.CodeTimeout, err, "factory compilation canceled")
			}
			if target.Derived != nil {
				continue
			}
			targetStack := stack
			if selected := targetStacks[target.Name]; selected != nil {
				targetStack = selected
			}
			inventory := len(inventoryComponents(target, targetStack.Catalog)) != 0
			if inventory != (pass == 1) {
				continue
			}
			bindings, err := inventoryBindings(target, definition, delivery, targetStack.Catalog, plan.Builds)
			if err != nil {
				return nil, err
			}

			for _, selection := range nativeOutputSelections(target) {
				build, err := compileOutputBuildWithInventories(selection, delivery, targetStack, bindings, runtimeBuildBindings{plan.InternalTools, runtimes})
				if err != nil {
					return nil, err
				}
				plan.Builds = append(plan.Builds, build)
				buildsByOutput[target.Name] = append(buildsByOutput[target.Name], build)
			}
		}
	}
	// Preserve the pre-inventory Plan order, including native platform order.
	plan.Builds = nil
	for _, target := range definition.Outputs {
		plan.Builds = append(plan.Builds, buildsByOutput[target.Name]...)
	}
	plan.Builds = append(plan.Builds, internalBuilds...)
	selections, err := plan.selectedCatalogs()
	if err != nil {
		return nil, err
	}
	for i := range plan.Builds {
		if spec, ok := selections[plan.Builds[i].Name]; ok {
			plan.Builds[i].SelectedCatalog = &spec
		}
	}
	tools, err := selectedTools(definition, delivery, plan.CatalogSnapshot, plan.Builds)
	if err != nil {
		return nil, err
	}
	builds := make(map[string]BuildPlan, len(plan.Builds))
	for _, build := range plan.Builds {
		builds[build.Name] = build
	}
	for _, target := range definition.Outputs {
		required, err := allOutputRequirements(target, definition, delivery, builds)
		if err != nil {
			return nil, err
		}
		plan.LifecycleOutputs = append(plan.LifecycleOutputs, required)
	}
	packageSpecs, targets, routes, err := derivePublication(definition, delivery, plan.Builds)
	if err != nil {
		return nil, err
	}
	plan.Targets, plan.Routes = targets, routes
	plan.BootPublication, err = deriveBootPublicationPlan(plan)
	if err != nil {
		return nil, err
	}
	plan.Graph, err = compileArtifactGraph(*plan, tools, packageSpecs)
	if err != nil {
		return nil, err
	}
	if record != nil {
		if plan.DefinitionDigest, err = record.DefinitionDigest(); err != nil {
			return nil, err
		}
		plan.SchemaVersion, plan.Composition = CompositePlanSchemaVersion, record.Clone()
	}
	if plan.BootPublication != nil {
		plan.SchemaVersion = BootPlanSchemaVersion
	}
	if err := plan.Validate(); err != nil {
		return nil, err
	}
	return plan, nil
}
