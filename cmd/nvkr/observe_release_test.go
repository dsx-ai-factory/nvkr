// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/base64"
	"encoding/json"
	"io"
	"log"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dsx-ai-factory/nvkr/internal/ownedcmd"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/observation"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/sbom"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/sign"
	"github.com/google/go-containerregistry/pkg/registry"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/types"
	"github.com/opencontainers/go-digest"
)

// The normal Consumer.Authenticate entry point issues the receipt. Only crypto
// execution is substituted by a pinned static fixture executable, exactly as
// sign's existing synthetic command-runner fixtures substitute crypto. Standard
// OCI metadata, evidence, certificate claims, subject binding, private execution
// and receipt issuance remain enforced; no public test-only issuer is added.
func observeReleaseFixture(t *testing.T) []string {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	issuer, err := asn1.Marshal("issuer")
	if err != nil {
		t.Fatal(err)
	}
	cert := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "synthetic observe fixture"}, NotBefore: time.Unix(1, 0), NotAfter: time.Unix(4102444800, 0), KeyUsage: x509.KeyUsageDigitalSignature, EmailAddresses: []string{"builder"}, ExtraExtensions: []pkix.Extension{{Id: asn1.ObjectIdentifier{1, 3, 6, 1, 4, 1, 57264, 1, 1}, Value: issuer}}}
	der, err := x509.CreateCertificate(rand.Reader, cert, cert, key.Public(), key)
	if err != nil {
		t.Fatal(err)
	}
	bundle := func(subject, predicateType string, predicate []byte) []byte {
		t.Helper()
		statement, err := json.Marshal(map[string]any{"_type": "https://in-toto.io/Statement/v1", "predicateType": predicateType, "subject": []any{map[string]any{"name": "artifact", "digest": map[string]string{"sha256": strings.TrimPrefix(subject, "sha256:")}}}, "predicate": json.RawMessage(predicate)})
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(map[string]any{"mediaType": sbom.BundleMediaType, "verificationMaterial": map[string]any{"certificate": map[string]string{"rawBytes": base64.StdEncoding.EncodeToString(der)}}, "dsseEnvelope": map[string]any{"payloadType": "application/vnd.in-toto+json", "payload": base64.StdEncoding.EncodeToString(statement), "signatures": []any{map[string]string{"sig": "Zml4dHVyZQ=="}}}})
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	fixture := releaseBrowsePayloadFixture(t, "arm64")
	layout := filepath.Join(t.TempDir(), "attested")
	_, err = delivery.AttestPreparedEvidence(t.Context(), fixture.layout, layout, func(_ context.Context, subject string, raw []byte) ([]byte, error) {
		return bundle(subject, sbom.CycloneDXPredicateType, raw), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	type response struct {
		media string
		raw   []byte
	}
	routes := map[string]response{}
	var mu sync.RWMutex
	fallback := registry.New(registry.Logger(log.New(io.Discard, "", 0)))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.RLock()
		v, ok := routes[r.URL.Path]
		mu.RUnlock()
		if ok {
			w.Header().Set("Content-Type", v.media)
			w.Header().Set("Docker-Content-Digest", digest.FromBytes(v.raw).String())
			w.Header().Set("Content-Length", strconv.Itoa(len(v.raw)))
			if r.Method != "HEAD" {
				w.Write(v.raw)
			}
			return
		}
		fallback.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	reference, err := delivery.Push(t.Context(), layout, strings.TrimPrefix(srv.URL, "http://")+"/product/releases", delivery.RegistryOptions{Anonymous: true, PlainHTTP: true})
	if err != nil {
		t.Fatal(err)
	}
	description, err := delivery.InspectMetadataDescription(t.Context(), layout, reference)
	if err != nil {
		t.Fatal(err)
	}
	subjects := []string{reference}
	for _, output := range description.Outputs {
		subjects = append(subjects, output.Reference)
	}
	// Use sign's existing bundle-registry fixture shape: an OCI referrers index,
	// standard empty config and exactly one DSSE bundle layer per manifest.
	hash := func(raw []byte) v1.Hash {
		t.Helper()
		h, err := v1.NewHash(digest.FromBytes(raw).String())
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	marshal := func(value any) []byte {
		t.Helper()
		raw, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	proofRoutes := map[string]response{}
	for _, subject := range subjects {
		repository, subjectDigest, _ := strings.Cut(subject, "@")
		// InspectPublication returns detached layout references; bind output names
		// to the same repository siblings that lifecycle's registry reader selects.
		if !strings.HasPrefix(repository, strings.TrimPrefix(srv.URL, "http://")) {
			t.Fatal("unexpected output reference", subject)
		}
		path := "/v2/" + strings.TrimPrefix(repository, strings.TrimPrefix(srv.URL, "http://")+"/")
		subjectHash, err := v1.NewHash(subjectDigest)
		if err != nil {
			t.Fatal(err)
		}
		var refs []v1.Descriptor
		for _, predicateType := range []string{sign.CosignSignaturePredicateType, sign.ProvenancePredicateType} {
			raw := bundle(subjectDigest, predicateType, []byte(`{}`))
			layer := v1.Descriptor{MediaType: sbom.BundleMediaType, Digest: hash(raw), Size: int64(len(raw))}
			manifest := v1.Manifest{SchemaVersion: 2, MediaType: types.OCIManifestSchema1, ArtifactType: sbom.BundleMediaType, Subject: &v1.Descriptor{MediaType: types.OCIManifestSchema1, Digest: subjectHash, Size: 123}, Config: v1.Descriptor{MediaType: "application/vnd.oci.empty.v1+json", Digest: hash([]byte(`{}`)), Size: 2}, Layers: []v1.Descriptor{layer}}
			encoded := marshal(manifest)
			desc := v1.Descriptor{MediaType: types.OCIManifestSchema1, ArtifactType: sbom.BundleMediaType, Digest: hash(encoded), Size: int64(len(encoded)), Annotations: map[string]string{"dev.sigstore.bundle.predicateType": predicateType}}
			refs = append(refs, desc)
			proofRoutes[path+"/manifests/"+desc.Digest.String()] = response{string(types.OCIManifestSchema1), encoded}
			proofRoutes[path+"/blobs/"+layer.Digest.String()] = response{sbom.BundleMediaType, raw}
		}
		proofRoutes[path+"/referrers/"+subjectDigest] = response{string(types.OCIImageIndex), marshal(v1.IndexManifest{SchemaVersion: 2, MediaType: types.OCIImageIndex, Manifests: refs})}
	}
	mu.Lock()
	routes = proofRoutes
	mu.Unlock()
	directory := t.TempDir()
	source := filepath.Join(directory, "fixture.go")
	binary := filepath.Join(directory, "cosign-fixture")
	// Static executable required by the actual Linux held-descriptor adapter.
	program := `package main
import("fmt";"os")
func main(){if len(os.Args)<2{os.Exit(2)};switch os.Args[1]{case "version":fmt.Print("{\"gitVersion\":\"v3.1.3\"}");case "verify-blob-attestation":default:os.Exit(2)}}`
	if err := os.WriteFile(source, []byte(program), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "go", "build", "-o", binary, source)
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOTOOLCHAIN=local")
	var buildLog bytes.Buffer
	cmd.Stdout, cmd.Stderr = &buildLog, &buildLog
	if err := ownedcmd.Run(ctx, cmd); err != nil {
		t.Fatalf("building pinned crypto fixture: %v %s", err, buildLog.String())
	}
	raw, err := os.ReadFile(binary)
	if err != nil {
		t.Fatal(err)
	}
	return []string{"--release", reference, "--identity-regexp", "^builder$", "--issuer", "issuer", "--cosign", binary, "--cosign-digest", digest.FromBytes(raw).String(), "--anonymous", "--plain-http", "--no-cache", "--workspace", t.TempDir()}
}

func TestObserveAuthenticatedReleaseAndProfile(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("normal lifecycle authentication requires Linux held static cosign execution")
	}
	// The existing TLS fixture clears ambient publication credentials before the
	// Release fixture is prepared; nothing changes process environment in production.
	live, _ := observeTLSAPI(t, nil)
	release := observeReleaseFixture(t)
	for _, tc := range []struct {
		name    string
		input   []string
		uid     string
		outcome observation.ComparisonOutcome
	}{
		{"snapshot", []string{"--snapshot", observeSnapshotFixture}, "cluster-uid", observation.OutcomeUnverified},
		{"live matched target", live, "cluster-uid", observation.OutcomeMatched},
		{"live mismatched target", live, "other-cluster", observation.OutcomeMismatched},
	} {
		t.Run(tc.name, func(t *testing.T) {
			profile := observation.ComparisonProfile{ExpectedClusterUID: tc.uid, NonApplicable: []observation.NonApplicableOutput{{OutputName: "tools", Reason: "build-only fixture"}, {OutputName: "node-image", Reason: "boot attribution unavailable"}}}
			raw, err := json.Marshal(profile)
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(t.TempDir(), "profile.json")
			if err := os.WriteFile(path, raw, 0600); err != nil {
				t.Fatal(err)
			}
			flags := append(append([]string{}, tc.input...), release...)
			flags = append(flags, "--profile", path, "--format", "json")
			out, err := runObserveTest(t, nil, flags...)
			if err != nil {
				t.Fatal(err)
			}
			var got struct {
				Observation observation.Snapshot
				Comparison  observation.ComparisonReport
			}
			if err := json.Unmarshal([]byte(out), &got); err != nil {
				t.Fatal(err)
			}
			if !got.Comparison.BaselineAuthenticated || got.Comparison.OverallOutcome != tc.outcome || len(got.Comparison.Outputs) != 2 {
				t.Fatalf("comparison: %s", out)
			}
			for _, output := range got.Comparison.Outputs {
				if output.Selected.SubjectDigest == "" || output.Selected.DigestDomain == "" {
					t.Fatal("lost authenticated selected identity")
				}
			}
			// Profile admission is exercised with genuine Release metadata and an
			// already admitted snapshot.
			if err := os.WriteFile(path, []byte(`{"Placements":[{"OutputName":"unknown","PlacementID":"invalid","ExpectedCount":1,"Selector":{"Namespace":"apps"}}]}`), 0600); err != nil {
				t.Fatal(err)
			}
			bad := append(append([]string{"--snapshot", observeSnapshotFixture}, release...), "--profile", path)
			out, err = runObserveTest(t, nil, bad...)
			if cliErrorCode(err) != e.CodeUsage || out != "" {
				t.Fatalf("profile admission: %v %s", err, out)
			}
		})
	}
}

func TestObserveReleaseCapabilityAfterLocalInputs(t *testing.T) {
	if runtime.GOOS == "linux" {
		t.Skip("unsupported-platform admission is exercised on macOS")
	}
	// Prepare the same real metadata, evidence and registry fixture even on macOS.
	// The stock signature capability must refuse after admitting local inputs.
	flags := observeReleaseFixture(t)
	profile := filepath.Join(t.TempDir(), "profile.json")
	if err := os.WriteFile(profile, []byte(`{}`), 0600); err != nil {
		t.Fatal(err)
	}
	flags = append(flags, "--snapshot", observeSnapshotFixture, "--profile", profile)
	out, err := runObserveTest(t, nil, flags...)
	if cliErrorCode(err) != e.CodeEngineCapability || out != "" {
		t.Fatalf("capability did not refuse Release authentication: %v %s", err, out)
	}
}
