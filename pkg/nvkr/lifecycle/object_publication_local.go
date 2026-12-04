// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/factory"
)

// Run-time access to a local publication profile's loopback object store. The
// operator supplies a temporary identity and the endpoint's CA; neither enters
// the Environment, Plan or any record.
const (
	LocalS3AccessKeyIDVariable     = "NVKR_LOCAL_S3_ACCESS_KEY_ID"
	LocalS3SecretAccessKeyVariable = "NVKR_LOCAL_S3_SECRET_ACCESS_KEY"
	LocalS3SessionTokenVariable    = "NVKR_LOCAL_S3_SESSION_TOKEN"
	LocalS3ExpirationVariable      = "NVKR_LOCAL_S3_EXPIRATION"
	LocalS3CAFileVariable          = "NVKR_LOCAL_S3_CA_FILE"
)

const maxLocalS3CABytes = 1 << 20

type localObjectAccess struct {
	credentials aws.Credentials
	roots       *x509.CertPool
}

// admitLocalObjectAccess reads the operator's run-time S3 identity and CA
// before any build, registry or object work.
func admitLocalObjectAccess(lookup func(string) string) (localObjectAccess, error) {
	credentials := aws.Credentials{AccessKeyID: lookup(LocalS3AccessKeyIDVariable), SecretAccessKey: lookup(LocalS3SecretAccessKeyVariable),
		SessionToken: lookup(LocalS3SessionTokenVariable), CanExpire: true}
	expires, err := time.Parse(time.RFC3339, lookup(LocalS3ExpirationVariable))
	if credentials.AccessKeyID == "" || credentials.SecretAccessKey == "" || credentials.SessionToken == "" || err != nil {
		return localObjectAccess{}, e.New(e.CodeTrustPolicyMissing, "local object publication requires a temporary S3 identity in %s, %s, %s and an RFC 3339 %s",
			LocalS3AccessKeyIDVariable, LocalS3SecretAccessKeyVariable, LocalS3SessionTokenVariable, LocalS3ExpirationVariable)
	}
	if !expires.After(time.Now()) {
		// Refuse before any build or registry work rather than at the copy.
		return localObjectAccess{}, e.New(e.CodeTrustPolicyMissing, "the temporary S3 identity in %s has already expired", LocalS3ExpirationVariable)
	}
	credentials.Expires = expires
	path := lookup(LocalS3CAFileVariable)
	if !filepath.IsAbs(path) {
		return localObjectAccess{}, e.New(e.CodeTrustPolicyMissing, "local object publication requires %s to name the endpoint's CA by absolute path", LocalS3CAFileVariable)
	}
	file, err := os.Open(path)
	if err != nil {
		return localObjectAccess{}, e.Wrap(e.CodeTrustPolicyMissing, err, "reading %s", LocalS3CAFileVariable)
	}
	raw, readErr := io.ReadAll(io.LimitReader(file, maxLocalS3CABytes+1))
	if err := errors.Join(readErr, file.Close()); err != nil {
		return localObjectAccess{}, e.Wrap(e.CodeTrustPolicyMissing, err, "reading %s", LocalS3CAFileVariable)
	}
	roots := x509.NewCertPool()
	if len(raw) > maxLocalS3CABytes || !roots.AppendCertsFromPEM(raw) {
		return localObjectAccess{}, e.New(e.CodeTrustPolicyMissing, "%s must name a PEM CA certificate", LocalS3CAFileVariable)
	}
	return localObjectAccess{credentials: credentials, roots: roots}, nil
}

// localPublicationPolicy is the only policy a local profile Run authenticates
// its own publication under: the local lane and the profile's fixed key.
func localPublicationPolicy(plan *factory.Plan, scope string) VerificationPolicy {
	return VerificationPolicy{Lane: LaneLocalExecution, Scope: scope, PublicKey: plan.Environment.LocalPublication.PublicKey,
		KeyIdentity: definition.LocalKeyIdentity, IdentityRegexp: plan.Environment.Signing.Identity, Issuer: plan.Environment.Signing.Issuer,
		MinimumDiskEvidence: DiskEvidenceBuildProvenance}
}

