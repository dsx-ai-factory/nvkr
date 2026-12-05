// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/lifecycle"
)

// Same SeaweedFS 4.53 multi-arch index as scripts/boot-s3-harness.sh.
const seaweedImage = "docker.io/chrislusf/seaweedfs@sha256:ccad23e18639c8b98cee17e7100b95830a06077b56d8e5b006d6dcf8ec5e94a0"

// localS3 is a throwaway loopback S3 service with a one-day CA. Its writer key
// pair is a fixed public test value. With boot serving, anonymous reads cover
// only the boot prefix, like the S3 -> CDN -> anonymous serving path; full-mirror
// objects stay signed-only. SeaweedFS ignores the synthetic session token, so
// the temporary-identity requirement is exercised only as a shape.
type localS3 struct {
	endpoint, caFile, bucket, access, secret string
	roots                                    *x509.CertPool
}

func (r *runner) startLocalS3(ctx context.Context, cid string, boot bool) (*localS3, error) {
	s3 := &localS3{bucket: "nvkr-local", access: "nvkr-local-test", secret: "nvkr-local-test-secret"}
	anonymous := ""
	if boot {
		// SeaweedFS 4.53 matches wildcard actions against "Read:<bucket>/<key>".
		anonymous = fmt.Sprintf(`,{"name":"anonymous","actions":["Read:%s/%s/*"]}`, s3.bucket, s3.bootDestination().S3.Prefix)
	}
	directory := filepath.Join(r.work, "s3")
	service := filepath.Join(directory, "service")
	if err := os.Mkdir(directory, 0o700); err != nil {
		return nil, err
	}
	if err := os.Mkdir(service, 0o755); err != nil {
		return nil, err
	}
	caPEM, serverPEM, keyPEM, err := throwawayTLS()
	if err != nil {
		return nil, err
	}
	s3.caFile = filepath.Join(directory, "ca.pem")
	config := fmt.Sprintf(`{"identities":[{"name":"nvkr-local-writer","credentials":[{"accessKey":%q,"secretKey":%q}],"actions":["Admin","Read","Write","List"]}%s]}`, s3.access, s3.secret, anonymous)
	// The container's runtime user reads the mounted key of a discarded one-day service.
	for path, raw := range map[string][]byte{s3.caFile: caPEM, filepath.Join(service, "server.pem"): serverPEM,
		filepath.Join(service, "server.key"): keyPEM, filepath.Join(service, "s3.json"): []byte(config)} {
		if err := os.WriteFile(path, raw, 0o644); err != nil {
			return nil, err
		}
	}
	s3.roots = x509.NewCertPool()
	s3.roots.AppendCertsFromPEM(caPEM)
	if _, err := r.command(ctx, r.work, "start-s3", r.engine, "run", "--detach", "--rm", "--cpus=1", "--memory=512m",
		"--cidfile", cid, "--publish", "127.0.0.1::8333", "--volume", service+":/etc/nvkr-local-s3:ro", seaweedImage, "mini", "-dir=/data",
		"-s3.config=/etc/nvkr-local-s3/s3.json", "-s3.cert.file=/etc/nvkr-local-s3/server.pem", "-s3.key.file=/etc/nvkr-local-s3/server.key",
		"-bucket="+s3.bucket, "-master.telemetry=false", "-volume.max=2", "-master.volumeSizeLimitMB=128", "-webdav=false", "-admin.ui=false",
		"-s3.port.iceberg=0", "-s3.port.lance=0"); err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(cid)
	if err != nil {
		return nil, err
	}
	port, err := r.command(ctx, r.work, "s3-port", r.engine, "port", strings.TrimSpace(string(raw)), "8333/tcp")
	if err != nil {
		return nil, err
	}
	endpoint := strings.TrimSpace(string(port))
	if !strings.HasPrefix(endpoint, "127.0.0.1:") || strings.ContainsAny(endpoint, "\r\n") {
		return nil, fmt.Errorf("S3 service did not bind exactly one host loopback endpoint: %q", endpoint)
	}
	s3.endpoint = "https://" + endpoint
	return s3, s3.wait(ctx)
}

func (s *localS3) wait(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	client := &http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{Proxy: nil, TLSClientConfig: &tls.Config{RootCAs: s.roots, MinVersion: tls.VersionTLS12}}}
	defer client.CloseIdleConnections()
	for {
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, s.endpoint+"/"+s.bucket+"/", nil)
		if err != nil {
			return err
		}
		if response, err := client.Do(request); err == nil {
			_ = response.Body.Close()
			if response.StatusCode == http.StatusOK || response.StatusCode == http.StatusForbidden {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("S3 readiness: %w", ctx.Err())
		case <-time.After(time.Second):
		}
	}
}

// destination is the operator-supplied full-mirror destination; only the
// literal loopback endpoint is baked in, by the harness, at run time.
func (s *localS3) destination() definition.ObjectStoreDestination {
	return definition.ObjectStoreDestination{Name: "local", Provider: "s3", S3: &definition.S3ObjectStoreDestination{
		Region: "us-east-1", Endpoint: s.endpoint, Bucket: s.bucket, Prefix: "quick", Addressing: "path", ExpectedBucketOwner: "000000000000"}}
}

