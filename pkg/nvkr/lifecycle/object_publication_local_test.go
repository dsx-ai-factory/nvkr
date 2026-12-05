// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	nvkrerr "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/factory"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/progress"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/sbom"
)

func TestLocalObjectAccessRequiresTemporaryIdentityAndCA(t *testing.T) {
	server := httptest.NewTLSServer(nil)
	server.Close()
	directory := t.TempDir()
	// A valid CA exists at the relative path, so only the absolute-path guard can refuse it.
	t.Chdir(directory)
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
	// The longest copy comes first, so the last destination cannot stand in for it.
	plan.Environment.Publication.ObjectStores = append([]definition.ObjectStoreDestination{
		{Name: "longer", S3: plan.Environment.Publication.ObjectStores[0].S3, Transfer: definition.ObjectStoreTransfer{OperationTimeoutSeconds: 1800}}},
		plan.Environment.Publication.ObjectStores...)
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
	// A silent endpoint accepts and never answers the handshake.
	silent, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = silent.Close() }()
	go func() {
		for {
			conn, err := silent.Accept()
			if err != nil {
				return
			}
			t.Cleanup(func() { _ = conn.Close() })
		}
	}()
	// A distinct boot serving origin: one under the admitted CA, one under a
	// certificate no admitted CA issued.
	serving := httptest.NewTLSServer(nil)
	defer serving.Close()
	leaf := &x509.Certificate{SerialNumber: big.NewInt(2), NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)}, KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	leafDER, err := x509.CreateCertificate(rand.Reader, leaf, leaf, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	strange := httptest.NewUnstartedServer(nil)
	strange.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{leafDER}, PrivateKey: key}}}
	strange.StartTLS()
	defer strange.Close()
	for _, tc := range []struct {
		name, first, endpoint, serving string
		roots                          *x509.CertPool
		cancel                         bool
		code                           nvkrerr.Code
	}{
		{"trusted endpoint", "", server.URL, "", trusted, false, ""},
		{"another CA", "", server.URL, "", untrusted, false, nvkrerr.CodeTrustPolicyMissing},
		{"closed endpoint", "", closed.URL, "", trusted, false, nvkrerr.CodeUnavailable},
		// A trusted first destination must not end the probe before the second.
		{"closed endpoint after a trusted one", server.URL, closed.URL, "", trusted, false, nvkrerr.CodeUnavailable},
		// Canceling the Run during the handshake is not the endpoint's failure.
		{"Run canceled during the probe", "", "https://" + silent.Addr().String(), "", trusted, true, nvkrerr.CodeTimeout},
		{"trusted distinct serving origin", "", server.URL, serving.URL, trusted, false, ""},
		{"closed serving origin", "", server.URL, closed.URL, trusted, false, nvkrerr.CodeUnavailable},
		{"untrusted serving origin", "", server.URL, strange.URL, trusted, false, nvkrerr.CodeTrustPolicyMissing},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			if tc.cancel {
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(ctx)
				time.AfterFunc(100*time.Millisecond, cancel)
			}
			plan := localObjectTestPlan(tc.endpoint)
			if tc.serving != "" {
				plan.Environment.Publication.ObjectStores[0].Serving = &definition.BootServing{Origin: tc.serving}
			}
			if tc.first != "" {
				stores := &plan.Environment.Publication.ObjectStores
				*stores = append(localObjectTestPlan(tc.first).Environment.Publication.ObjectStores, *stores...)
				(*stores)[0].Name = "first"
			}
			err := probeLocalObjectEndpoints(ctx, plan, tc.roots)
			if tc.code == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			assertCode(t, err, tc.code)
			// The S3 endpoint passed, so the refusal names the serving origin.
			if tc.serving != "" && !strings.Contains(err.Error(), "boot serving origin "+tc.serving) {
				t.Fatalf("refusal does not name the serving origin: %v", err)
			}
			if tc.first != "" && !strings.Contains(err.Error(), tc.endpoint) {
				t.Fatalf("error does not name the failing endpoint %s: %v", tc.endpoint, err)
			}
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

// Through the entry point, an admitted Plan with complete S3 inputs probes the
// endpoint before the attempt is reserved: a closed endpoint or another CA is
// refused with no factory call and no attempt storage, and a reachable endpoint
// under its own CA reaches the factory.
func TestLocalRunProbesTheObjectEndpointBeforeReservation(t *testing.T) {
	server := httptest.NewTLSServer(nil)
	defer server.Close()
	closed := httptest.NewTLSServer(nil)
	closed.Close()
	directory := t.TempDir()
	certificate := func(name string, raw []byte) string {
		path := filepath.Join(directory, name)
		if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: raw}), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	serverCA := certificate("server.pem", server.Certificate().Raw)
	// Every httptest server shares one certificate, so another CA is generated.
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
	otherCA := certificate("other.pem", der)
	reached := errors.New("synthetic factory stop")
	for _, tc := range []struct {
		name, endpoint, ca string
		code               nvkrerr.Code
	}{
		{"closed endpoint", closed.URL, serverCA, nvkrerr.CodeUnavailable},
		{"another CA", server.URL, otherCA, nvkrerr.CodeTrustPolicyMissing},
		{"reachable endpoint under its CA", server.URL, serverCA, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(LocalS3AccessKeyIDVariable, "SYNTHETICACCESS")
			t.Setenv(LocalS3SecretAccessKeyVariable, "synthetic-secret")
			t.Setenv(LocalS3SessionTokenVariable, "synthetic-token")
			t.Setenv(LocalS3ExpirationVariable, time.Now().Add(2*time.Hour).UTC().Format(time.RFC3339))
			t.Setenv(LocalS3CAFileVariable, tc.ca)
			factoryCalls := 0
			deps := localExecutionDependencies{
				admitLocal: func(context.Context, *factory.Plan, factory.LocalRunOptions) error { return nil },
				runFactory: func(_ context.Context, _ *factory.Plan, options factory.LocalRunOptions) (localExecutionResult, error) {
					factoryCalls++
					if options.ObjectPublication == nil {
						t.Fatal("the factory received no object executor")
					}
					return nil, reached
				},
				writeRecordState: func(context.Context, string, *Run) (bool, error) {
					t.Fatal("the stopped Run wrote a success record")
					return false, nil
				},
				beginDiskCommit: func(string) (*diskAttemptTransaction, error) {
					t.Fatal("the stopped Run began a commit")
					return nil, nil
				},
			}
			root := filepath.Join(t.TempDir(), "attempts")
			prepared := &PreparedRun{plan: localObjectTestPlan(tc.endpoint), run: &Run{Attempt: "synthetic"}}
			_, err := executeLocalWithDependencies(t.Context(), prepared, LocalOptions{Publish: true, AttemptsRoot: root}, deps)
			if tc.code == "" {
				if !errors.Is(err, reached) || factoryCalls != 1 {
					t.Fatalf("admitted Run returned %v after %d factory calls; want the factory reached once", err, factoryCalls)
				}
				return
			}
			assertCode(t, err, tc.code)
			if factoryCalls != 0 {
				t.Fatal("a refused probe reached the factory")
			}
			if _, err := os.Stat(root); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("a refused probe left attempt storage: %v", err)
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

type phaseRecordingRelease struct {
	localExecutionResult
	monitor       *progress.Monitor
	phase, closed string
}

func (r *phaseRecordingRelease) ReferenceRelease(context.Context) ([]delivery.Output, []factory.BootInventoryLocator, error) {
	r.phase = r.monitor.Snapshot().Phase
	return nil, nil, nil
}

// Close records the phase when finalization releases the result, before the
// Run's deferred Finish sets finalization regardless of outcome.
func (r *phaseRecordingRelease) Close() error {
	if r.closed == "" {
		r.closed = r.monitor.Snapshot().Phase
	}
	return nil
}

// The per-output path reports observation while it authenticates the reference
// release and finalization while it binds and records the Run.
func TestLocalReferenceReleaseAdvancesProgressPhases(t *testing.T) {
	monitor := progress.New(progress.Snapshot{Phase: "execution"})
	result := &phaseRecordingRelease{monitor: monitor}
	_, _ = finalizeLocalReferenceRelease(t.Context(), filepath.Join(t.TempDir(), "run.json"), &Run{Attempt: "synthetic"},
		localObjectTestPlan("https://127.0.0.1:9000"), result, monitor, localExecutionDependencies{})
	if result.phase != "observation" || monitor.Snapshot().Phase != "finalization" {
		t.Fatalf("phases = %q during the release, %q after it; want observation then finalization", result.phase, monitor.Snapshot().Phase)
	}
}

// The entry point forwards the Run's own monitor to per-output finalization.
func TestLocalPerOutputRunReportsFinalizationPhases(t *testing.T) {
	t.Chdir(t.TempDir())
	prepared, exporter := diskLifecycleFixture(t, "actual")
	prepared.plan.Environment.Publication = &definition.Publication{Mode: "per-output-v1"}
	monitor, err := NewProgress(prepared)
	if err != nil {
		t.Fatal(err)
	}
	result := &phaseRecordingRelease{localExecutionResult: exporter, monitor: monitor}
	_, _ = executeLocalWithDependencies(t.Context(), prepared, LocalOptions{AttemptsRoot: ".nvkr/runs", Publish: true, Progress: monitor}, localExecutionDependencies{
		admitLocal: func(context.Context, *factory.Plan, factory.LocalRunOptions) error { return nil },
		runFactory: func(context.Context, *factory.Plan, factory.LocalRunOptions) (localExecutionResult, error) {
			return result, nil
		},
		writeRecordState: writeRunRecordState, beginDiskCommit: beginDiskAttemptTransaction,
	})
	if result.phase != "observation" || result.closed != "finalization" {
		t.Fatalf("phases = %q during the release, %q when it was released; want observation then finalization", result.phase, result.closed)
	}
}
