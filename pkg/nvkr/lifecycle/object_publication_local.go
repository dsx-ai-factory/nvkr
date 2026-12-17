// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/factory"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/progress"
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

// localObjectCleanup is the store's cleanup allowance after its operation
// timeout; delivery requires the identity to outlive both.
const localObjectCleanup = time.Minute

type localObjectAccess struct {
	credentials aws.Credentials
	roots       *x509.CertPool
}

// localObjectLifetime is the longest any of the Plan's object copies may need
// its identity: one destination's operation timeout plus the store's cleanup.
func localObjectLifetime(plan *factory.Plan) time.Duration {
	longest := time.Duration(0)
	for _, destination := range plan.Environment.Publication.ObjectStores {
		longest = max(longest, time.Duration(destination.EffectiveTransfer().OperationTimeoutSeconds)*time.Second)
	}
	return longest + localObjectCleanup
}

// admitLocalObjectAccess reads the operator's run-time S3 identity and CA
// before any build, registry or object work. The identity must outlive
// lifetime from now; the store checks again at the copy, after the build.
func admitLocalObjectAccess(lookup func(string) string, lifetime time.Duration) (localObjectAccess, error) {
	credentials := aws.Credentials{AccessKeyID: lookup(LocalS3AccessKeyIDVariable), SecretAccessKey: lookup(LocalS3SecretAccessKeyVariable),
		SessionToken: lookup(LocalS3SessionTokenVariable), CanExpire: true}
	expires, err := time.Parse(time.RFC3339, lookup(LocalS3ExpirationVariable))
	if credentials.AccessKeyID == "" || credentials.SecretAccessKey == "" || credentials.SessionToken == "" || err != nil {
		return localObjectAccess{}, e.New(e.CodeTrustPolicyMissing, "local object publication requires a temporary S3 identity in %s, %s, %s and an RFC 3339 %s",
			LocalS3AccessKeyIDVariable, LocalS3SecretAccessKeyVariable, LocalS3SessionTokenVariable, LocalS3ExpirationVariable)
	}
	if expires.Before(time.Now().Add(lifetime)) {
		// Refuse before any build or registry work rather than at the copy.
		return localObjectAccess{}, e.New(e.CodeTrustPolicyMissing, "the temporary S3 identity in %s must remain valid for %s, the copy's operation timeout and cleanup",
			LocalS3ExpirationVariable, lifetime)
	}
	credentials.Expires = expires
	path := lookup(LocalS3CAFileVariable)
	if !filepath.IsAbs(path) {
		return localObjectAccess{}, e.New(e.CodeTrustPolicyMissing, "local object publication requires %s to name the endpoint's CA by absolute path", LocalS3CAFileVariable)
	}
	// A FIFO or device would block or stream; only a regular file is opened.
	if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() {
		return localObjectAccess{}, e.New(e.CodeTrustPolicyMissing, "%s must name a regular PEM file", LocalS3CAFileVariable)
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

// probeLocalObjectEndpoints completes one bounded TLS handshake with each
// destination under the admitted CA before the attempt is reserved, so an
// unreachable endpoint or a CA mismatch is named before any build. It sends no
// S3 request; the copy still authenticates every response. A boot destination's
// distinct serving origin is probed under the same CA: early reachability and
// trust, not the availability of any asset it will serve.
func probeLocalObjectEndpoints(ctx context.Context, plan *factory.Plan, roots *x509.CertPool) error {
	for _, destination := range plan.Environment.Publication.ObjectStores {
		if err := probeLocalOrigin(ctx, destination.Name, "S3 endpoint", destination.S3.Endpoint, roots); err != nil {
			return err
		}
		if destination.Serving != nil && destination.Serving.Origin != destination.S3.Endpoint {
			if err := probeLocalOrigin(ctx, destination.Name, "boot serving origin", destination.Serving.Origin, roots); err != nil {
				return err
			}
		}
	}
	return nil
}

func probeLocalOrigin(ctx context.Context, name, role, origin string, roots *x509.CertPool) error {
	endpoint, err := url.Parse(origin)
	if err != nil || endpoint.Scheme != "https" || endpoint.Hostname() == "" {
		return e.New(e.CodeUsage, "local object destination %q requires an https %s", name, role)
	}
	address := endpoint.Host
	if endpoint.Port() == "" {
		address = net.JoinHostPort(endpoint.Hostname(), "443")
	}
	dialer := &tls.Dialer{NetDialer: &net.Dialer{}, Config: &tls.Config{RootCAs: roots, ServerName: endpoint.Hostname(), MinVersion: tls.VersionTLS12}}
	probe, cancel := context.WithTimeout(ctx, 10*time.Second)
	conn, err := dialer.DialContext(probe, "tcp", address)
	cancel()
	var untrusted *tls.CertificateVerificationError
	switch {
	case errors.As(err, &untrusted):
		return e.Wrap(e.CodeTrustPolicyMissing, err, "local %s %s is not trusted by the CA in %s", role, origin, LocalS3CAFileVariable)
	case err != nil && ctx.Err() != nil:
		// The Run itself was canceled; the origin did nothing.
		return e.Wrap(e.CodeTimeout, ctx.Err(), "local %s probe canceled", role)
	case err != nil:
		return e.Wrap(e.CodeUnavailable, err, "cannot reach local %s %s", role, origin)
	}
	if err := conn.Close(); err != nil {
		return e.Wrap(e.CodeUnavailable, err, "closing the probe of local %s %s", role, origin)
	}
	return nil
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
func localObjectPublication(access *localObjectAccess, stdout io.Writer) func(context.Context, *factory.Plan, factory.Node, string) error {
	return func(ctx context.Context, plan *factory.Plan, node factory.Node, workspace string) (resultErr error) {
		if access == nil || access.roots == nil {
			return e.New(e.CodeInternal, "local object publication access was not admitted")
		}
		if factory.IsBootPublicationNode(plan, node.ID) {
			return localBootPhase(ctx, plan, node, workspace, *access, stdout)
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
func finalizeLocalReferenceRelease(ctx context.Context, recordPath string, run *Run, plan *factory.Plan, result localExecutionResult, monitor *progress.Monitor,
	deps localExecutionDependencies,
) (*Run, error) {
	fail := func(err error, message string) (*Run, error) {
		return recordRunFailure(ctx, recordPath, run, closeLocalExecutionResult(result, err), message)
	}
	release, ok := result.(interface {
		ReferenceReleaseWithSubjects(context.Context) ([]delivery.Output, []factory.BootInventoryLocator, map[string][]delivery.BuildSubject, error)
	})
	if !ok {
		return fail(e.New(e.CodeEngineCapability, "per-output local execution requires its reference release"), "recording failed run attempt")
	}
	monitor.SetPhase("observation")
	observed, inventories, subjects, err := release.ReferenceReleaseWithSubjects(ctx)
	if err != nil {
		return fail(err, "authenticating local reference release")
	}
	monitor.SetPhase("finalization")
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
	if settled, err := deps.writeLocalRecords(ctx, recordPath, plan, bound, subjects, nil); err != nil {
		if settled {
			return nil, err
		}
		return recordRunFailure(ctx, recordPath, run, err, "recording failed run attempt")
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