// localObjectPublication copies one local profile Run's complete original
// closure to its loopback destination. It joins the same exact-input and
// original-proof checks as the hosted executor; only the run context, the
// credential source and the trust lane differ.
func localObjectPublication(access localObjectAccess, stdout io.Writer) func(context.Context, *factory.Plan, factory.Node, string) error {
	return func(ctx context.Context, plan *factory.Plan, node factory.Node, workspace string) (resultErr error) {
		if factory.IsBootPublicationNode(plan, node.ID) {
			return localBootPhase(ctx, plan, node, workspace, access, stdout)
		}
		destination, _, err := factory.ObjectPublicationForNode(plan, node.ID)
		if err != nil {
			return err
		}
		limits := destination.EffectiveTransfer()
		ctx, cancel := context.WithTimeout(ctx, time.Duration(limits.OperationTimeoutSeconds)*time.Second)
		defer cancel()
		invocation, err := factory.LocalRunInvocation(plan)
		if err != nil {
			return err
		}
		signing, registry, err := factory.ObjectPublicationSourceOptions(ctx, workspace, plan, node.ID)
		if err != nil {
			return err
		}
		reference, err := factory.ObjectPublicationSourceReference(ctx, workspace, plan, node.ID)
		if err != nil {
			return err
		}
		record, err := factory.ObjectPublicationRecordPath(plan, workspace, node.ID)
		if err != nil {
			return err
		}
		expectation, err := PrepareExactInputs(plan.Definition, plan.Environment, plan)
		if err != nil {
			return err
		}
		consumer, err := NewConsumer(ConsumerOptions{CosignBinary: signing.Binary, CosignDigest: signing.BinaryDigest,
			Credential: signing.Credential, Registry: registry})
		if err != nil {
			return err
		}
		s3, credentials := destination.S3, access.credentials
		store, err := delivery.NewObjectStore(ctx, delivery.ObjectStoreOptions{Provider: destination.Provider, S3: delivery.S3ObjectStoreOptions{
			Region: s3.Region, Endpoint: s3.Endpoint, Bucket: s3.Bucket, Prefix: s3.Prefix, Addressing: s3.Addressing,
			ExpectedBucketOwner: s3.ExpectedBucketOwner, Credentials: &credentials, RootCAs: access.roots,
			OperationTimeout: time.Duration(limits.OperationTimeoutSeconds) * time.Second,
		}})
		if err != nil {
			return err
		}
		defer func() { resultErr = errors.Join(resultErr, store.Close()) }()
		locator, err := consumer.MirrorExactInputs(ctx, reference, localPublicationPolicy(plan, ScopeArtifactPublication), expectation, invocation, store,
			delivery.MirrorLimits{MaxObjectBytes: int64(limits.MaxObjectBytes), MaxTotalBytes: int64(limits.MaxTotalBytes), MaxObjects: int(limits.MaxObjects)})
		if err != nil {
			return err
		}
		raw, err := canonical.Marshal(locator)
		if err != nil {
			return err
		}
		if err := writeExclusiveRecord(record, raw, "object publication observation"); err != nil {
			return err
		}
		if stdout != nil {
			fmt.Fprintf(stdout, "Published original signed artifact closure: s3://%s/%s/%s\n", s3.Bucket, s3.Prefix, locator.Key)
		}
		return nil
	}
}

// localBootPhase runs one selective boot phase of a local profile Run with the
// same body as the hosted phase job. Only the invocation, the run-time access
// and the local-key policy differ; serving is anonymous.
func localBootPhase(ctx context.Context, plan *factory.Plan, node factory.Node, workspace string, access localObjectAccess, stdout io.Writer) error {
	request, final, err := factory.BootPhaseForNode(plan, node.ID)
	if err != nil {
		return err
	}
	destination := request.Destination
	if err := admitLocalBootServing(destination); err != nil {
		return err
	}
	invocation, err := factory.LocalRunInvocation(plan)
	if err != nil {
		return err
	}
	sources, err := factory.BootPublicationSourcesFor(ctx, workspace, plan, node.ID)
	if err != nil {
		return err
	}
	publisher, err := NewConsumer(ConsumerOptions{CosignBinary: sources.Signing.Binary, CosignDigest: sources.Signing.BinaryDigest,
		Credential: sources.Signing.Credential, Registry: sources.Registry})
	if err != nil {
		return err
	}
	s3, credentials := destination.S3, access.credentials
	phase := bootPhaseAccess{invocation: invocation, store: delivery.S3ObjectStoreOptions{
		Region: s3.Region, Endpoint: s3.Endpoint, Bucket: s3.Bucket, Prefix: s3.Prefix, Addressing: s3.Addressing,
		ExpectedBucketOwner: s3.ExpectedBucketOwner, Credentials: &credentials, RootCAs: access.roots,
		OperationTimeout: time.Duration(destination.EffectiveTransfer().OperationTimeoutSeconds) * time.Second,
	}}
	return runBootPhase(ctx, plan, request, final, phase, sources, publisher, localPublicationPolicy(plan, ScopeSelectedBootArtifacts), stdout)
}

// finalizeLocalReferenceRelease completes a per-output local profile Run the
// way hosted finalization completes its own: from the authenticated reference
// release and its selective boot inventory locators, not producer workspaces.
func finalizeLocalReferenceRelease(ctx context.Context, recordPath string, run *Run, plan *factory.Plan, result localExecutionResult,
	deps localExecutionDependencies,
) (*Run, error) {
	fail := func(err error, message string) (*Run, error) {
		return recordRunFailure(ctx, recordPath, run, closeLocalExecutionResult(result, err), message)
	}
	release, ok := result.(interface {
		ReferenceRelease(context.Context) ([]delivery.Output, []factory.BootInventoryLocator, error)
	})
	if !ok {
		return fail(e.New(e.CodeEngineCapability, "per-output local execution requires its reference release"), "recording failed run attempt")
	}
	observed, inventories, err := release.ReferenceRelease(ctx)
	if err != nil {
		return fail(err, "authenticating local reference release")
	}
	bound, err := bindObserved(run, observed)
	if err != nil {
		return fail(err, "binding local reference release")
	}
	if bound, err = bindReleaseContent(plan, bound); err != nil {
		return fail(err, "binding local reference release content")
	}
	bound.BootInventories = inventories
	if err := result.Close(); err != nil {
		return recordRunFailure(ctx, recordPath, run, err, "recording failed run attempt")
	}
	if _, err := deps.writeRecordState(ctx, recordPath, bound); err != nil {
		return nil, err
	}
	return bound, nil
}

// admitLocalBootServing keeps a local phase to anonymous readers: no reader
// secret exists outside a generated GitHub job. Environment admission refuses
// the same shapes; the phase repeats the check at its own boundary.
func admitLocalBootServing(destination definition.ObjectStoreDestination) error {
	if destination.Serving == nil || destination.Serving.ReaderMode != "anonymous" {
		return e.New(e.CodeEngineCapability, "local selective boot publication serves anonymous readers only")
	}
	return nil
}
