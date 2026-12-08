// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package delivery

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/registry"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/partial"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/types"
)

func TestDocumentFallbackPublicationResponseLimit(t *testing.T) {
	for _, tc := range []struct {
		name    string
		chunked bool
	}{
		{"declared length", false},
		{"undeclared stream", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			subject, err := DescribeDocumentArtifact([]byte("file"), "application/test")
			if err != nil {
				t.Fatal(err)
			}
			fallbackPath := "/v2/docs/manifests/" + strings.Replace(subject.Digest, ":", "-", 1)
			index := `{"schemaVersion":2,"mediaType":"application/vnd.oci.image.index.v1+json","manifests":[],"annotations":{"padding":"` + strings.Repeat("x", 4<<20) + `"}}`
			var reads, puts atomic.Int32
			handler := registry.New(registry.Logger(log.New(io.Discard, "", 0)), registry.WithReferrersSupport(false))
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == fallbackPath && r.Method == http.MethodGet {
					reads.Add(1)
					w.Header().Set("Content-Type", string(types.OCIImageIndex))
					if tc.chunked {
						w.(http.Flusher).Flush()
					} else {
						w.Header().Set("Content-Length", fmt.Sprint(len(index)))
					}
					_, _ = io.WriteString(w, index)
					return
				}
				if r.URL.Path == fallbackPath && r.Method == http.MethodPut {
					puts.Add(1)
				}
				handler.ServeHTTP(w, r)
			}))
			defer server.Close()
			repo := strings.TrimPrefix(server.URL, "http://") + "/docs"
			_, err = PushDocumentArtifactWithSubject(documentFixtureContext(t), repo, "application/bundle", []byte("bundle"), &subject, RegistryOptions{PlainHTTP: true, Anonymous: true})
			assertRegistryCode(t, err, e.CodeSignatureInvalid)
			if reads.Load() != 1 || puts.Load() != 0 {
				t.Fatalf("fallback GETs=%d PUTs=%d, want 1 GET and no PUT", reads.Load(), puts.Load())
			}
		})
	}
}

func TestDocumentFallbackPublicationReferrersProbeUnchanged(t *testing.T) {
	publication := &documentFallbackPublication{}
	ctx := context.WithValue(t.Context(), documentFallbackPublicationKey{}, publication)
	body := io.NopCloser(strings.NewReader(strings.Repeat("x", 4<<20+1)))
	tr := documentReadTransport{base: documentTestTransport(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Link": []string{"</next>; rel=next"}}, ContentLength: 4<<20 + 1, Body: body}, nil
	})}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://registry.example.invalid/v2/docs/referrers/sha256:abc", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := tr.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.Body != body || resp.Header.Get("Link") == "" || publication.used.Load() {
		t.Fatal("publication Referrers probe response or fallback observation changed")
	}
}

