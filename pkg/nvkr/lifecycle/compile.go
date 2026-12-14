// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"context"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/factory"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/progress"
)

// compileSelection owns authored-input kind detection and path resolution for
// complete compilation: a composite is captured beneath the working directory,
// its admitted input root, and any other Definition loads as a plain document.
func compileSelection[T any](ctx context.Context, definitionPath, environmentPath string,
	captured func(root, definitionPath, environmentPath string) (T, error),
	plain func(Definition, Environment) (T, error)) (T, error) {
	var zero T
	kind, err := definition.ReadDocumentKind(ctx, definitionPath)
	if err != nil {
		return zero, err
	}
	if kind == definition.CompositeKind {
		relativeDefinition, err := definition.WorkingRelativePath(definitionPath)
		if err != nil {
			return zero, err
		}
		relativeEnvironment, err := definition.WorkingRelativePath(environmentPath)
		if err != nil {
			return zero, err
		}
		return captured(".", relativeDefinition, relativeEnvironment)
	}
	input, err := LoadDefinition(ctx, definitionPath)
	if err != nil {
		return zero, err
	}
	environment, err := LoadEnvironment(ctx, environmentPath)
	if err != nil {
		return zero, err
	}
	return plain(input, environment)
}

// CompileProgressFiles describes the fully admitted authored selection.
func CompileProgressFiles(ctx context.Context, definitionPath, environmentPath, generatorVersion string) (*progress.Monitor, error) {
	return compileSelection(ctx, definitionPath, environmentPath,
		func(root, relativeDefinition, relativeEnvironment string) (*progress.Monitor, error) {
			return factory.CaptureCompileFilesProgress(ctx, root, relativeDefinition, relativeEnvironment, generatorVersion)
		},
		func(input Definition, environment Environment) (*progress.Monitor, error) {
			return factory.CompileDocumentsProgress(ctx, definitionPath, input, environmentPath, environment, generatorVersion)
		})
}

// CompileFiles admits authored inputs and delegates their complete compilation.
// A composite compiles through bounded capture beneath the working directory,
// its admitted input root, so every member and catalog read stays confined.
// Without options, committed export captures are reused from the working directory.
func CompileFiles(ctx context.Context, definitionPath, environmentPath, generatorVersion string, options ...factory.CompileOptions) (*factory.Plan, error) {
	if len(options) == 0 {
		options = []factory.CompileOptions{factory.ReuseGeneratedExports(".")}
	}
	return compileSelection(ctx, definitionPath, environmentPath,
		func(root, relativeDefinition, relativeEnvironment string) (*factory.Plan, error) {
			plan, _, err := factory.CaptureCompileFiles(ctx, root, relativeDefinition, relativeEnvironment, generatorVersion, options...)
			return plan, err
		},
		func(input Definition, environment Environment) (*factory.Plan, error) {
			return factory.CompileDocuments(ctx, definitionPath, input, environmentPath, environment, generatorVersion, options...)
		})
}

// CompileRuntimeSourceFiles re-authenticates the exact frozen repository tree
// and recompiles the current authored selection through its owning modules.
func CompileRuntimeSourceFiles(ctx context.Context, definitionPath, environmentPath, generatorVersion, commit string, options ...factory.CompileOptions) (*factory.Plan, error) {
	definition, err := LoadDefinition(ctx, definitionPath)
	if err != nil {
		return nil, err
	}
	environment, err := LoadEnvironment(ctx, environmentPath)
	if err != nil {
		return nil, err
	}
	return factory.CompileRuntimeSourceDocuments(ctx, definitionPath, definition, environmentPath, environment, generatorVersion, commit, options...)
}

// Compile returns the compiler's complete plan without a lifecycle enrichment pass.
func Compile(ctx context.Context, definitionPath string, definition Definition, environmentPath string, environment Environment, generatorVersion string) (*factory.Plan, error) {
	return factory.CompileDocuments(ctx, definitionPath, definition, environmentPath, environment, generatorVersion, factory.ReuseGeneratedExports("."))
}

const publicationPackageName = "release"
