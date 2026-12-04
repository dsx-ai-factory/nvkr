// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"math/big"
	"net/http/httptest"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	nvkrerr "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/factory"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/sbom"
)

func TestLocalObjectAccessRequiresTemporaryIdentityAndCA(t *testing.T) {
	server := httptest.NewTLSServer(nil)
	server.Close()
	directory := t.TempDir()
	ca := filepath.Join(directory, "ca.pem")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	oversized := filepath.Join(directory, "oversized.pem")
	if err := os.WriteFile(oversized, append(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}), make([]byte, maxLocalS3CABytes)...), 0o600); err != nil {
		t.Fatal(err)
	}
	notCA := filepath.Join(directory, "not-ca.pem")
	if err := os.WriteFile(notCA, []byte("synthetic"), 0o600); err != nil {
		t.Fatal(err)
	}
	fifo := filepath.Join(directory, "ca.fifo")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	complete := map[string]string{LocalS3AccessKeyIDVariable: "SYNTHETICACCESS", LocalS3SecretAccessKeyVariable: "synthetic-secret",
		LocalS3SessionTokenVariable: "synthetic-token", LocalS3ExpirationVariable: time.Now().Add(time.Hour).UTC().Format(time.RFC3339), LocalS3CAFileVariable: ca}
	for _, tc := range []struct {
		name, key, value string
		code             nvkrerr.Code
	}{
		{"complete", "", "", ""},
		{"no access key", LocalS3AccessKeyIDVariable, "", nvkrerr.CodeTrustPolicyMissing},
		{"no secret", LocalS3SecretAccessKeyVariable, "", nvkrerr.CodeTrustPolicyMissing},
		{"static identity", LocalS3SessionTokenVariable, "", nvkrerr.CodeTrustPolicyMissing},
		{"no expiration", LocalS3ExpirationVariable, "", nvkrerr.CodeTrustPolicyMissing},
		{"unparsed expiration", LocalS3ExpirationVariable, "tomorrow", nvkrerr.CodeTrustPolicyMissing},
		{"expired identity", LocalS3ExpirationVariable, time.Now().Add(-time.Minute).UTC().Format(time.RFC3339), nvkrerr.CodeTrustPolicyMissing},
		// The default copy needs 1200 s plus 60 s of cleanup; 15 minutes cannot cover it.
		{"identity shorter than the copy", LocalS3ExpirationVariable, time.Now().Add(15 * time.Minute).UTC().Format(time.RFC3339), nvkrerr.CodeTrustPolicyMissing},
		{"oversized CA", LocalS3CAFileVariable, oversized, nvkrerr.CodeTrustPolicyMissing},
		{"no CA", LocalS3CAFileVariable, "", nvkrerr.CodeTrustPolicyMissing},
		{"relative CA", LocalS3CAFileVariable, "ca.pem", nvkrerr.CodeTrustPolicyMissing},
		{"missing CA", LocalS3CAFileVariable, filepath.Join(directory, "absent.pem"), nvkrerr.CodeTrustPolicyMissing},
		{"CA directory", LocalS3CAFileVariable, directory, nvkrerr.CodeTrustPolicyMissing},
		{"CA FIFO", LocalS3CAFileVariable, fifo, nvkrerr.CodeTrustPolicyMissing},
		{"not a certificate", LocalS3CAFileVariable, notCA, nvkrerr.CodeTrustPolicyMissing},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lookup := func(key string) string {
				if key == tc.key {
					return tc.value
				}
				return complete[key]
			}
			access, err := admitLocalObjectAccess(lookup, 1260*time.Second)
			if tc.code != "" {
				assertCode(t, err, tc.code)
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if access.roots == nil || !access.credentials.CanExpire || access.credentials.SessionToken != "synthetic-token" {
				t.Fatalf("admitted incomplete access: %+v", access.credentials)
			}
		})
	}
}

// The identity must outlive the longest destination's operation timeout plus
// the store's cleanup.
func TestLocalObjectLifetimeCoversTheLongestCopy(t *testing.T) {
	plan := localObjectTestPlan("https://127.0.0.1:9000")
	plan.Environment.Publication.ObjectStores = append(plan.Environment.Publication.ObjectStores,
		definition.ObjectStoreDestination{Name: "longer", S3: plan.Environment.Publication.ObjectStores[0].S3,
			Transfer: definition.ObjectStoreTransfer{OperationTimeoutSeconds: 1800}})
	if got := localObjectLifetime(plan); got != 1800*time.Second+localObjectCleanup {
		t.Fatalf("lifetime = %s", got)
	}
}