func TestDocumentFallbackPublicationReadback(t *testing.T) {
	for _, tc := range []struct {
		name     string
		api      bool
		losses   int32
		wantPuts int32
		code     e.Code
	}{
		{"fallback retained", false, 0, 1, ""},
		{"lost update repaired", false, 1, 2, ""},
		{"always losing", false, 100, 4, e.CodeUnavailable},
		{"referrers API unchanged", true, 100, 0, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			subject, err := DescribeDocumentArtifact([]byte("file"), "application/test")
			if err != nil {
				t.Fatal(err)
			}
			const media = "application/bundle"
			image, err := documentTransportImageWithSubject([]byte("other job"), media, &subject)
			if err != nil {
				t.Fatal(err)
			}
			other, err := partial.Descriptor(image)
			if err != nil {
				t.Fatal(err)
			}
			other.Annotations = map[string]string{"job": "other"}
			// A later writer adds a different artifact family. Repair must re-read
			// and retain it too, rather than writing the first readback snapshot.
			lateImage, err := documentTransportImageWithSubject([]byte("late job"), "application/other", &subject)
			if err != nil {
				t.Fatal(err)
			}
			lateDescriptor, err := partial.Descriptor(lateImage)
			if err != nil {
				t.Fatal(err)
			}
			late := *lateDescriptor
			late.Annotations = map[string]string{"job": "late"}
			indexBytes := func(descriptors ...v1.Descriptor) []byte {
				raw, err := canonical.Marshal(v1.IndexManifest{SchemaVersion: 2, MediaType: types.OCIImageIndex, Manifests: descriptors})
				if err != nil {
					t.Fatal(err)
				}
				return raw
			}
			firstVersion := indexBytes(*other)
			lateVersion := indexBytes(*other, late)
			fallbackPath := "/v2/docs/manifests/" + strings.Replace(subject.Digest, ":", "-", 1)
			var puts, reads, apiReads, bundlePuts atomic.Int32
			var armed atomic.Bool
			handler := registry.New(registry.Logger(log.New(io.Discard, "", 0)), registry.WithReferrersSupport(tc.api))
			replace := func(r *http.Request, raw []byte) {
				request := r.Clone(r.Context())
				request.Method = http.MethodPut
				request.Body = io.NopCloser(bytes.NewReader(raw))
				request.ContentLength = int64(len(raw))
				request.Header = r.Header.Clone()
				request.Header.Set("Content-Type", string(types.OCIImageIndex))
				response := httptest.NewRecorder()
				handler.ServeHTTP(response, request)
				if response.Code != http.StatusCreated {
					t.Errorf("competing write: HTTP %d: %s", response.Code, response.Body)
				}
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if !armed.Load() {
					handler.ServeHTTP(w, r)
					return
				}
				if strings.Contains(r.URL.Path, "/referrers/") {
					apiReads.Add(1)
					if tc.api {
						// Publication's native API probe ignores the response body
						// and pagination; fallback verification must not change it.
						w.Header().Set("Link", "</next>; rel=next")
					}
				}
				if r.Method == http.MethodPut && strings.Contains(r.URL.Path, "/manifests/sha256:") {
					bundlePuts.Add(1)
				}
				if r.URL.Path != fallbackPath {
					handler.ServeHTTP(w, r)
					return
				}
				// Buffer our response so the competing write completes strictly
				// between our successful PUT and our subsequent readback.
				response := httptest.NewRecorder()
				handler.ServeHTTP(response, r)
				if r.Method == http.MethodPut && puts.Add(1) <= tc.losses {
					replace(r, firstVersion)
				}
				if r.Method == http.MethodGet && reads.Add(1) == 2 && tc.losses == 1 {
					replace(r, lateVersion)
				}
				for key, values := range response.Header() {
					w.Header()[key] = values
				}
				w.WriteHeader(response.Code)
				_, _ = w.Write(response.Body.Bytes())
			}))
			defer server.Close()
			opts := RegistryOptions{PlainHTTP: true, Anonymous: true}
			repo := strings.TrimPrefix(server.URL, "http://") + "/docs"
			for _, job := range []struct{ media, raw string }{{media, "other job"}, {"application/other", "late job"}} {
				if _, err := PushDocumentArtifactWithSubject(t.Context(), repo, job.media, []byte(job.raw), &subject, opts); err != nil {
					t.Fatal(err)
				}
			}
			armed.Store(true)
			ref, err := PushDocumentArtifactWithSubject(t.Context(), repo, media, []byte("our job"), &subject, opts)
			if tc.code != "" {
				assertRegistryCode(t, err, tc.code)
				if !strings.Contains(err.Error(), subject.Digest) || !strings.Contains(err.Error(), strings.TrimPrefix(ref, repo+"@")) {
					t.Fatalf("error omits subject or bundle: %v", err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			if puts.Load() != tc.wantPuts || bundlePuts.Load() != 1 || apiReads.Load() != 1 {
				t.Fatalf("fallback PUTs=%d want %d; bundle PUTs=%d; API reads=%d", puts.Load(), tc.wantPuts, bundlePuts.Load(), apiReads.Load())
			}
			if tc.api && reads.Load() != 0 {
				t.Fatal("Referrers API publication touched fallback index")
			}
			subjectRef, err := name.NewDigest(repo+"@"+subject.Digest, name.Insecure)
			if err != nil {
				t.Fatal(err)
			}
			index, err := remote.Referrers(subjectRef, registryOptions(documentFixtureContext(t), opts)...)
			if err != nil {
				t.Fatal(err)
			}
			manifest, err := index.IndexManifest()
			if err != nil {
				t.Fatal(err)
			}
			var ours int
			for _, descriptor := range manifest.Manifests {
				if descriptor.Digest.String() == strings.TrimPrefix(ref, repo+"@") {
					ours++
					if descriptor.ArtifactType != media {
						t.Fatal("wrong bundle artifact type")
					}
				}
				if tc.losses == 1 && descriptor.Digest == other.Digest && !reflect.DeepEqual(descriptor, *other) {
					t.Fatal("repair changed another job's descriptor")
				}
				if tc.losses == 1 && descriptor.Digest == late.Digest && !reflect.DeepEqual(descriptor, late) {
					t.Fatal("repair changed the late descriptor")
				}
			}
			if tc.code == "" && ours != 1 || tc.code != "" && ours != 0 || tc.losses == 1 && len(manifest.Manifests) != 3 {
				t.Fatalf("unexpected fallback membership: %+v", manifest.Manifests)
			}
			if tc.code == "" {
				if _, err := PullDocumentArtifactWithSubject(t.Context(), ref, media, 1024, &subject, opts); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestDocumentFallbackPublicationDescriptorBound(t *testing.T) {
	for _, tc := range []struct {
		name       string
		count      int
		attached   bool
		concurrent bool
		code       e.Code
	}{
		{name: "255 to 256", count: 255},
		{name: "full index", count: 256, code: e.CodeVerifyFailed},
		{name: "full index already attached", count: 255, attached: true},
		{name: "concurrent writer fills index before repair", count: 255, concurrent: true, code: e.CodeVerifyFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			subject, err := DescribeDocumentArtifact([]byte("file"), "application/test")
			if err != nil {
				t.Fatal(err)
			}
			index := v1.IndexManifest{SchemaVersion: 2, MediaType: types.OCIImageIndex}
			for i := range tc.count {
				hash, err := v1.NewHash(fmt.Sprintf("sha256:%064x", i+1))
				if err != nil {
					t.Fatal(err)
				}
				index.Manifests = append(index.Manifests, v1.Descriptor{MediaType: types.OCIManifestSchema1, Digest: hash, Size: 512, ArtifactType: "application/other"})
			}
			if tc.attached {
				image, err := documentTransportImageWithSubject([]byte("our bundle"), "application/bundle", &subject)
				if err != nil {
					t.Fatal(err)
				}
				descriptor, err := partial.Descriptor(image)
				if err != nil {
					t.Fatal(err)
				}
				index.Manifests = append(index.Manifests, *descriptor)
			}
			raw, err := canonical.Marshal(index)
			if err != nil {
				t.Fatal(err)
			}
			fallbackPath := "/v2/docs/manifests/" + strings.Replace(subject.Digest, ":", "-", 1)
			handler := registry.New(registry.Logger(log.New(io.Discard, "", 0)), registry.WithReferrersSupport(false))
			var puts atomic.Int32
			var storedIndex atomic.Value
			storedIndex.Store(raw)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != fallbackPath {
					handler.ServeHTTP(w, r)
					return
				}
				w.Header().Set("Content-Type", string(types.OCIImageIndex))
				switch r.Method {
				case http.MethodGet:
					_, _ = w.Write(storedIndex.Load().([]byte))
				case http.MethodPut:
					puts.Add(1)
					replacement, readErr := io.ReadAll(r.Body)
					if readErr != nil {
						t.Error(readErr)
						w.WriteHeader(http.StatusInternalServerError)
						return
					}
					// Model another writer filling the index and winning immediately after our
					// PUT. Repair must refuse a 257th entry without dropping their descriptors.
					if tc.concurrent {
						hash, _ := v1.NewHash(fmt.Sprintf("sha256:%064x", 1000))
						competing := index.DeepCopy()
						competing.Manifests = append(competing.Manifests, v1.Descriptor{MediaType: types.OCIManifestSchema1, Digest: hash, Size: 512, ArtifactType: "application/other"})
						replacement, readErr = canonical.Marshal(competing)
						if readErr != nil {
							t.Error(readErr)
							w.WriteHeader(http.StatusInternalServerError)
							return
						}
					}
					storedIndex.Store(replacement)
					w.WriteHeader(http.StatusCreated)
				default:
					w.WriteHeader(http.StatusMethodNotAllowed)
				}
			}))
			defer server.Close()
			opts := RegistryOptions{PlainHTTP: true, Anonymous: true}
			repo := strings.TrimPrefix(server.URL, "http://") + "/docs"
			tag, err := name.NewTag(repo+":"+strings.Replace(subject.Digest, ":", "-", 1), name.Insecure)
			if err != nil {
				t.Fatal(err)
			}
			ref, err := PushDocumentArtifactWithSubject(documentFixtureContext(t), repo, "application/bundle", []byte("our bundle"), &subject, opts)
			if tc.code != "" {
				assertRegistryCode(t, err, tc.code)
			} else if err != nil {
				t.Fatal(err)
			}
			stored, err := remote.Get(tag, registryOptions(documentFixtureContext(t), opts)...)
			if err != nil {
				t.Fatal(err)
			}
			finalIndex, err := v1.ParseIndexManifest(bytes.NewReader(stored.Manifest))
			if err != nil {
				t.Fatal(err)
			}
			if len(finalIndex.Manifests) != 256 {
				t.Fatalf("stored %d descriptors", len(finalIndex.Manifests))
			}
			wantPuts := int32(1)
			if tc.count == 256 || tc.attached {
				wantPuts = 0
			}
			if puts.Load() != wantPuts {
				t.Fatalf("got %d fallback PUTs, want %d", puts.Load(), wantPuts)
			}
			if tc.code != "" {
				for _, descriptor := range finalIndex.Manifests {
					if strings.HasSuffix(ref, "@"+descriptor.Digest.String()) {
						t.Fatal("rejected merge wrote our descriptor")
					}
				}
			}
		})
	}
}
