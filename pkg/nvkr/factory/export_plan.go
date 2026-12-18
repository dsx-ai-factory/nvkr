// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net"
	"net/url"
	"path/filepath"
	"slices"
	"strings"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	authored "github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/releaseexport"
	"github.com/google/go-containerregistry/pkg/name"
)

// ExportPlan captures the two checked consumer files for offline replay.
type ExportPlan struct {
	Push   bool           `json:"push,omitempty"`
	Name   string         `json:"name"`
	Spec   ExportFilePlan `json:"spec"`
	Schema ExportFilePlan `json:"schema"`
}

type ExportFilePlan struct {
	Pin        string `json:"pin"`
	Source     string `json:"source"`
	Repository string `json:"repository"`
	Commit     string `json:"commit"`
	Path       string `json:"path"`
	SHA256     string `json:"sha256"`
	Data       []byte `json:"data"`
}

// decodedSpec derives export file metadata only from the pinned capture.
func (export ExportPlan) decodedSpec() (*releaseexport.Spec, error) {
	if err := checkExportHash(export.Spec, e.CodePipelineDrift); err != nil {
		return nil, err
	}
	spec, err := releaseexport.DecodeSpec(export.Spec.Data)
	if err != nil {
		return nil, err
	}
	if spec.Name != export.Name {
		return nil, e.New(e.CodeInvalidCatalog, "export %q spec names %q", export.Name, spec.Name)
	}
	return spec, nil
}

// CompileOptions defaults to reuse of captured export bytes. Writing run
// generation explicitly selects FetchExports. Metadata always comes from the
// selected catalog lock.
type CompileOptions struct {
	FetchExports bool
	Exports      []ExportPlan

	// generatedExportRoot selects committed captures after input admission.
	generatedExportRoot *string
	refuseExports       bool
	invalid             bool
	// exportCatalog carries the selected lock through toolchain recompilation.
	exportCatalog *catalog.Catalog
}

// ReuseGeneratedExports selects committed captures beneath root using the
// Definition and Environment admitted by compilation. It never fetches exports;
// missing or mismatched captures fail with the existing coded errors.
func ReuseGeneratedExports(root string) CompileOptions {
	return CompileOptions{generatedExportRoot: &root}
}

func compileOptions(options []CompileOptions) CompileOptions {
	if len(options) > 1 {
		return CompileOptions{invalid: true}
	}
	if len(options) == 0 {
		return CompileOptions{}
	}
	return options[0]
}

func cloneExports(exports []ExportPlan) []ExportPlan {
	if len(exports) == 0 {
		return nil
	}
	result := slices.Clone(exports)
	for i := range result {
		result[i].Spec.Data = slices.Clone(result[i].Spec.Data)
		result[i].Schema.Data = slices.Clone(result[i].Schema.Data)
	}
	return result
}

func exportFileMetadata(cat *catalog.Catalog, name string) (ExportFilePlan, error) {
	pin, source, err := cat.ExportFile(name)
	if err != nil {
		return ExportFilePlan{}, err
	}
	return ExportFilePlan{Pin: name, Source: pin.Source, Repository: source.Repo, Commit: pin.Commit, Path: pin.Path, SHA256: pin.SHA256}, nil
}

func sameExportMetadata(left, right ExportFilePlan) bool {
	return left.Pin == right.Pin && left.Source == right.Source && left.Repository == right.Repository && left.Commit == right.Commit && left.Path == right.Path && left.SHA256 == right.SHA256
}

func captureExportFile(ctx context.Context, cat *catalog.Catalog, name string, capture *ExportFilePlan, fetch func(context.Context, catalog.Source, catalog.ExportFilePin) ([]byte, error)) (ExportFilePlan, error) {
	derived, err := exportFileMetadata(cat, name)
	if err != nil {
		return ExportFilePlan{}, err
	}
	if capture != nil {
		if !sameExportMetadata(derived, *capture) {
			return ExportFilePlan{}, e.New(e.CodePipelineDrift, "export file %q metadata differs from the selected lock", name)
		}
		if int64(len(capture.Data)) > catalog.MaxCatalogFileBytes {
			return ExportFilePlan{}, e.New(e.CodeInvalidCatalog, "export file %q exceeds its byte bound", name)
		}
		derived.Data = slices.Clone(capture.Data)
	} else {
		pin, source, err := cat.ExportFile(name)
		if err != nil {
			return ExportFilePlan{}, err
		}
		derived.Data, err = fetch(ctx, source, pin)
		if err != nil {
			return ExportFilePlan{}, err
		}
	}
	code := e.CodeFetchFailed
	if capture != nil {
		code = e.CodePipelineDrift
	}
	if err := checkExportHash(derived, code); err != nil {
		return ExportFilePlan{}, err
	}
	return derived, nil
}

