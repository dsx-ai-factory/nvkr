// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

// TestBootSelectionAgainstS3Service runs the exported selective-boot
// preparation, publication and S3-only verification against a real
// S3-compatible service whose bucket serves anonymous reads.
// scripts/boot-s3-harness.sh starts a throwaway service and sets the
// environment; without it the test skips. Trust and OCI acquisition use the
// private replay adapters of TestBootS3OnlySelectedProofRoundTrip, so this
// exercises the store, the serving path and their wire behavior only.
func TestBootSelectionAgainstS3Service(t *testing.T) {
	endpoint := os.Getenv("NVKR_TEST_BOOT_S3_ENDPOINT")
	if endpoint == "" {
		t.Skip("needs the service started by scripts/boot-s3-harness.sh")
	}
	authority, err := os.ReadFile(os.Getenv("NVKR_TEST_BOOT_S3_CA"))
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(authority) {
		t.Fatal("harness CA is not PEM")
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.TLSClientConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
	// Proxy sees every request on this transport and the store's clones of it,
	// and records those for the watched path; it never proxies. HTTP/2 would bypass it
	// after the first request, so this test speaks HTTP/1.1.
	transport.ForceAttemptHTTP2, transport.TLSNextProto = false, map[string]func(string, *tls.Conn) http.RoundTripper{}
	var watch struct {
		sync.Mutex
		suffix   string
		requests []*http.Request
	}
	transport.Proxy = func(request *http.Request) (*url.URL, error) {
		watch.Lock()
		defer watch.Unlock()
		if watch.suffix != "" && strings.HasSuffix(request.URL.Path, watch.suffix) {
			watch.requests = append(watch.requests, request)
		}
		return nil, nil
	}
	originalTransport := http.DefaultTransport
	http.DefaultTransport = transport
	t.Cleanup(func() { http.DefaultTransport = originalTransport })

	bucket := os.Getenv("NVKR_TEST_BOOT_S3_BUCKET")
	// Each runner publishes its own architecture's disk and imager. A fresh
	// prefix keeps repeated runs against one service independent.
	platform := "linux/" + runtime.GOARCH
	f := newBootMembershipFixture(t, bootFixtureOn(platform), bootFixtureServedFrom(endpoint, bucket, fmt.Sprintf("boot-%d", time.Now().UnixNano())))
	if f.expected.Selection.Disks[0].Platform != platform || f.expected.Selection.Imagers[0].Platform != platform {
		t.Fatal("fixture did not select the runner architecture")
	}
	f.setAggregateSigningAttempt(t, "4", false)
	destination := *f.expected.Destination.S3
	// The production client requires a temporary-session shape; the harness
	// service ignores the token and authenticates the fixed test key pair.
	writer := aws.Credentials{AccessKeyID: os.Getenv("NVKR_TEST_BOOT_S3_ACCESS_KEY"), SecretAccessKey: os.Getenv("NVKR_TEST_BOOT_S3_SECRET_KEY"),
		SessionToken: "harness-session", CanExpire: true, Expires: time.Now().Add(time.Hour)}
	options := delivery.S3ObjectStoreOptions{Region: destination.Region, Endpoint: destination.Endpoint, Bucket: destination.Bucket, Prefix: destination.Prefix,
		ExpectedBucketOwner: destination.ExpectedBucketOwner, Addressing: destination.Addressing, Credentials: &writer,
		OperationTimeout: time.Duration(f.expected.Destination.EffectiveTransfer().OperationTimeoutSeconds) * time.Second}

	membership, err := authenticateBootMembership(t.Context(), f.expected, f.expectation, f.policy, f.verifier, f.read(t))
	if err != nil {
		t.Fatal(err)
	}
	references := map[string]string{}
	for _, use := range membership.uses {
		references[use.Binding.Output] = use.Binding.Publication
	}
	replay := newBootReplayVerifier(t, f)
	replay.allowDiscovery = true
	consumer := &Consumer{verifier: replay, inspection: InspectionOptions{WorkspaceRoot: t.TempDir()},
		materialize: func(ctx context.Context, reference string) (*delivery.Publication, error) {
			return delivery.OpenPublication(ctx, f.sources[reference], referenceDigest(reference))
		}, bootMetadata: f.read(t),
		bootTrust: func(ctx context.Context, work func(context.Context) error) error { return work(ctx) },
	}
	anonymous := delivery.BootReaderCredential{}
	prepared, err := consumer.WithPreparedBootAssets(t.Context(), f.expectation, "boot", references, f.expected.Invocation, f.policy, options, anonymous,
		func(context.Context, *PreparedBootAssets) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	verification := BootVerification{Reference: f.expected.RootReference, Invocation: f.expected.Invocation, Destination: "boot", Policy: f.policy, Expectation: f.expectation}
	published, err := consumer.PublishBootSelection(t.Context(), prepared, verification, options, anonymous)
	if err != nil {
		t.Fatal(err)
	}
	publication, err := published.Description()
	if err != nil {
		t.Fatal(err)
	}

	replay.allowDiscovery = false
	consumer.bootMetadata = func(context.Context, string, []string) (*delivery.SelectedMetadata, error) {
		t.Fatal("S3-only consumer reached original registry controls")
		return nil, nil
	}
	consumer.materialize = func(context.Context, string) (*delivery.Publication, error) {
		t.Fatal("S3-only consumer opened an original publication layout")
		return nil, nil
	}
	verified, err := consumer.VerifyBootSelection(t.Context(), publication.Inventory, verification, options, anonymous)
	if err != nil {
		t.Fatal(err)
	}
	description, err := verified.Description()
	if err != nil || len(description.Assets) != len(membership.uses) || description.ContentSubject != membership.contentSubject || description.Inventory != publication.Inventory {
		t.Fatalf("S3-only verification widened or changed the selected result: %v", err)
	}
	// Each authenticated member is returned exactly once with its own binding, bytes and URL.
	expected := map[delivery.BootAssetBinding]string{}
	for _, use := range membership.uses {
		expected[use.Binding] = use.URL
	}
	for _, asset := range description.Assets {
		url, ok := expected[asset.Binding]
		if !ok || asset.URL != url || asset.Object.SHA256 != asset.Binding.SHA256 || asset.Object.Size != asset.Binding.Size {
			t.Fatalf("verified asset %+v is not exactly one authenticated selected member", asset.Binding)
		}
		delete(expected, asset.Binding)
	}
	if len(expected) != 0 {
		t.Fatalf("verification omitted selected members %+v", expected)
	}
	// A reader with no credentials receives each exact selected payload.
	reader := &http.Client{Transport: transport, Timeout: time.Minute}
	for _, asset := range description.Assets {
		response, err := reader.Get(asset.URL)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := io.ReadAll(response.Body)
		_ = response.Body.Close()
		sum := sha256.Sum256(raw)
		if err != nil || response.StatusCode != http.StatusOK || "sha256:"+hex.EncodeToString(sum[:]) != asset.Object.SHA256 {
			t.Fatalf("anonymous read of %s failed: status %d, %v", asset.URL, response.StatusCode, err)
		}
	}

	// Replace one selected payload with same-size bytes. The pinned S3 read
	// must refuse it before any receipt.
	tampered := description.Assets[0].Object
	client := s3.New(s3.Options{Region: options.Region, BaseEndpoint: aws.String(endpoint), UsePathStyle: true, HTTPClient: reader,
		Credentials: credentials.NewStaticCredentialsProvider(writer.AccessKeyID, writer.SecretAccessKey, "")})
	if _, err := client.PutObject(t.Context(), &s3.PutObjectInput{Bucket: aws.String(bucket), Key: aws.String(options.Prefix + "/" + tampered.Key),
		Body: bytes.NewReader([]byte(strings.Repeat("x", int(tampered.Size))))}); err != nil {
		t.Fatal(err)
	}
	watch.Lock()
	watch.suffix = "/" + options.Prefix + "/" + tampered.Key
	watch.Unlock()
	completion, err := consumer.VerifyBootSelection(t.Context(), publication.Inventory, verification, options, anonymous)
	assertCode(t, err, e.CodeVerifyFailed)
	if completion != nil {
		t.Fatal("tampered payload issued a selected receipt")
	}
	// Credit the refusal to the pinned read: verification asked S3 for the
	// published pin only, and that exact pinned read alone is now refused.
	watch.Lock()
	var seen []string
	pinned := len(watch.requests) > 0
	for _, request := range watch.requests {
		ifMatch, version := request.Header.Get("If-Match"), request.URL.Query().Get("versionId")
		seen = append(seen, fmt.Sprintf("%s %s if-match=%q versionId=%q", request.Method, request.URL.Path, ifMatch, version))
		pinned = pinned && request.Method == http.MethodGet &&
			(tampered.VersionID != "" && version == tampered.VersionID || tampered.VersionID == "" && ifMatch == tampered.ETag)
	}
	watch.Unlock()
	if !pinned {
		t.Fatalf("verification read the replaced object other than by its published pin: %v", seen)
	}
	t.Logf("requests for the replaced object: %v", seen)
	store, err := delivery.NewObjectStore(t.Context(), delivery.ObjectStoreOptions{Provider: "s3", S3: options})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	body, err := store.OpenPinned(t.Context(), tampered)
	if body != nil {
		_ = body.Close()
	}
	// The service rejects the stale pin itself (412 Precondition Failed); the
	// store reports that without falling back to the current object.
	assertCode(t, err, e.CodeUnavailable)
	if !strings.Contains(err.Error(), "S3 status 412") {
		t.Fatalf("pinned read was not refused by the pin precondition: %v", err)
	}
}
