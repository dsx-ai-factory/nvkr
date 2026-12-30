// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"context"
	"path"
	"runtime"
	"strings"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	authored "github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/material"
)

const InputSnapshotSchema = "nvkr.dev/compile-inputs/v1"

// InputSnapshot transports authored files, directory facts and captured export
// bytes read by compilation. It is descriptive data, not a Plan or receipt.
// Catalog-owned authentication of upstream pinned Git trees is deliberately not
// captured here: replay retains those bounded external checks.
type InputSnapshot struct {
	Exports         []ExportPlan              `json:"exports,omitempty"`
	Trees           []material.FileTree       `json:"trees,omitempty"`
	Sources         []catalog.SourceSelection `json:"sources,omitempty"`
	SchemaVersion   string                    `json:"schemaVersion"`
	DefinitionPath  string                    `json:"definitionPath"`
	EnvironmentPath string                    `json:"environmentPath"`
	Files           []InputFile               `json:"files"`
	Directories     []InputDirectory          `json:"directories"`
}

type InputFile struct {
	Path string `json:"path"`
	Data []byte `json:"data"`
}

// InputDirectory records an exact recursive listing, including an empty or
// absent directory. Entries are relative to Path, as in catalog.DataProvider.
type InputDirectory struct {
	Path    string   `json:"path"`
	Entries []string `json:"entries"`
}

// CaptureCompileFiles compiles repository-relative authored paths beneath root,
// without following input symlinks, and returns their complete bounded snapshot.
// Logical paths remain unchanged in the Plan regardless of root's location.
// Upstream pin-set authentication retains catalog's bounded network access.
func CaptureCompileFiles(ctx context.Context, root, definitionPath, environmentPath, generatorVersion string, options ...CompileOptions) (*Plan, InputSnapshot, error) {
	return captureCompileFiles(ctx, root, definitionPath, environmentPath, generatorVersion, nil, nil, options...)
}

func captureCompileFiles(ctx context.Context, root, definitionPath, environmentPath, generatorVersion string, environment *authored.Environment, definition *authored.Definition, options ...CompileOptions) (*Plan, InputSnapshot, error) {
	state, err := rootedInputState(ctx, root)
	if err != nil {
		return nil, InputSnapshot{}, err
	}
	state.exportOptions = compileOptions(options)
	if environment != nil {
		raw, err := canonical.Marshal(environment)
		if err != nil {
			return nil, InputSnapshot{}, err
		}
		state.files[environmentPath] = raw
		state.totalBytes = int64(len(raw))
		state.entries = 1
	}
	if definition != nil {
		raw, err := canonical.Marshal(definition)
		if err != nil {
			return nil, InputSnapshot{}, err
		}
		state.files[definitionPath] = raw
		state.totalBytes += int64(len(raw))
		state.entries++
	}
	plan, err := compileInputState(ctx, state, definitionPath, environmentPath, generatorVersion)
	if err != nil {
		return nil, InputSnapshot{}, err
	}
	snapshot := state.snapshot(definitionPath, environmentPath)
	if err := validateInputSnapshot(snapshot); err != nil {
		return nil, InputSnapshot{}, err
	}
	return plan, snapshot, nil
}

// CompileAuthoredFiles compiles an authored bundle beneath a confined root. It
// admits a declared runtime source policy without selecting any source commit,
// just like ordinary run generation. It neither freezes a moving ref nor issues
// a replay snapshot or runtime source receipt. Dispatch retains its own admission.
func CompileAuthoredFiles(ctx context.Context, root, definitionPath, environmentPath, generatorVersion string, options ...CompileOptions) (*Plan, error) {
	state, err := rootedInputState(ctx, root)
	if err != nil {
		return nil, err
	}
	state.exportOptions = compileOptions(options)
	return compileAuthoredInputState(ctx, state, definitionPath, environmentPath, generatorVersion, true)
}

func rootedInputState(ctx context.Context, root string) (*inputState, error) {
	if err := snapshotContext(ctx); err != nil {
		return nil, err
	}
	if root == "" {
		return nil, e.New(e.CodeUsage, "input capture requires a repository root")
	}
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		return nil, e.New(e.CodeEngineCapability, "input capture requires bounded no-follow filesystem support")
	}
	state := newInputState()
	state.source = catalog.Dir(root).(catalog.ContextDataProvider)
	return state, nil
}

