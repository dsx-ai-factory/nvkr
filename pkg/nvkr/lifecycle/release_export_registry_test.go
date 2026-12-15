// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/releaseexport"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/sbom"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/sign"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/registry"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/remote/transport"
	"github.com/google/go-containerregistry/pkg/v1/types"
)

func TestReleaseExportRegistryVerify(t *testing.T) {
	for _, tc := range []struct {
		name string
		api  bool
		code e.Code
	}{
		{"api discovery", true, ""}, {"tag fallback discovery", false, ""}, {"explicit references", true, ""}, {"local file OCI bundle", true, ""}, {"OCI file local bundle", true, ""},
		{"bad candidate before trusted", true, ""}, {"only untrusted", true, e.CodeUntrustedSigner}, {"no bundle", true, e.CodeVerifyFailed}, {"no bundle fallback", false, e.CodeVerifyFailed}, {"wrong subject before good", true, ""},
		{"wrong subject", true, e.CodeVerifyFailed}, {"missing subject", true, e.CodeVerifyFailed}, {"file used as bundle", true, e.CodeVerifyFailed},
		{"tag file", true, e.CodeUnpinnedSource}, {"tag bundle", true, e.CodeUnpinnedSource}, {"wrong release", true, e.CodeVerifyFailed},
		{"candidate limit", true, e.CodeUntrustedSigner}, {"explicit beyond limit", true, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Override only discovery ordering in the boundary test, keeping actual
			// digest-addressed registry manifests and blobs for every candidate read.
			var forced []v1.Descriptor
			var published atomic.Pointer[exportDiscoveryFixtureState]
			handler := registry.New(registry.Logger(log.New(io.Discard, "", 0)), registry.WithReferrersSupport(tc.api))
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				state := published.Load()
				if state != nil && state.descriptors != nil && r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/referrers/") {
					w.Header().Set("Content-Type", string(types.OCIImageIndex))
					_ = json.NewEncoder(w).Encode(v1.IndexManifest{SchemaVersion: 2, MediaType: types.OCIImageIndex, Manifests: state.descriptors})
					return
				}
				handler.ServeHTTP(w, r)
			}))
			defer server.Close()
			repo := strings.TrimPrefix(server.URL, "http://") + "/exports/install"
			options := ReleaseExportVerificationOptions{ConsumerOptions: ConsumerOptions{Registry: delivery.RegistryOptions{PlainHTTP: true, Anonymous: true}}}
			file := []byte("release: test\n")
			statement := exportTestStatement(file)
			reference := statement.Predicate.Release
			bundle := exportTestBundle(t, exportTestCanonical(t, statement), exportTestIdentity, exportTestIssuer)
			fileRef, err := delivery.PushDocumentArtifact(t.Context(), repo, releaseexport.FileMediaType, file, options.Registry)
			if err != nil {
				t.Fatal(err)
			}
			subject, err := delivery.DescribeDocumentArtifact(file, releaseexport.FileMediaType)
			if err != nil {
				t.Fatal(err)
			}
			expected := subject
			if tc.name == "wrong subject" {
				expected.Digest = "sha256:" + strings.Repeat("a", 64)
			}
			subjectPtr := &expected
			if tc.name == "missing subject" {
				subjectPtr = nil
			}
			if tc.name == "only untrusted" {
				bundle = exportTestBundle(t, exportTestCanonical(t, statement), "other@example.invalid", exportTestIssuer)
			}
			bundleRef, err := delivery.PushDocumentArtifactWithSubject(t.Context(), repo, sbom.BundleMediaType, bundle, subjectPtr, options.Registry)
			if err != nil {
				t.Fatal(err)
			}
			fileInput, bundleInput := "oci://"+fileRef, ""
			switch tc.name {
			case "explicit references", "wrong subject", "missing subject", "only untrusted":
				bundleInput = "oci://" + bundleRef
			case "local file OCI bundle":
				fileInput = filepath.Join(t.TempDir(), "file.yaml")
				exportTestWrite(t, fileInput, file)
				bundleInput = "oci://" + bundleRef
			case "OCI file local bundle":
				bundleInput = filepath.Join(t.TempDir(), "bundle.json")
				exportTestWrite(t, bundleInput, bundle)
			case "file used as bundle":
				bundleInput = "oci://" + fileRef
			case "tag file":
				fileInput = "oci://" + repo + ":latest"
				bundleInput = "oci://" + bundleRef
			case "tag bundle":
				bundleInput = "oci://" + repo + ":latest"
			case "wrong release":
				reference = "ghcr.io/example/releases@sha256:" + strings.Repeat("e", 64)
			case "no bundle", "no bundle fallback":
				fileRef, err = delivery.PushDocumentArtifact(t.Context(), repo, releaseexport.FileMediaType, append(file, 'x'), options.Registry)
				if err != nil {
					t.Fatal(err)
				}
				fileInput = "oci://" + fileRef
			}
			if tc.name == "bad candidate before trusted" || tc.name == "wrong subject before good" || tc.name == "candidate limit" || tc.name == "explicit beyond limit" {
				count := 1
				if tc.name != "bad candidate before trusted" && tc.name != "wrong subject before good" {
					count = 32
				}
				for range count {
					badStatement := statement
					// Attempts are decimal; keep a valid signed statement in every row.
					badStatement.Predicate.Attempt = "2"
					badIdentity := "other@example.invalid"
					if tc.name == "wrong subject before good" {
						badIdentity = exportTestIdentity
					}
					bad := exportTestBundle(t, exportTestCanonical(t, badStatement), badIdentity, exportTestIssuer)
					badSubject := subject
					if tc.name == "wrong subject before good" {
						badSubject.Digest = "sha256:" + strings.Repeat("f", 64)
					}
					badRef, err := delivery.PushDocumentArtifactWithSubject(t.Context(), repo, sbom.BundleMediaType, bad, &badSubject, options.Registry)
					if err != nil {
						t.Fatal(err)
					}
					ref, _ := name.NewDigest(badRef, name.Insecure)
					d, err := remote.Get(ref, remote.WithContext(exportRegistryFixtureContext(t)))
					// The loopback registry is anonymous; no ambient authentication is needed.
					if err != nil {
						t.Fatal(err)
					}
					hash, _ := v1.NewHash(ref.DigestStr())
					forced = append(forced, v1.Descriptor{MediaType: types.OCIManifestSchema1, Digest: hash, Size: int64(len(d.Manifest)), ArtifactType: sbom.BundleMediaType, Annotations: map[string]string{"dev.sigstore.bundle.predicateType": sign.ReleaseExportPredicateType}})
				}
				ref, _ := name.NewDigest(bundleRef, name.Insecure)
				d, err := remote.Get(ref, remote.WithContext(exportRegistryFixtureContext(t)))
				if err != nil {
					t.Fatal(err)
				}
				hash, _ := v1.NewHash(ref.DigestStr())
				forced = append(forced, v1.Descriptor{MediaType: types.OCIManifestSchema1, Digest: hash, Size: int64(len(d.Manifest)), ArtifactType: sbom.BundleMediaType})
				if tc.name == "explicit beyond limit" {
					bundleInput = "oci://" + bundleRef
				}
			}
			published.Store(&exportDiscoveryFixtureState{descriptors: forced})
			calls := 0
			runner := sign.RunnerFunc(func(context.Context, string, []string, io.Writer, io.Writer) error { calls++; return nil })
			got, err := verifyReleaseExportFilesWith(t.Context(), runner, reference, exportTestIdentity, exportTestIssuer, fileInput, bundleInput, options)
			if tc.code != "" {
				requireLifecycleCode(t, err, tc.code)
				if !reflect.DeepEqual(got, ReleaseExportVerification{}) {
					t.Fatal("refused export returned bytes")
				}
				if tc.name == "candidate limit" && calls != 32 {
					t.Fatalf("searched %d candidates", calls)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got.File, file) || got.Predicate != statement.Predicate {
				t.Fatalf("verification changed export: %+v", got)
			}
			if strings.HasPrefix(bundleInput, "oci://") || bundleInput == "" {
				if got.BundleReference != "oci://"+bundleRef {
					t.Fatalf("wrong winning bundle: %s", got.BundleReference)
				}
			}
			if tc.name == "bad candidate before trusted" && calls != 2 {
				t.Fatalf("searched %d candidates", calls)
			}
			if tc.name == "wrong subject before good" && calls != 1 {
				t.Fatalf("wrong-subject candidate reached cosign: calls=%d", calls)
			}
		})
	}
}