// environment is the run-time identity and CA the local Run reads.
func (s *localS3) environment() []string {
	return []string{lifecycle.LocalS3AccessKeyIDVariable + "=" + s.access, lifecycle.LocalS3SecretAccessKeyVariable + "=" + s.secret,
		lifecycle.LocalS3SessionTokenVariable + "=quick-e2e-synthetic-session",
		lifecycle.LocalS3ExpirationVariable + "=" + time.Now().UTC().Add(2*time.Hour).Format(time.RFC3339),
		lifecycle.LocalS3CAFileVariable + "=" + s.caFile}
}

func (s *localS3) store(ctx context.Context) (delivery.ObjectStore, error) {
	destination := s.destination().S3
	return delivery.NewObjectStore(ctx, delivery.ObjectStoreOptions{Provider: "s3", S3: delivery.S3ObjectStoreOptions{
		Region: destination.Region, Endpoint: destination.Endpoint, Bucket: destination.Bucket, Prefix: destination.Prefix,
		Addressing: destination.Addressing, ExpectedBucketOwner: destination.ExpectedBucketOwner, RootCAs: s.roots, OperationTimeout: 10 * time.Minute,
		Credentials: &aws.Credentials{AccessKeyID: s.access, SecretAccessKey: s.secret, SessionToken: "quick-e2e-synthetic-session",
			CanExpire: true, Expires: time.Now().Add(time.Hour)}}})
}

// throwawayTLS issues a one-day P-256 CA and a 127.0.0.1 server certificate.
func throwawayTLS() (caPEM, serverPEM, keyPEM []byte, err error) {
	now := time.Now()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, nil, err
	}
	ca := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "nvkr quick E2E S3 CA"}, NotBefore: now.Add(-time.Minute),
		NotAfter: now.Add(24 * time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	caDER, err := x509.CreateCertificate(rand.Reader, ca, ca, &caKey.PublicKey, caKey)
	if err != nil {
		return nil, nil, nil, err
	}
	serverKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, nil, err
	}
	server := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "127.0.0.1"}, NotBefore: now.Add(-time.Minute),
		NotAfter: now.Add(24 * time.Hour), IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}, KeyUsage: x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	serverDER, err := x509.CreateCertificate(rand.Reader, server, ca, &serverKey.PublicKey, caKey)
	if err != nil {
		return nil, nil, nil, err
	}
	keyDER, err := x509.MarshalECPrivateKey(serverKey)
	if err != nil {
		return nil, nil, nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: serverDER}),
		pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), nil
}

// bootDestination is the selective boot destination on the same throwaway
// service; anonymous readers are served from its path-style bucket URL.
func (s *localS3) bootDestination() definition.ObjectStoreDestination {
	return definition.ObjectStoreDestination{Name: "boot", Mode: definition.ObjectStoreBootMode, Provider: "s3",
		S3: &definition.S3ObjectStoreDestination{Region: "us-east-1", Endpoint: s.endpoint, Bucket: s.bucket, Prefix: "boot",
			Addressing: "path", ExpectedBucketOwner: "000000000000"},
		Serving: &definition.BootServing{Profile: definition.BootServingProfile, Origin: s.endpoint, Prefix: "/" + s.bucket + "/boot", ReaderMode: "anonymous"}}
}

// refusesUnsigned shows that an unsigned request cannot read a full-mirror
// object, so a reader that stopped authenticating would fail.
func (s *localS3) refusesUnsigned(ctx context.Context, key string) error {
	client := &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{Proxy: nil, TLSClientConfig: &tls.Config{RootCAs: s.roots, MinVersion: tls.VersionTLS12}}}
	defer client.CloseIdleConnections()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, s.endpoint+"/"+s.bucket+"/"+s.destination().S3.Prefix+"/"+key, nil)
	if err != nil {
		return err
	}
	response, err := client.Do(request)
	if err != nil {
		return err
	}
	_ = response.Body.Close()
	if response.StatusCode != http.StatusForbidden {
		return fmt.Errorf("an unsigned GET of full-mirror object %s returned HTTP %d, want 403", key, response.StatusCode)
	}
	return nil
}

func (s *localS3) bootStoreOptions() delivery.S3ObjectStoreOptions {
	destination := s.bootDestination()
	return delivery.S3ObjectStoreOptions{Region: destination.S3.Region, Endpoint: destination.S3.Endpoint, Bucket: destination.S3.Bucket,
		Prefix: destination.S3.Prefix, Addressing: destination.S3.Addressing, ExpectedBucketOwner: destination.S3.ExpectedBucketOwner,
		RootCAs: s.roots, OperationTimeout: time.Duration(destination.EffectiveTransfer().OperationTimeoutSeconds) * time.Second,
		Credentials: &aws.Credentials{AccessKeyID: s.access, SecretAccessKey: s.secret, SessionToken: "quick-e2e-synthetic-session",
			CanExpire: true, Expires: time.Now().Add(2 * time.Hour)}}
}