// CompileSnapshot recompiles saved authored bytes with no host-file fallback.
// It does not provide offline compilation: catalog pin sets still authenticate
// their exact upstream Git trees through catalog's existing context-bound owner.
// The caller must compare the resulting Plan identity with its expected Plan.
func CompileSnapshot(ctx context.Context, snapshot InputSnapshot, generatorVersion string) (*Plan, error) {
	if err := snapshotContext(ctx); err != nil {
		return nil, err
	}
	if err := validateInputSnapshot(snapshot); err != nil {
		return nil, err
	}
	state := newInputState()
	state.exportOptions = CompileOptions{Exports: cloneExports(snapshot.Exports)}
	for _, tree := range snapshot.Trees {
		state.trees[tree.Path] = material.CloneFileTrees([]material.FileTree{tree})[0]
	}
	for _, file := range snapshot.Files {
		state.files[file.Path] = append([]byte(nil), file.Data...)
	}
	for _, directory := range snapshot.Directories {
		state.directories[directory.Path] = append([]string(nil), directory.Entries...)
	}
	plan, err := compileInputState(ctx, state, snapshot.DefinitionPath, snapshot.EnvironmentPath, generatorVersion)
	if err != nil {
		return nil, err
	}
	if len(snapshot.Sources) != 0 {
		if err := validateSourcePolicy(plan, snapshot.Sources); err != nil {
			return nil, err
		}
		for _, selection := range snapshot.Sources {
			revision, err := catalog.ReplaySourceSelection(ctx, selection)
			if err != nil {
				return nil, err
			}
			state.revisions = append(state.revisions, revision)
		}
		plan, err = compileInputState(ctx, state, snapshot.DefinitionPath, snapshot.EnvironmentPath, generatorVersion)
		if err != nil {
			return nil, err
		}
		owned := state.snapshot(snapshot.DefinitionPath, snapshot.EnvironmentPath)
		owned.Sources = append([]catalog.SourceSelection(nil), snapshot.Sources...)
		plan.RuntimeInputs = &owned
		if err := plan.Validate(); err != nil {
			return nil, err
		}
	}
	if len(state.usedTrees) != len(state.trees) || len(state.usedFiles) != len(state.files) || len(state.usedDirectories) != len(state.directories) {
		return nil, e.New(e.CodeInvalidCatalog, "input snapshot contains files or directory facts outside the compiled closure")
	}
	return plan, nil
}

func compileInputState(ctx context.Context, state *inputState, definitionPath, environmentPath, generatorVersion string) (*Plan, error) {
	plan, err := compileAuthoredInputState(ctx, state, definitionPath, environmentPath, generatorVersion, false)
	if err == nil {
		state.exports = cloneExports(plan.Exports)
	}
	return plan, err
}

func compileAuthoredInputState(ctx context.Context, state *inputState, definitionPath, environmentPath, generatorVersion string, authoredOnly bool) (*Plan, error) {
	for _, name := range []string{definitionPath, environmentPath} {
		if err := validateInputPath(name); err != nil {
			return nil, err
		}
	}
	rawDefinition, err := state.readFile(ctx, definitionPath)
	if err != nil {
		return nil, err
	}
	if kind, err := authored.DocumentKind(rawDefinition); err == nil && kind == authored.CompositeKind {
		return compileCompositeInputState(ctx, state, definitionPath, rawDefinition, environmentPath, generatorVersion)
	}
	definition, err := authored.DecodeDefinition(rawDefinition)
	if err != nil {
		return nil, err
	}
	if state.source != nil {
		if err := definition.ValidateAuthored(); err != nil {
			return nil, err
		}
	}
	rawEnvironment, err := state.readFile(ctx, environmentPath)
	if err != nil {
		return nil, err
	}
	environment, err := authored.DecodeEnvironment(rawEnvironment)
	if err != nil {
		return nil, err
	}
	if environment.GitHubRuntimeSource != nil && !authoredOnly {
		return nil, e.New(e.CodeEngineCapability, "input capture cannot replay an exact runtime source selection")
	}
	return compileDocumentsForExports(ctx, definitionPath, definition, environmentPath, environment, generatorVersion, state.exportOptions,
		func(ctx context.Context, spec authored.Catalog) (*catalog.Stack, error) {
			return state.loadStack(ctx, definitionPath, spec)
		}, nil)
}