func checkExportHash(file ExportFilePlan, code e.Code) error {
	if int64(len(file.Data)) > catalog.MaxCatalogFileBytes {
		return e.New(e.CodeInvalidCatalog, "export file %q exceeds its byte bound", file.Pin)
	}
	if fmt.Sprintf("sha256:%x", sha256.Sum256(file.Data)) != file.SHA256 {
		return e.New(code, "export file %q bytes differ from its pinned SHA-256", file.Pin)
	}
	return nil
}

func compileExports(ctx context.Context, definition authored.Definition, cat *catalog.Catalog, options CompileOptions) ([]ExportPlan, error) {
	return compileExportsWithFetcher(ctx, definition, cat, options, catalog.FetchExportFile)
}

func admitExportFetch(definition authored.Definition, environment authored.Environment, options CompileOptions) error {
	if !options.FetchExports {
		return nil
	}
	engine := EngineGitHub
	if environment.GitLab != nil {
		engine = EngineGitLab
	} else if environment.Tekton != nil {
		engine = EngineTekton
	}
	return AdmitReleaseExportGeneration(definition, environment, engine)
}

func compileExportsWithFetcher(ctx context.Context, definition authored.Definition, cat *catalog.Catalog, options CompileOptions, fetch func(context.Context, catalog.Source, catalog.ExportFilePin) ([]byte, error)) ([]ExportPlan, error) {
	if !options.FetchExports && len(options.Exports) != len(definition.Exports) {
		return nil, e.New(e.CodePipelineDrift, "export captures differ from root declarations")
	}
	captures := make(map[string]ExportPlan, len(options.Exports))
	for _, capture := range options.Exports {
		if _, exists := captures[capture.Name]; exists {
			return nil, e.New(e.CodePipelineDrift, "duplicate export capture %q", capture.Name)
		}
		captures[capture.Name] = capture
	}
	declarations := slices.Clone(definition.Exports)
	slices.SortFunc(declarations, func(a, b authored.Export) int { return strings.Compare(a.Name, b.Name) })
	var result []ExportPlan
	for _, declaration := range declarations {
		captured, found := captures[declaration.Name]
		var specCapture, schemaCapture *ExportFilePlan
		if !options.FetchExports {
			if !found {
				return nil, e.New(e.CodePipelineDrift, "export %q has no committed capture", declaration.Name)
			}
			specCapture, schemaCapture = &captured.Spec, &captured.Schema
		}
		specFile, err := captureExportFile(ctx, cat, declaration.Spec.Pin, specCapture, fetch)
		if err != nil {
			return nil, err
		}
		spec, err := releaseexport.DecodeSpec(specFile.Data)
		if err != nil {
			return nil, err
		}
		if err := releaseexport.RequirePinnedSchema(spec); err != nil {
			return nil, err
		}
		schemaMetadata, err := exportFileMetadata(cat, spec.Schema.Pin)
		if err != nil {
			return nil, err
		}
		if specFile.Repository != schemaMetadata.Repository {
			return nil, e.New(e.CodeInvalidCatalog, "export %q spec and schema must share a repository", declaration.Name)
		}
		schemaFile, err := captureExportFile(ctx, cat, spec.Schema.Pin, schemaCapture, fetch)
		if err != nil {
			return nil, err
		}
		export := ExportPlan{Name: declaration.Name, Spec: specFile, Schema: schemaFile}
		if err := validateExport(definition, cat, export); err != nil {
			return nil, err
		}
		result = append(result, export)
	}
	return result, nil
}

func validateExport(definition authored.Definition, cat *catalog.Catalog, export ExportPlan) error {
	for _, file := range []ExportFilePlan{export.Spec, export.Schema} {
		pin := catalog.ExportFilePin{Type: "export-file/v1", Source: file.Source, Commit: file.Commit, Path: file.Path, SHA256: file.SHA256}
		if err := pin.Validate(); err != nil {
			return err
		}
		if cat == nil || cat.Sources[file.Source].Repo != file.Repository || file.Repository == "" {
			return e.New(e.CodePipelineDrift, "export file %q repository differs from its declared source", file.Pin)
		}
		if err := checkExportHash(file, e.CodePipelineDrift); err != nil {
			return err
		}
	}
	if export.Spec.Repository != export.Schema.Repository {
		return e.New(e.CodeInvalidCatalog, "export %q spec and schema must share a repository", export.Name)
	}
	spec, err := releaseexport.DecodeSpec(export.Spec.Data)
	if err != nil {
		return err
	}
	if spec.Name != export.Name {
		return e.New(e.CodeInvalidCatalog, "export %q spec names %q", export.Name, spec.Name)
	}
	if err := releaseexport.RequirePinnedSchema(spec); err != nil {
		return err
	}
	if spec.Schema.Pin != export.Schema.Pin {
		return e.New(e.CodePipelineDrift, "export %q schema pin differs from its spec", export.Name)
	}
	for _, name := range spec.Outputs() {
		if !slices.ContainsFunc(definition.Outputs, func(output authored.DefinitionOutput) bool { return output.Name == name }) {
			return e.New(e.CodeInvalidCatalog, "export %q references non-output %q", export.Name, name)
		}
	}
	_, err = releaseexport.CompileSchema(export.Schema.Data, releaseexport.SchemaRef{Pin: export.Schema.Pin, SHA256: export.Schema.SHA256})
	return err
}

