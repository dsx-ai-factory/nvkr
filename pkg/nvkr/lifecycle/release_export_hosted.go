// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/dsx-ai-factory/nvkr/internal/transportarchive"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/factory"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/provenance"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/releaseexport"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/releaseview"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/sign"
	"github.com/google/go-containerregistry/pkg/name"
)

type hostedExportSigner func(context.Context, string, string, string, string, sign.ReleaseExportStatement, []byte, string) ([]byte, error)

// SignHostedReleaseExport authenticates the exact Release and current GitHub
// invocation before filling and signing one captured export. No caller-supplied
// statement, facts or digest can authorize signing.
func SignHostedReleaseExport(ctx context.Context, definitionPath, environmentPath, planPath, export, reference, out string) error {
	return signHostedReleaseExport(ctx, definitionPath, environmentPath, planPath, export, reference, out, runtime.GOOS, NewConsumer, signReleaseExport)
}

func signHostedReleaseExport(ctx context.Context, definitionPath, environmentPath, planPath, export, reference, out, hostOS string, newConsumer func(ConsumerOptions) (*Consumer, error), signer hostedExportSigner) (resultErr error) {
	if err := releaseExportContextError(ctx); err != nil {
		return err
	}
	if hostOS != "linux" || os.Getenv("GITHUB_ACTIONS") != "true" || os.Getenv("GITHUB_SERVER_URL") != "https://github.com" {
		return e.New(e.CodeEngineCapability, "release export signing requires a Linux GitHub job")
	}
	ctx, cancel := context.WithTimeout(ctx, time.Hour)
	defer cancel()
	plan, err := factory.LoadPlanContext(ctx, planPath)
	if err != nil {
		return err
	}
	if err := factory.AdmitHostedReleaseExport(plan, export); err != nil {
		return err
	}
	if definitionPath != plan.DefinitionPath || environmentPath != plan.EnvironmentPath {
		return e.New(e.CodeUnverifiedRef, "hosted export input paths differ from Plan")
	}
	input, err := LoadDefinitionInput(ctx, definitionPath)
	if err != nil {
		return err
	}
	environment, err := LoadEnvironment(ctx, environmentPath)
	if err != nil {
		return err
	}
	expectation, err := PrepareInputExactInputs(input, environment, plan)
	if err != nil {
		return err
	}
	ref, err := name.NewDigest(reference, name.StrictValidation)
	if err != nil || ref.Name() != reference || ref.Repository.Name() != plan.Targets["release"].Ref {
		return e.New(e.CodeVerifyFailed, "export Release reference differs from the Plan repository")
	}
	var captured factory.ExportPlan
	for _, candidate := range plan.Exports {
		if candidate.Name == export {
			captured = candidate
		}
	}
	// Plan validation re-hashes both captures. Schema compilation also checks its
	// pinned bytes and owns dialect admission; the lock has no dialect field.
	spec, err := releaseexport.DecodeSpec(captured.Spec.Data)
	if err != nil {
		return err
	}
	if err := releaseexport.RequirePinnedSchema(spec); err != nil {
		return err
	}
	schema, err := releaseexport.CompileSchema(captured.Schema.Data, releaseexport.SchemaRef{Pin: captured.Schema.Pin, SHA256: captured.Schema.SHA256})
	if err != nil {
		return err
	}
	toolPath, toolDigest := "", ""
	for _, artifact := range plan.Graph.Artifacts {
		if artifact.ID == "tool/"+plan.Definition.CosignTool {
			toolPath = artifact.Path
		}
	}
	for _, node := range plan.Graph.Nodes {
		if node.ID == "tool/"+plan.Definition.CosignTool {
			toolDigest = node.ExecutableDigest
		}
	}
	if toolPath == "" || toolDigest == "" {
		return e.New(e.CodeEngineCapability, "hosted export has no pinned cosign executable")
	}
	now := time.Now().UTC()
	invocation, err := provenance.NewGitHubRunContext(os.Getenv, now, now)
	if err != nil {
		return err
	}
	identity, err := regexp.Compile(environment.Signing.Identity)
	if err != nil || !identity.MatchString(invocation.BuilderID()) {
		return e.New(e.CodeUntrustedSigner, "export workflow differs from the Plan signing identity")
	}
	options := ConsumerOptions{CosignBinary: toolPath, CosignDigest: toolDigest, Registry: delivery.RegistryOptions{Anonymous: plan.Targets["release"].Anonymous, PlainHTTP: plan.Targets["release"].PlainHTTP}}
	if plan.Targets["release"].CredentialRef != "" {
		user, password := os.Getenv("NVKR_REGISTRY_USER"), os.Getenv("NVKR_CREDENTIAL")
		if user == "" || password == "" {
			return e.New(e.CodeTrustPolicyMissing, "hosted export requires its configured registry reader")
		}
		options.Credential = sign.Credential{Registry: ref.RegistryStr(), Username: user, Password: password}
		options.Registry.Username, options.Registry.Password = user, password
	}
	consumer, err := newConsumer(options)
	if err != nil {
		return err
	}
	policy := VerificationPolicy{Lane: LanePipeline, Scope: ScopeArtifactPublication, IdentityRegexp: environment.Signing.Identity, Issuer: environment.Signing.Issuer}
	held, _, err := consumer.VerifyExactInputs(ctx, reference, policy, expectation)
	if err != nil {
		return err
	}
	defer func() { resultErr = errors.Join(resultErr, held.Close()) }()
	held.mu.RLock()
	publication, err := held.publication.Description(held.release.Subject)
	held.mu.RUnlock()
	if err != nil {
		return err
	}
	if err := factory.ValidatePublicationInvocation(publication.Metadata.InvocationID, invocation.InvocationID()); err != nil {
		return err
	}
	description, err := releaseview.Describe(publication, releaseview.Options{})
	if err != nil {
		return err
	}
	file, err := fillPreview(ctx, spec, schema, description)
	if err != nil {
		return err
	}
	statement := sign.ReleaseExportStatement{Type: "https://in-toto.io/Statement/v1", PredicateType: sign.ReleaseExportPredicateType,
		Subject:   []sign.ReleaseExportSubject{{Name: export + spec.FileExtension(), Digest: sign.ReleaseExportSHA256{SHA256: sign.ReleaseExportSubjectSHA256(file)}}},
		Predicate: sign.ReleaseExportPredicate{Release: reference, Run: strings.TrimSuffix(invocation.InvocationID(), "/attempts/"+os.Getenv("GITHUB_RUN_ATTEMPT")), Attempt: os.Getenv("GITHUB_RUN_ATTEMPT"), Spec: captured.Spec.SHA256, Schema: captured.Schema.SHA256}}
	if err := statement.Validate(); err != nil {
		return err
	}
	if out == "" {
		return e.New(e.CodeUsage, "hosted export requires an output directory")
	}
	if _, err := os.Lstat(out); err == nil {
		return e.New(e.CodeImmutableViolation, "export output already exists")
	} else if !os.IsNotExist(err) {
		return e.Wrap(e.CodeUnavailable, err, "inspect export output before signing")
	}
	// No output directory is created until verification and filling succeed.
	if err := os.MkdirAll(filepath.Dir(out), 0o700); err != nil {
		return e.Wrap(e.CodeUnavailable, err, "create export parent")
	}
	stage, err := os.MkdirTemp(filepath.Dir(out), ".nvkr-export-*")
	if err != nil {
		return e.Wrap(e.CodeUnavailable, err, "create fresh export directory")
	}
	defer func() { _ = os.RemoveAll(stage) }()
	bundle, err := signer(ctx, toolPath, toolDigest, environment.Signing.Identity, environment.Signing.Issuer, statement, file, stage)
	if err != nil {
		return err
	}
	for _, entry := range []struct {
		name string
		data []byte
	}{{export + spec.FileExtension(), file}, {export + spec.FileExtension() + ".sigstore.json", bundle}} {
		if err := writeReleaseExportStatement(ctx, filepath.Join(stage, entry.name), entry.data); err != nil {
			return err
		}
	}
	parent, err := os.Open(filepath.Dir(out))
	if err != nil {
		return e.Wrap(e.CodeUnavailable, err, "open export parent")
	}
	defer parent.Close()
	directory, err := os.Open(stage)
	if err != nil {
		return e.Wrap(e.CodeUnavailable, err, "open completed export directory")
	}
	syncErr := directory.Sync()
	closeErr := directory.Close()
	if syncErr == nil {
		syncErr = closeErr
	}
	if syncErr != nil {
		return e.Wrap(e.CodeUnavailable, syncErr, "sync completed export directory")
	}
	if err := releaseExportContextError(ctx); err != nil {
		return err
	}
	if err := transportarchive.PublishAtNoReplace(int(parent.Fd()), filepath.Base(stage), int(parent.Fd()), filepath.Base(out)); err != nil {
		return e.Wrap(e.CodeImmutableViolation, err, "publish fresh export directory")
	}
	if err := parent.Sync(); err != nil {
		return e.Wrap(e.CodeUnavailable, err, "export published but directory durability could not be confirmed")
	}
	return nil
}