func TestReleaseExportDiscoveryCandidateFailures(t *testing.T) {
	for _, tc := range []struct {
		name  string
		code  e.Code
		calls int
	}{
		{"denied only", e.CodeFetchFailed, 0},
		{"denied then good", "", 1},
		{"unpinned then malformed", e.CodeUnpinnedInput, 1},
		{"capability then malformed", e.CodeEngineCapability, 1},
		{"policy then malformed", e.CodeTrustPolicyMissing, 1},
		{"timeout then malformed", e.CodeTimeout, 1},
		{"internal then malformed", e.CodeInternal, 1},
		{"usage then malformed", e.CodeUsage, 1},
		{"canceled between candidates", e.CodeTimeout, 1},
		{"matching predicate byte budget", e.CodeSignatureInvalid, 1},
		{"denied blob", e.CodeFetchFailed, 0},
		{"unrelated predicate byte budget", "", 1},
		{"total response byte budget", e.CodeSignatureInvalid, 0},
		{"wrong size only", e.CodeVerifyFailed, 0},
		{"wrong size then good", "", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			handler := registry.New(registry.Logger(log.New(io.Discard, "", 0)), registry.WithReferrersSupport(true))
			var forced []v1.Descriptor
			var published atomic.Pointer[exportDiscoveryFixtureState]
			denied := ""
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				state := published.Load()
				if state != nil && state.denied != "" && r.Method == http.MethodGet && (strings.HasSuffix(r.URL.Path, "/manifests/"+state.denied) || strings.HasSuffix(r.URL.Path, "/blobs/"+state.denied)) {
					w.WriteHeader(http.StatusForbidden)
					return
				}
				if state != nil && state.descriptors != nil && r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/referrers/") {
					w.Header().Set("Content-Type", string(types.OCIImageIndex))
					_ = json.NewEncoder(w).Encode(v1.IndexManifest{SchemaVersion: 2, MediaType: types.OCIImageIndex, Manifests: state.descriptors})
					return
				}
				handler.ServeHTTP(w, r)
			}))
			defer server.Close()
			repo := strings.TrimPrefix(server.URL, "http://") + "/exports/install"
			opts := ReleaseExportVerificationOptions{ConsumerOptions: ConsumerOptions{Registry: delivery.RegistryOptions{PlainHTTP: true, Anonymous: true}}}
			file := []byte("release: test\n")
			if tc.name == "total response byte budget" {
				file = bytes.Repeat([]byte{'x'}, maxReleaseExportFileBytes)
			}
			statement := exportTestStatement(file)
			bundle := exportTestBundle(t, exportTestCanonical(t, statement), exportTestIdentity, exportTestIssuer)
			fileRef, err := delivery.PushDocumentArtifact(t.Context(), repo, releaseexport.FileMediaType, file, opts.Registry)
			if err != nil {
				t.Fatal(err)
			}
			subject, err := delivery.DescribeDocumentArtifact(file, releaseexport.FileMediaType)
			if err != nil {
				t.Fatal(err)
			}
			publish := func(raw []byte, hint bool) string {
				t.Helper()
				ref, err := delivery.PushDocumentArtifactWithSubject(t.Context(), repo, sbom.BundleMediaType, raw, &subject, opts.Registry)
				if err != nil {
					t.Fatal(err)
				}
				digest, err := name.NewDigest(ref, name.Insecure)
				if err != nil {
					t.Fatal(err)
				}
				desc, err := remote.Get(digest, remote.WithContext(exportRegistryFixtureContext(t)))
				if err != nil {
					t.Fatal(err)
				}
				d := v1.Descriptor{MediaType: types.OCIManifestSchema1, Digest: desc.Digest, Size: int64(len(desc.Manifest)), ArtifactType: sbom.BundleMediaType}
				if hint {
					d.Annotations = map[string]string{"dev.sigstore.bundle.predicateType": sign.ReleaseExportPredicateType}
				}
				forced = append(forced, d)
				return digest.DigestStr()
			}
			switch tc.name {
			case "wrong size only", "wrong size then good":
				publish(append(bytes.Clone(bundle), ' '), true)
				forced[0].Size++
				if tc.name == "wrong size then good" {
					publish(bundle, false)
				}
			case "denied blob":
				publish(bundle, true)
				digest, _ := name.NewDigest(repo+"@"+forced[0].Digest.String(), name.Insecure)
				image, err := remote.Image(digest, remote.WithContext(exportRegistryFixtureContext(t)))
				if err != nil {
					t.Fatal(err)
				}
				manifest, err := image.Manifest()
				if err != nil {
					t.Fatal(err)
				}
				denied = manifest.Layers[0].Digest.String()
			case "denied only", "denied then good":
				bad := append(bytes.Clone(bundle), ' ')
				denied = publish(bad, true)
				if tc.name == "denied then good" {
					publish(bundle, false)
				}
			case "unpinned then malformed", "capability then malformed", "policy then malformed", "timeout then malformed", "internal then malformed", "usage then malformed", "canceled between candidates":
				publish(bundle, true)
				publish([]byte("malformed"), false)
			case "unrelated predicate byte budget", "total response byte budget", "matching predicate byte budget":
				other := statement
				other.PredicateType = "https://other.example.invalid/predicate"
				if tc.name == "matching predicate byte budget" {
					other.PredicateType = sign.ReleaseExportPredicateType
				}
				payload, err := json.Marshal(other)
				if err != nil {
					t.Fatal(err)
				}
				initial := exportTestBundle(t, payload, exportTestIdentity, exportTestIssuer)
				targetSize := maxReleaseExportBundleBytes - 512
				if tc.name == "total response byte budget" {
					targetSize = 7 << 20
				}
				padding := (targetSize - len(initial)) * 3 / 4
				payload = append(payload, bytes.Repeat([]byte{' '}, padding)...)
				large := exportTestBundle(t, payload, exportTestIdentity, exportTestIssuer)
				if len(large) > maxReleaseExportBundleBytes || (tc.name != "total response byte budget" && len(large)+len(bundle) <= maxReleaseExportBundleBytes) {
					t.Fatalf("fixture does not exceed combined predicate budget: %d + %d", len(large), len(bundle))
				}
				if tc.name == "total response byte budget" {
					// The file plus these unrelated bundles exceeds 64 MiB;
					// the bundles alone fit. All precede the eligible bundle.
					for i := range 7 {
						publish(append(bytes.Clone(large), bytes.Repeat([]byte{' '}, i)...), true)
					}
				} else {
					publish(large, true)
				} // Hints cannot choose the accounting predicate.
				publish(bundle, false)
			}
			published.Store(&exportDiscoveryFixtureState{descriptors: forced, denied: denied})
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			calls := 0
			runner := sign.RunnerFunc(func(context.Context, string, []string, io.Writer, io.Writer) error {
				calls++
				if tc.name == "unpinned then malformed" {
					return e.New(e.CodeUnpinnedInput, "synthetic executable pin mismatch")
				}
				if tc.name == "canceled between candidates" {
					cancel()
					return e.New(e.CodeSignatureInvalid, "candidate failed while operation canceled")
				}
				for _, code := range []struct {
					name string
					code e.Code
				}{
					{"capability then malformed", e.CodeEngineCapability}, {"policy then malformed", e.CodeTrustPolicyMissing}, {"timeout then malformed", e.CodeTimeout}, {"internal then malformed", e.CodeInternal}, {"usage then malformed", e.CodeUsage},
				} {
					if tc.name == code.name {
						return e.New(code.code, "synthetic tool refusal")
					}
				}
				if tc.name == "matching predicate byte budget" {
					return e.New(e.CodeSignatureInvalid, "try next matching candidate")
				}
				return nil
			})
			got, err := verifyReleaseExportFilesWith(ctx, runner, statement.Predicate.Release, exportTestIdentity, exportTestIssuer, "oci://"+fileRef, "", opts)
			if tc.code != "" {
				requireLifecycleCode(t, err, tc.code)
				if len(got.File) != 0 {
					t.Fatal("failure returned file")
				}
				if tc.name == "denied only" {
					var response *transport.Error
					if !errors.As(err, &response) || response.StatusCode != http.StatusForbidden {
						t.Fatalf("lost transport cause: %v", err)
					}
				}
			} else if err != nil || !bytes.Equal(got.File, file) {
				t.Fatalf("file=%q error=%v", got.File, err)
			}
			if calls != tc.calls {
				t.Fatalf("calls=%d, want=%d", calls, tc.calls)
			}
		})
	}
}

// Published only once fixture assembly is complete. Handlers never share the
// mutable descriptors or phase flags used while constructing registry history.
type exportDiscoveryFixtureState struct {
	descriptors []v1.Descriptor
	denied      string
}

func exportRegistryFixtureContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func TestReleaseExportCandidateContextBeforeRead(t *testing.T) {
	for _, canceled := range []bool{false, true} {
		t.Run(fmt.Sprint(canceled), func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if canceled {
				cancel()
			}
			// The malformed descriptor must not be examined after cancellation,
			// even when the transport context has its own remaining budget.
			_, raw, err := readReleaseExportCandidate(ctx, t.Context(), delivery.DocumentReferrer{Reference: "invalid", ManifestSize: 0}, "", nil, delivery.RegistryOptions{})
			want := e.CodeVerifyFailed
			if canceled {
				want = e.CodeTimeout
			}
			requireLifecycleCode(t, err, want)
			if raw != nil {
				t.Fatal("refusal returned candidate bytes")
			}
		})
	}
}