// Standalone validation checks the capture, not a live or reconstructed lock.
func (plan Plan) validateExports() error {
	if len(plan.Exports) != len(plan.Definition.Exports) {
		return e.New(e.CodePipelineDrift, "Plan export captures differ from root declarations")
	}
	declarations := make(map[string]string, len(plan.Definition.Exports))
	for _, export := range plan.Definition.Exports {
		if _, exists := declarations[export.Name]; exists {
			return e.New(e.CodeInvalidCatalog, "duplicate root export %q", export.Name)
		}
		declarations[export.Name] = export.Spec.Pin
	}
	push, err := effectiveExportPush(plan.Definition.Exports, plan.Environment)
	if err != nil {
		return err
	}
	for i, export := range plan.Exports {
		pin, declared := declarations[export.Name]
		if !declared || export.Spec.Pin == "" || pin != export.Spec.Pin || (i > 0 && plan.Exports[i-1].Name >= export.Name) {
			return e.New(e.CodePipelineDrift, "Plan export %q is missing, extra, repeated or out of order", export.Name)
		}
		if export.Push != push[export.Name] {
			return e.New(e.CodePipelineDrift, "Plan export %q push differs from its effective declaration", export.Name)
		}
		if err := validateExport(plan.Definition, plan.CatalogSnapshot, export); err != nil {
			return err
		}
	}
	return nil
}

// GeneratedExportOptions selects committed data for drift checks and bootstraps.
func GeneratedExportOptions(ctx context.Context, root, engine string, environment authored.Environment) (CompileOptions, error) {
	core, err := projectionCoreForEngine(engine)
	if err != nil {
		return CompileOptions{}, err
	}
	if err := environment.Validate(); err != nil {
		return CompileOptions{}, err
	}
	selected := &Plan{Environment: environment}
	saved, err := LoadPlanContext(ctx, filepath.Join(root, core.layout(selected).planPath))
	if err != nil {
		return CompileOptions{}, err
	}
	return CompileOptions{Exports: cloneExports(saved.Exports)}, nil
}

func (options CompileOptions) validate() error {
	if options.invalid || (options.FetchExports && len(options.Exports) != 0) {
		return e.New(e.CodeUsage, "compilation requires one export mode and captured data only in reuse mode")
	}
	return nil
}

// effectiveExportPush admits capabilities before publication consistency. The
// authored pointer preserves an explicit false; only the effective bool enters
// ExportPlan. Captured values never override the current declaration.
func effectiveExportPush(exports []authored.Export, environment authored.Environment) (map[string]bool, error) {
	result := make(map[string]bool, len(exports))
	for _, export := range exports {
		supported := releaseExportPushRoute(environment)
		if export.Push != nil && *export.Push && !supported {
			return nil, e.New(e.CodeEngineCapability, "export %q push requires a supported GitHub keyless publication route", export.Name)
		}
		push := supported
		if export.Push != nil {
			push = *export.Push
		}
		if push {
			if _, err := releaseExportRepository(environment.Publication.RepositoryPrefix, export.Name); err != nil {
				return nil, err
			}
		}
		result[export.Name] = push
	}
	return result, nil
}

// releaseExportPushRoute is shared by compilation and hosted push admission.
// Anonymous loopback HTTP is retained for diagnostic registry rehearsals.
func releaseExportPushRoute(env authored.Environment) bool {
	if env.GitHubDevelopment || env.LocalPublication != nil || env.GitLab != nil || env.Tekton != nil || env.Signing == nil || env.Signing.Mode != SigningModeCosign || env.Signing.Issuer != "https://token.actions.githubusercontent.com" || env.Publication == nil {
		return false
	}
	publication := env.Publication
	repo, err := name.NewRepository(publication.RepositoryPrefix, name.StrictValidation)
	if err != nil || repo.Name() != publication.RepositoryPrefix {
		return false
	}
	if publication.PlainHTTP {
		parsed, err := url.Parse("http://" + repo.RegistryStr())
		if err != nil || !publication.Anonymous {
			return false
		}
		ip := net.ParseIP(parsed.Hostname())
		return parsed.Hostname() == "localhost" || (ip != nil && ip.IsLoopback())
	}
	return repo.RegistryStr() == "ghcr.io" || repo.RegistryStr() == "registry.gitlab.com"
}

// releaseExportRepository owns the full destination admission used by compilation
// and publication, including the registry client's repository path length bound.
func releaseExportRepository(prefix, export string) (string, error) {
	repository := prefix + "/exports/" + export
	parsed, err := name.NewRepository(repository, name.StrictValidation)
	if err != nil || parsed.Name() != repository || strings.ContainsAny(export, ":@/") {
		return "", e.New(e.CodeInvalidCatalog, "export %q requires a canonical OCI publication repository", export)
	}
	return repository, nil
}
