// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/cistore"
	authored "github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/exportprofile"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/heldfile"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/sbom"
	"github.com/google/go-containerregistry/pkg/name"
)

// PushHostedReleaseExport publishes unchanged signed files from an admitted
// production Plan. It returns both OCI references only after both writes succeed.
// It neither signs nor authenticates the export; consumers verify independently.
func PushHostedReleaseExport(ctx context.Context, definitionPath, environmentPath, planPath, export, dir string) (file, bundle string, err error) {
	return pushHostedReleaseExport(ctx, definitionPath, environmentPath, planPath, export, dir, runtime.GOOS, cistore.AdmitPublication)
}

func pushHostedReleaseExport(ctx context.Context, definitionPath, environmentPath, planPath, export, dir, hostOS string,
	admit func(context.Context, string, []string, cistore.PublicationOptions) error,
) (string, string, error) {
	if err := snapshotContext(ctx); err != nil {
		return "", "", err
	}
	if hostOS != "linux" || os.Getenv("GITHUB_ACTIONS") != "true" || os.Getenv("GITHUB_SERVER_URL") != "https://github.com" {
		return "", "", e.New(e.CodeEngineCapability, "release export push requires a Linux GitHub job")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	plan, err := LoadPlanContext(ctx, planPath)
	if err != nil {
		return "", "", err
	}
	if err := admitHostedExportPush(plan, export); err != nil {
		return "", "", err
	}
	if plan.DefinitionPath != definitionPath || plan.EnvironmentPath != environmentPath {
		return "", "", e.New(e.CodePipelineDrift, "export push input paths differ from Plan")
	}
	if err := recheckExportPushPlan(ctx, plan, definitionPath, environmentPath); err != nil {
		return "", "", err
	}
	return pushReleaseExportFiles(ctx, plan, export, dir, admit)
}

func admitHostedExportPush(plan *Plan, export string) error {
	if !releaseExportPushRoute(plan.Environment) {
		return e.New(e.CodeEngineCapability, "release export push requires a GitHub keyless production publication route")
	}
	for _, selected := range plan.Exports {
		if selected.Name == export {
			if !selected.Push {
				return e.New(e.CodeInvalidCatalog, "export %q push is off", export)
			}
			return nil
		}
	}
	return e.New(e.CodeInvalidCatalog, "unknown root export %q", export)
}

func recheckExportPushPlan(ctx context.Context, plan *Plan, definitionPath, environmentPath string) error {
	var expected *Plan
	var err error
	switch {
	case plan.RuntimeInputs != nil:
		if err := CheckFrozenAuthoredInputs(ctx, plan, "."); err != nil {
			return err
		}
		expected, err = CompileSnapshot(ctx, *plan.RuntimeInputs, plan.GeneratorVersion)
	case plan.RuntimeSourceCommit != "":
		input, loadErr := authored.LoadInput(ctx, definitionPath)
		if loadErr != nil {
			return loadErr
		}
		environment, loadErr := authored.LoadEnvironment(ctx, environmentPath)
		if loadErr != nil {
			return loadErr
		}
		expected, err = CompileRuntimeSourceDocuments(ctx, definitionPath, input.Definition, environmentPath, environment, plan.GeneratorVersion, plan.RuntimeSourceCommit, CompileOptions{Exports: plan.Exports})
	default:
		expected, err = CompileAuthoredFiles(ctx, ".", definitionPath, environmentPath, plan.GeneratorVersion, CompileOptions{Exports: plan.Exports})
	}
	if err != nil {
		return err
	}
	digest, err := plan.Digest()
	if err != nil {
		return err
	}
	return VerifyPlanDigest(expected, digest)
}

func pushReleaseExportFiles(ctx context.Context, plan *Plan, export, dir string,
	admit func(context.Context, string, []string, cistore.PublicationOptions) error,
) (string, string, error) {
	if err := admitHostedExportPush(plan, export); err != nil {
		return "", "", err
	}
	if dir == "" {
		return "", "", e.New(e.CodeUsage, "release export push requires an input directory")
	}
	var selected ExportPlan
	for _, candidate := range plan.Exports {
		if candidate.Name == export {
			selected = candidate
			break
		}
	}
	spec, err := selected.decodedSpec()
	if err != nil {
		return "", "", err
	}
	filename := export + spec.FileExtension()
	read := func(path string, limit int64) ([]byte, error) {
		held, err := heldfile.OpenContext(ctx, path, heldfile.Options{Label: "release-export-push", MaxBytes: limit})
		if err != nil {
			return nil, classifyContext(ctx, e.Wrap(e.CodeVerifyFailed, err, "opening signed export"))
		}
		raw, readErr := held.ReadAllContext(ctx, limit)
		closeErr := held.Close()
		if readErr != nil {
			return nil, classifyContext(ctx, e.Wrap(e.CodeVerifyFailed, readErr, "reading signed export"))
		}
		if closeErr != nil {
			return nil, e.Wrap(e.CodeVerifyFailed, closeErr, "closing signed export")
		}
		if len(raw) == 0 {
			return nil, e.New(e.CodeVerifyFailed, "signed export input is empty")
		}
		return raw, nil
	}
	file, err := read(filepath.Join(dir, filename), 16<<20)
	if err != nil {
		return "", "", err
	}
	bundle, err := read(filepath.Join(dir, filename+".sigstore.json"), exportprofile.MaxBundleBytes)
	if err != nil {
		return "", "", err
	}
	publication := plan.Environment.Publication
	repository, err := releaseExportRepository(publication.RepositoryPrefix, export)
	if err != nil {
		return "", "", err
	}
	target := Target{Kind: TargetOCI, Ref: repository, CredentialRef: publication.CredentialRef, Anonymous: publication.Anonymous, PlainHTTP: publication.PlainHTTP}
	if target.CredentialRef != "" && (os.Getenv("NVKR_REGISTRY_USER") == "" || os.Getenv("NVKR_CREDENTIAL") == "") {
		return "", "", e.New(e.CodeTrustPolicyMissing, "release export publication requires its configured username and credential")
	}
	options, err := releaseExportRegistryOptions(target)
	if err != nil {
		return "", "", err
	}
	if _, _, err := admitGitHubPublicationRepository(ctx, target, publication.AllowPublicPackages, admit); err != nil {
		return "", "", err
	}

	subject, err := delivery.DescribeDocumentArtifact(file, spec.MediaType())
	if err != nil {
		return "", "", err
	}
	fileRef, err := delivery.PushDocumentArtifact(ctx, target.Ref, spec.MediaType(), file, options)
	if err != nil {
		return "", "", err
	}
	bundleRef, err := delivery.PushDocumentArtifactWithSubject(ctx, target.Ref, sbom.BundleMediaType, bundle, &subject, options)
	if err != nil {
		return "", "", err
	}
	if summary := os.Getenv("GITHUB_STEP_SUMMARY"); summary != "" {
		if err := appendGitHubSummary(summary, "oci://"+fileRef+"\noci://"+bundleRef+"\n"); err != nil {
			return "", "", e.Wrap(e.CodeUnavailable, err, "writing export push summary")
		}
	}
	return "oci://" + fileRef, "oci://" + bundleRef, nil
}

func releaseExportRegistryOptions(target Target) (delivery.RegistryOptions, error) {
	if target.CredentialRef != "" && (os.Getenv("NVKR_REGISTRY_USER") == "" || os.Getenv("NVKR_CREDENTIAL") == "") {
		return delivery.RegistryOptions{}, e.New(e.CodeTrustPolicyMissing, "release export publication requires its configured username and credential")
	}
	options := stagedRegistryOptions(target)
	repository, err := name.NewRepository(target.Ref, name.StrictValidation)
	if err != nil {
		return delivery.RegistryOptions{}, e.Wrap(e.CodeInvalidCatalog, err, "parsing export repository")
	}
	options.Authority = &delivery.RegistryAuthority{RegistryHost: repository.RegistryStr(), Repositories: []string{target.Ref}}
	options.IsolatedTransport = !target.PlainHTTP
	switch repository.RegistryStr() {
	case "ghcr.io":
		options.Authority.TokenEndpoint = "https://ghcr.io/token"
	case "registry.gitlab.com":
		options.Authority.TokenEndpoint = "https://gitlab.com/jwt/auth"
	}

	return options, options.Validate()
}
