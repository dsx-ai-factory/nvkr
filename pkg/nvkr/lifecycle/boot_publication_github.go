// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"time"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/factory"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/provenance"
)

// admitGitHubObjectHost admits only the hosted Linux GitHub execution that
// generated object-store jobs are compiled for.
func admitGitHubObjectHost(lookup func(string) string) error {
	if runtime.GOOS != "linux" || lookup("GITHUB_ACTIONS") != "true" || lookup("GITHUB_SERVER_URL") != "https://github.com" {
		return e.New(e.CodeEngineCapability, "generated object publication requires the admitted Linux GitHub execution")
	}
	return nil
}

// bootPhaseAccess is the runtime access of one boot phase job: its own GitHub
// invocation, a fresh S3 session description and the serving reader. Values
// come from that job's environment and never enter records.
type bootPhaseAccess struct {
	invocation string
	store      delivery.S3ObjectStoreOptions
	reader     delivery.BootReaderCredential
}

func admitBootPhaseAccess(plan *factory.Plan, destination definition.ObjectStoreDestination, lookup func(string) string, client *http.Client) (bootPhaseAccess, error) {
	now := time.Now().UTC()
	run, err := provenance.NewGitHubRunContext(lookup, now, now)
	if err != nil {
		return bootPhaseAccess{}, err
	}
	identity, err := regexp.Compile(plan.Environment.Signing.Identity)
	if err != nil || !identity.MatchString(run.BuilderID()) {
		return bootPhaseAccess{}, e.New(e.CodeUntrustedSigner, "boot publication workflow differs from the planned signing identity")
	}
	role := lookup("NVKR_S3_ROLE_ARN")
	if role == "" {
		return bootPhaseAccess{}, e.New(e.CodeTrustPolicyMissing, "boot publication workload role reference is empty")
	}
	var reader delivery.BootReaderCredential
	if destination.Serving.ReaderMode != "anonymous" {
		reader = delivery.BootReaderCredential{Ref: destination.Serving.CredentialRef, Bearer: lookup(factory.BootReaderTokenEnv)}
		if reader.Bearer == "" {
			return bootPhaseAccess{}, e.New(e.CodeTrustPolicyMissing, "boot serving reader token is empty")
		}
	}
	s3 := destination.S3
	owner, err := expectedBucketOwner(s3, lookup)
	if err != nil {
		return bootPhaseAccess{}, err
	}
	return bootPhaseAccess{invocation: run.InvocationID(), reader: reader, store: delivery.S3ObjectStoreOptions{
		Region: s3.Region, Endpoint: s3.Endpoint, Bucket: s3.Bucket, Prefix: s3.Prefix, Addressing: s3.Addressing,
		ExpectedBucketOwner: owner, RoleARN: role, SessionName: "nvkr-" + lookup("GITHUB_RUN_ID") + "-" + lookup("GITHUB_RUN_ATTEMPT"),
		OperationTimeout: time.Duration(destination.EffectiveTransfer().OperationTimeoutSeconds) * time.Second,
		TokenSource:      func(ctx context.Context) ([]byte, error) { return objectGitHubToken(ctx, client, lookup) },
	}}, nil
}