// compileCompositeInputState admits every member through the same captured
// reader, so capture records member files and replay needs no checkout.
func compileCompositeInputState(ctx context.Context, state *inputState, compositePath string, raw []byte,
	environmentPath, generatorVersion string,
) (*Plan, error) {
	if state.source != nil {
		composite, err := authored.DecodeComposite(raw)
		if err != nil {
			return nil, err
		}
		if err := composite.ValidateAuthored(); err != nil {
			return nil, err
		}
	}
	rawEnvironment, err := state.readFile(ctx, environmentPath)
	if err != nil {
		return nil, err
	}
	environment, err := authored.DecodeEnvironment(rawEnvironment)
	if err != nil {
		return nil, err
	}
	// Refuse unadmitted composite modes before any member is read.
	if err := admitCompositeEnvironment(environment); err != nil {
		return nil, err
	}
	composition, err := authored.AdmitComposite(ctx, compositePath, raw, state.readFile)
	if err != nil {
		return nil, err
	}
	if state.source != nil {
		if err := composition.Effective().ValidateAuthored(); err != nil {
			return nil, err
		}
	}
	return compileComposition(ctx, composition, environmentPath, environment, generatorVersion,
		func(ctx context.Context, spec authored.Catalog) (*catalog.Stack, error) {
			return state.loadStack(ctx, compositePath, spec)
		}, state.exportOptions)
}

func (state *inputState) loadStack(ctx context.Context, definitionPath string, spec authored.Catalog) (*catalog.Stack, error) {
	base, err := resolveInputPath(definitionPath, spec.Base, true)
	if err != nil {
		return nil, err
	}
	provider := &snapshotCatalogProvider{state: state, prefix: base}
	loaded, err := catalog.LoadContext(ctx, provider)
	if err != nil {
		return nil, err
	}
	overlays := make([]catalog.Overlay, 0, len(spec.Overlays))
	for _, value := range spec.Overlays {
		name, err := resolveInputPath(definitionPath, value, false)
		if err != nil {
			return nil, err
		}
		raw, err := state.readFile(ctx, name)
		if err != nil {
			return nil, err
		}
		overlay, err := catalog.DecodeOverlay(raw)
		if err != nil {
			return nil, err
		}
		overlays = append(overlays, overlay)
	}
	stack, err := catalog.ApplyStack(loaded, overlays...)
	if err != nil {
		return nil, err
	}
	for _, revision := range state.revisions {
		stack, err = catalog.ApplySourceRevision(stack, revision)
		if err != nil {
			return nil, err
		}
	}
	return stack, nil
}

// Authored catalog references can traverse to a parent inside the captured root;
// the resulting transport path must always be a canonical confined relative path.
func resolveInputPath(definitionPath, value string, directory bool) (string, error) {
	if value == "" || path.IsAbs(value) || strings.ContainsAny(value, "\\:\x00") {
		return "", e.New(e.CodeInvalidCatalog, "input reference %q is not repository-relative", value)
	}
	name := path.Join(path.Dir(definitionPath), value)
	if directory && name == "." {
		return name, nil
	}
	if err := validateInputPath(name); err != nil {
		return "", err
	}
	return name, nil
}

func snapshotContext(ctx context.Context) error {
	if ctx == nil {
		return e.New(e.CodeUsage, "input snapshot requires a context")
	}
	if err := ctx.Err(); err != nil {
		return e.Wrap(e.CodeTimeout, err, "input snapshot canceled")
	}
	return nil
}

// The catalog parser uses only the context-aware methods through BindContext.
// Refuse accidental calls to the synchronous compatibility interface.
type snapshotCatalogProvider struct {
	state  *inputState
	prefix string
}

func (provider *snapshotCatalogProvider) ReadFile(string) ([]byte, error) {
	return nil, e.New(e.CodeUsage, "snapshot catalog reads require context")
}

func (provider *snapshotCatalogProvider) ReadDir(string) ([]string, error) {
	return nil, e.New(e.CodeUsage, "snapshot catalog listings require context")
}

func (provider *snapshotCatalogProvider) Name() string { return "snapshot:" + provider.prefix }

func (provider *snapshotCatalogProvider) ReadFragmentContext(ctx context.Context, name string) ([]byte, error) {
	if err := catalog.ValidateFragmentPath(name); err != nil {
		return nil, err
	}
	resolved, err := resolveInputPath(path.Join(provider.prefix, catalog.RegistryFile), name, false)
	if err != nil {
		return nil, err
	}
	return provider.state.readFile(ctx, resolved)
}

func (provider *snapshotCatalogProvider) ReadFileContext(ctx context.Context, name string) ([]byte, error) {
	if err := validateInputPath(name); err != nil {
		return nil, err
	}
	return provider.state.readFile(ctx, path.Join(provider.prefix, name))
}

func (provider *snapshotCatalogProvider) ReadDirContext(ctx context.Context, name string) ([]string, error) {
	if err := validateInputPath(name); err != nil {
		return nil, err
	}
	return provider.state.readDirectory(ctx, path.Join(provider.prefix, name))
}
