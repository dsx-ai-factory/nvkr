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
	"os"
	"runtime"
	"strings"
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
	verified, err := consumer.VerifyBootSelection(t.Context(), publication.Inventory, verification, options, anonymous)
	if err != nil {
		t.Fatal(err)
	}
	description, err := verified.Description()
	if err != nil || len(description.Assets) != 2 || description.ContentSubject != membership.contentSubject || description.Inventory != publication.Inventory {
		t.Fatalf("S3-only verification widened or changed the selected result: %v", err)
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
	completion, err := consumer.VerifyBootSelection(t.Context(), publication.Inventory, verification, options, anonymous)
	assertCode(t, err, e.CodeVerifyFailed)
	if completion != nil {
		t.Fatal("tampered payload issued a selected receipt")
	}
}