// The probe names an unreachable endpoint and a CA mismatch before any build.
func TestLocalObjectEndpointProbeUsesOnlyTheAdmittedCA(t *testing.T) {
	server := httptest.NewTLSServer(nil)
	defer server.Close()
	closed := httptest.NewTLSServer(nil)
	closed.Close()
	trusted := x509.NewCertPool()
	trusted.AddCert(server.Certificate())
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		BasicConstraintsValid: true, IsCA: true, KeyUsage: x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	other, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	untrusted := x509.NewCertPool()
	untrusted.AddCert(other)
	for _, tc := range []struct {
		name, endpoint string
		roots          *x509.CertPool
		code           nvkrerr.Code
	}{
		{"trusted endpoint", server.URL, trusted, ""},
		{"another CA", server.URL, untrusted, nvkrerr.CodeTrustPolicyMissing},
		{"closed endpoint", closed.URL, trusted, nvkrerr.CodeUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := probeLocalObjectEndpoints(t.Context(), localObjectTestPlan(tc.endpoint), tc.roots)
			if tc.code == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			assertCode(t, err, tc.code)
		})
	}
}

// Run-time S3 access is read only after the Plan, host, signer and inspection request are admitted,
// and the executor is present for that admission.
func TestLocalObjectAccessFollowsPlanAdmission(t *testing.T) {
	for _, key := range []string{LocalS3AccessKeyIDVariable, LocalS3SecretAccessKeyVariable, LocalS3SessionTokenVariable, LocalS3ExpirationVariable, LocalS3CAFileVariable} {
		t.Setenv(key, "")
	}
	// The S3 identity is missing, so reading it first would return a trust error.
	for _, stage := range []string{"route", "inspection", "per-output inspection"} {
		t.Run(stage, func(t *testing.T) {
			refused := nvkrerr.New(nvkrerr.CodeEngineCapability, "synthetic %s refusal", stage)
			executor := false
			deps := localExecutionDependencies{
				admitLocal: func(_ context.Context, _ *factory.Plan, options factory.LocalRunOptions) error {
					executor = options.ObjectPublication != nil
					if stage == "route" {
						return refused
					}
					return nil
				},
				admitInspection: func(context.Context, *factory.Plan, *sbom.DiskInspectionRuntime) error {
					if stage == "per-output inspection" {
						t.Fatal("per-output Run reached inspection admission")
					}
					return refused
				},
				runFactory: func(context.Context, *factory.Plan, factory.LocalRunOptions) (localExecutionResult, error) {
					t.Fatal("refused Run reached the factory")
					return nil, nil
				},
				writeRecordState: func(context.Context, string, *Run) (bool, error) {
					t.Fatal("refused Run wrote a record")
					return false, nil
				},
				beginDiskCommit: func(string) (*diskAttemptTransaction, error) { t.Fatal("refused Run began a commit"); return nil, nil },
			}
			prepared := &PreparedRun{plan: localObjectTestPlan("https://127.0.0.1:9000"), run: &Run{Attempt: "synthetic"}}
			options := LocalOptions{Publish: true, AttemptsRoot: t.TempDir(), DiskInspection: &sbom.DiskInspectionRuntime{}}
			if stage == "per-output inspection" {
				prepared.plan.Environment.Publication.Mode = "per-output-v1"
				_, err := executeLocalWithDependencies(t.Context(), prepared, options, deps)
				assertCodeIs(t, err, nvkrerr.CodeEngineCapability, "publishing per-output local Run")
				return
			}
			_, err := executeLocalWithDependencies(t.Context(), prepared, options, deps)
			if !errors.Is(err, refused) || !executor {
				t.Fatalf("local Run returned %v with executor %t; want the %s refusal first", err, executor, stage)
			}
		})
	}
}

func localObjectTestPlan(endpoint string) *factory.Plan {
	return &factory.Plan{Environment: definition.Environment{
		LocalPublication: &definition.LocalPublication{Signer: definition.LocalSignerEphemeralKey},
		Publication: &definition.Publication{ObjectStores: []definition.ObjectStoreDestination{{Name: "local", Provider: "s3",
			S3: &definition.S3ObjectStoreDestination{Region: "us-east-1", Endpoint: endpoint, Bucket: "synthetic", Prefix: "nvke", Addressing: "path"}}}},
	}}
}

func TestLocalBootPhaseServesOnlyAnonymousReaders(t *testing.T) {
	for _, tc := range []struct {
		name    string
		serving *definition.BootServing
		code    nvkrerr.Code
	}{
		{"anonymous", &definition.BootServing{ReaderMode: "anonymous"}, ""},
		{"bearer", &definition.BootServing{ReaderMode: "bearer", CredentialRef: "github:BOOT_READER"}, nvkrerr.CodeEngineCapability},
		{"no serving", nil, nvkrerr.CodeEngineCapability},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := admitLocalBootServing(definition.ObjectStoreDestination{Serving: tc.serving})
			if tc.code == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			assertCode(t, err, tc.code)
		})
	}
}