// ExecuteGitHubBootPublication runs one compiled selective boot phase in its own
// generated job. Preparation copies selected raw bytes before aggregate
// assembly; the final phase runs after aggregate signing and verification.
// Factory owns admission and reporting; lifecycle owns every authentication.
func ExecuteGitHubBootPublication(ctx context.Context, plan *factory.Plan, nodeID, generatorVersion string, options factory.GitHubStepOptions) error {
	if ctx == nil || plan == nil || plan.GeneratorVersion != generatorVersion {
		return e.New(e.CodePipelineDrift, "boot publication requires its exact generated Plan")
	}
	return factory.RunGitHubBootPublicationNode(ctx, plan, nodeID, options, func(ctx context.Context, plan *factory.Plan, node factory.Node, options factory.GitHubStepOptions) error {
		if err := admitGitHubObjectHost(os.Getenv); err != nil {
			return err
		}
		base, ok := http.DefaultTransport.(*http.Transport)
		if !ok {
			return e.New(e.CodeEngineCapability, "boot publication requires an owned HTTP transport")
		}
		transport := base.Clone()
		defer transport.CloseIdleConnections()
		client := &http.Client{Transport: transport, Timeout: 30 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		return runGitHubBootPhase(ctx, plan, node.ID, os.Getenv, client, options.Stdout, nil)
	})
}

// bootPhasePublisher is the lifecycle owner of both phases; *Consumer is the
// production implementation.
type bootPhasePublisher interface {
	WithPreparedBootAssets(context.Context, *BootInputExpectation, string, map[string]string, string, VerificationPolicy,
		delivery.S3ObjectStoreOptions, delivery.BootReaderCredential, func(context.Context, *PreparedBootAssets) error) (PreparedBootDescription, error)
	PublishBootSelection(context.Context, PreparedBootDescription, BootVerification, delivery.S3ObjectStoreOptions,
		delivery.BootReaderCredential) (*SelectedBootReceipt, error)
}

// runGitHubBootPhase is the phase body behind ExecuteGitHubBootPublication.
// newPublisher is a test seam; nil selects the production consumer.
func runGitHubBootPhase(ctx context.Context, plan *factory.Plan, nodeID string, lookup func(string) string, client *http.Client, stdout io.Writer,
	newPublisher func(factory.BootPublicationSources) (bootPhasePublisher, error),
) error {
	request, final, err := factory.BootPhaseForNode(plan, nodeID)
	if err != nil {
		return err
	}
	destination := request.Destination
	access, err := admitBootPhaseAccess(plan, destination, lookup, client)
	if err != nil {
		return err
	}
	sources, err := factory.BootPublicationSourcesFor(ctx, filepath.Join(".nvkr", "factory"), plan, nodeID)
	if err != nil {
		return err
	}
	if newPublisher == nil {
		newPublisher = func(sources factory.BootPublicationSources) (bootPhasePublisher, error) {
			return NewConsumer(ConsumerOptions{CosignBinary: sources.Signing.Binary, CosignDigest: sources.Signing.BinaryDigest,
				Credential: sources.Signing.Credential, Registry: sources.Registry})
		}
	}
	publisher, err := newPublisher(sources)
	if err != nil {
		return err
	}
	return executeBootPhase(ctx, plan, request, final, access, sources, publisher, stdout)
}

// executeBootPhase runs one admitted phase over its projected carriers and
// writes that phase's single record. The preparation record is the next
// phase's input; the final record is the Run's inventory locator.
func executeBootPhase(ctx context.Context, plan *factory.Plan, request delivery.BootPhaseRequest, final bool, access bootPhaseAccess,
	sources factory.BootPublicationSources, publisher bootPhasePublisher, stdout io.Writer,
) error {
	policy := VerificationPolicy{Lane: LanePipeline, Scope: ScopeSelectedBootArtifacts, IdentityRegexp: sources.Signing.Identity,
		Issuer: sources.Signing.Issuer, MinimumDiskEvidence: DiskEvidenceBuildProvenance}
	return runBootPhase(ctx, plan, request, final, access, sources, publisher, policy, stdout)
}

// runBootPhase is the provider-independent phase body; the caller selects the
// only policy its route may authenticate under.
func runBootPhase(ctx context.Context, plan *factory.Plan, request delivery.BootPhaseRequest, final bool, access bootPhaseAccess,
	sources factory.BootPublicationSources, publisher bootPhasePublisher, policy VerificationPolicy, stdout io.Writer,
) error {
	destination := request.Destination
	expectation, err := PrepareBootInputs(plan)
	if err != nil {
		return err
	}
	if !final {
		prepared, err := publisher.WithPreparedBootAssets(ctx, expectation, destination.Name, sources.Outputs, access.invocation, policy,
			access.store, access.reader, func(context.Context, *PreparedBootAssets) error { return nil })
		if err != nil {
			return err
		}
		if err := writeBootPhaseRecord(sources.Record, prepared); err != nil {
			return err
		}
		if stdout != nil {
			fmt.Fprintf(stdout, "Prepared %d selected boot assets for destination %s\n", len(prepared.Assets), destination.Name)
		}
		return nil
	}
	var prepared PreparedBootDescription
	if err := canonical.UnmarshalExact(bytes.TrimSuffix(sources.Preparation, []byte{'\n'}), &prepared); err != nil {
		return e.Wrap(e.CodeVerifyFailed, err, "decoding preliminary boot description")
	}
	// The aggregate is this GitHub run's, from this or an earlier attempt.
	if err := factory.ValidatePublicationInvocation(sources.Invocation, access.invocation); err != nil {
		return err
	}
	receipt, err := publisher.PublishBootSelection(ctx, prepared, BootVerification{Reference: sources.Release, Invocation: sources.Invocation,
		Destination: destination.Name, Policy: policy, Expectation: expectation}, access.store, access.reader)
	if err != nil {
		var inventory *delivery.BootInventoryError
		if errors.As(err, &inventory) && stdout != nil {
			// Descriptive only: an operator retry must reauthenticate every object.
			attempt := inventory.Attempt
			fmt.Fprintf(stdout, "Attempted selective boot inventory: s3://%s/%s/%s sha256=%s size=%d versionId=%q etag=%q\n",
				destination.S3.Bucket, destination.S3.Prefix, attempt.Key, attempt.SHA256, attempt.Size, attempt.VersionID, attempt.ETag)
		}
		return err
	}
	description, err := receipt.Description()
	if err != nil {
		return err
	}
	// The record is a transport locator; Run success still requires this job
	// and every other provider job to have succeeded.
	inventory := description.Inventory
	locator := factory.BootInventoryLocator{Destination: destination.Name, Key: inventory.Key, SHA256: inventory.SHA256,
		MediaType: inventory.MediaType, Size: inventory.Size, VersionID: inventory.VersionID, ETag: inventory.ETag}
	if err := writeBootPhaseRecord(sources.Record, locator); err != nil {
		return err
	}
	if stdout != nil {
		fmt.Fprintf(stdout, "Published selective boot inventory: s3://%s/%s/%s\n", destination.S3.Bucket, destination.S3.Prefix, description.Inventory.Key)
	}
	return nil
}

func writeBootPhaseRecord(path string, value any) error {
	raw, err := canonical.Marshal(value)
	if err != nil {
		return err
	}
	return writeExclusiveRecord(path, raw, "boot phase record")
}

// writeExclusiveRecord creates one generated job's 0600 output record and
// syncs it; an existing record is never replaced.
func writeExclusiveRecord(path string, raw []byte, what string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return e.Wrap(e.CodeImmutableViolation, err, "creating %s directory", what)
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return e.Wrap(e.CodeImmutableViolation, err, "creating %s", what)
	}
	_, writeErr := file.Write(raw)
	if err := errors.Join(writeErr, file.Sync(), file.Close()); err != nil {
		return e.Wrap(e.CodeImmutableViolation, err, "recording %s", what)
	}
	return nil
}
