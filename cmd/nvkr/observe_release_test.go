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
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dsx-ai-factory/nvkr/internal/ownedcmd"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/assemble"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/conformance"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/factory"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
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
	return observeReleaseLayoutFixture(t, releaseBrowsePayloadFixture(t, "arm64").layout)
}

func observeReleaseLayoutFixture(t *testing.T, sourceLayout string) []string {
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
	layout := filepath.Join(t.TempDir(), "attested")
	_, err = delivery.AttestPreparedEvidence(t.Context(), sourceLayout, layout, func(_ context.Context, subject string, raw []byte) ([]byte, error) {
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

// Construct an ordinary publication with a two-platform image and subject-bound
// SBOMs using the same public builders as delivery's image-index fixture.
func observeImageRelease(t *testing.T) (string, delivery.ImageIndexDescription) {
	t.Helper()
	platforms := []string{"linux/amd64", "linux/arm64"}
	var inputs []delivery.ImageIndexInput
	for _, platform := range platforms {
		dir := t.TempDir()
		binary := filepath.Join(dir, "worker")
		if err := os.WriteFile(binary, []byte("synthetic worker"), 0755); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, "image")
		manifest, err := assemble.OCIImage(binary, "worker", 1, strings.TrimPrefix(platform, "linux/"), path)
		if err != nil {
			t.Fatal(err)
		}
		inputs = append(inputs, delivery.ImageIndexInput{Platform: platform, LayoutPath: path, ManifestDigest: manifest})
	}
	index, err := delivery.AssembleImageIndex(t.Context(), platforms, inputs)
	if err != nil {
		t.Fatal(err)
	}
	defer index.Close()
	desc, err := index.Description()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "index")
	if err := index.WriteLayout(t.Context(), path); err != nil {
		t.Fatal(err)
	}
	binding := &delivery.ImageIndexBinding{RequiredPlatforms: platforms}
	var builds []ir.ImageIndexBuildChild
	for _, child := range desc.Children {
		build := digest.FromBytes([]byte("build " + child.Platform)).String()
		binding.Children = append(binding.Children, delivery.ImageIndexChildBinding{Platform: child.Platform, ManifestDigest: child.ManifestDigest, Size: child.Size, BuildDigest: build, Component: "controller", BuildSubject: digest.FromBytes([]byte("export " + child.Platform)).String()})
		builds = append(builds, ir.ImageIndexBuildChild{Platform: child.Platform, BuildDigest: build, Component: "controller"})
	}
	build, err := ir.ImageIndexBuildDigest(platforms, builds)
	if err != nil {
		t.Fatal(err)
	}
	objects := []delivery.ObjectInput{{Name: "controller", Kind: "container-image", ArtifactType: delivery.MediaOCIIndex, Path: path, Layout: true, SemanticDigest: desc.Digest, BlobDigest: desc.Digest, Output: &delivery.OutputBinding{Repository: "controller", Format: "oci", BuildDigest: build, Components: []string{"controller"}, ImageIndex: binding}}}
	for _, child := range binding.Children {
		bom, err := sbom.NewSubject(child.BuildDigest, child.Component, child.ManifestDigest)
		if err != nil {
			t.Fatal(err)
		}
		bom, err = sbom.ForSubject(bom, child.ManifestDigest, "build-output", child.BuildSubject)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := bom.Marshal()
		if err != nil {
			t.Fatal(err)
		}
		semantic, err := bom.Digest()
		if err != nil {
			t.Fatal(err)
		}
		objects = append(objects, delivery.ObjectInput{Name: "sbom-" + strings.TrimPrefix(semantic, "sha256:"), Kind: "sbom", ArtifactType: "application/vnd.cyclonedx+json", LayerMediaType: "application/vnd.cyclonedx+json", SemanticDigest: semantic, Bytes: raw, Evidence: &delivery.EvidenceBinding{Outputs: []string{"controller"}, Platform: child.Platform, Component: child.Component, Stage: "build-output", SubjectKind: "oci-manifest", SubjectDigest: child.ManifestDigest, InspectionInputDigest: child.BuildSubject}})
	}
	content, err := delivery.ContentDigest([]delivery.Output{{Name: "controller", Kind: "oci", Digest: desc.Digest, BuildDigest: build, Components: []string{"controller"}, ImageIndex: binding}})
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(t.TempDir(), "release")
	_, err = delivery.BuildPublicationRoot(t.Context(), root, delivery.PublicationRequest{Release: &delivery.ReleaseMetadata{DefinitionDigest: build, EnvironmentDigest: build, PlanDigest: build, ContentSubject: content}, Objects: objects})
	if err != nil {
		t.Fatal(err)
	}
	return root, desc
}

func TestObserveAuthenticatedReleaseImagePlacement(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("normal lifecycle authentication requires Linux held static cosign execution")
	}
	// Clear ambient credentials before publishing the synthetic Release fixture.
	_, _ = observeTLSAPI(t, nil)
	root, index := observeImageRelease(t)
	release := observeReleaseLayoutFixture(t, root)
	releaseRepo, _, _ := strings.Cut(release[1], "@")
	imageRepo := strings.TrimSuffix(releaseRepo, "/releases") + "/controller"
	children := map[string]string{}
	for _, child := range index.Children {
		children[child.Platform] = child.ManifestDigest
	}
	profile := observation.ComparisonProfile{ExpectedClusterUID: "cluster-uid", Placements: []observation.ExpectedPlacement{{PlacementID: "controller", OutputName: "controller", Selector: observation.WorkloadSelector{Namespace: "ns-a", ContainerName: "main"}, ExpectedCount: 1, ExpectedPlatform: "linux/arm64"}}}
	raw, err := json.Marshal(profile)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "profile.json")
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, runtimeDigest string
		reason              string
		denied              bool
		outcome             observation.ComparisonOutcome
		code                e.Code
		exit                int
		coverage            observation.Coverage
	}{
		{"matched", children["linux/arm64"], "native-manifest-match", false, observation.OutcomeMatched, "", 0, observation.CoverageComplete},
		{"wrong native child", children["linux/amd64"], "different-manifest", false, observation.OutcomeMismatched, "", 0, observation.CoverageComplete},
		{"unknown digest", digest.FromBytes([]byte("unknown runtime image")).String(), "unknown-digest-kind", false, observation.OutcomeUnverified, "", 0, observation.CoverageComplete},
		{"denied pods", "", "", true, observation.OutcomeUnverified, e.CodeObservationDenied, 57, observation.CoverageUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			live, _ := observeTLSAPI(t, func(w http.ResponseWriter, r *http.Request) bool {
				if r.URL.Path != "/api/v1/namespaces/ns-a/pods" {
					return false
				}
				if tc.denied {
					w.WriteHeader(http.StatusForbidden)
					io.WriteString(w, `{"kind":"Status","code":403}`)
					return true
				}
				_, _ = io.WriteString(w, `{"apiVersion":"v1","kind":"PodList","metadata":{"resourceVersion":"p1"},"items":[{"metadata":{"name":"pod-1","namespace":"ns-a","uid":"puid-1"},"spec":{"nodeName":"node-1","containers":[{"name":"main","image":"`+imageRepo+`@`+index.Digest+`"}]},"status":{"containerStatuses":[{"name":"main","imageID":"docker-pullable://`+imageRepo+`@`+tc.runtimeDigest+`"}]}}]}`)
				return true
			})
			flags := append(append([]string{}, live...), release...)
			out, err := runObserveTest(t, nil, append(flags, "--profile", path, "--format", "json")...)
			if cliErrorCode(err) != tc.code || factory.GitHubStepExitCode(err) != tc.exit {
				t.Fatalf("error=%v code=%s exit=%d", err, cliErrorCode(err), factory.GitHubStepExitCode(err))
			}
			var got struct {
				Observation observation.Snapshot
				Comparison  observation.ComparisonReport
			}
			if err := json.Unmarshal([]byte(out), &got); err != nil {
				t.Fatalf("diagnostic: %v: %s", err, out)
			}
			if !got.Comparison.BaselineAuthenticated || got.Comparison.OverallOutcome != tc.outcome || got.Observation.Coverage != tc.coverage || len(got.Comparison.Outputs) != 1 {
				t.Fatalf("diagnostic: %s", out)
			}
			output := got.Comparison.Outputs[0]
			if output.Selected.Class != observation.ArtifactClassOCIImage || output.Selected.DigestDomain != "oci-image-index" || output.Selected.SubjectDigest != index.Digest || output.Selected.ExpectedNativeManifests["linux/arm64"] != children["linux/arm64"] || output.Outcome != tc.outcome || len(output.Placements) != 1 {
				t.Fatalf("output: %s", out)
			}
			placement := output.Placements[0]
			if placement.Outcome != tc.outcome {
				t.Fatalf("placement: %s", out)
			}
			if tc.denied {
				if placement.Coverage.Status != "incomplete" || !slices.Contains(got.Observation.Gaps, observation.Gap{Code: "live-read-failed", Detail: "namespace ns-a"}) || got.Comparison.TargetIdentity.ObservedClusterUID != "cluster-uid" || got.Observation.Live == nil || len(got.Observation.Live.Nodes) != 1 || len(got.Observation.Containers) != 0 || placement.ObservedCount != 0 || len(placement.Instances) != 0 {
					t.Fatalf("partial diagnostic: %s", out)
				}
			} else {
				if placement.Coverage.Status != "complete" || placement.ObservedCount != 1 || len(placement.Instances) != 1 {
					t.Fatalf("placement instances: %s", out)
				}
				instance := placement.Instances[0]
				if instance.Outcome != tc.outcome || instance.Reason != tc.reason || instance.Measurement.ObservedDigest != tc.runtimeDigest || instance.Measurement.ExpectedNativeDigest != children["linux/arm64"] {
					t.Fatalf("instance: %s", out)
				}
				if tc.outcome == observation.OutcomeMatched && (instance.Measurement.IdentityLevel != conformance.OCIIdentityLevelNativeManifest || !instance.Measurement.NativeChildMeasured) {
					t.Fatalf("native measurement: %s", out)
				}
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
