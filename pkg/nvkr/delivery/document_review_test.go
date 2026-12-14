// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package delivery

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/registry"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/types"
)

func TestDocumentRedirectBounds(t *testing.T) {
	for _, tc := range []struct {
		name, path         string
		limit              int
		publication, probe bool
	}{
		{"manifest", "/v2/docs/manifests/sha256:abc", 1 << 20, false, false},
		{"referrers", "/v2/docs/referrers/sha256:abc", 4 << 20, false, false},
		{"fallback", "/v2/docs/manifests/sha256-abc", 4 << 20, true, false},
		{"publication probe", "/v2/docs/referrers/sha256:abc", 4 << 20, true, true},
	} {
		for _, streamed := range []bool{false, true} {
			for _, destination := range []string{"/storage/object", "/v2/docs/referrers/decoy"} {
				t.Run(fmt.Sprintf("%s/%t/%s", tc.name, streamed, destination), func(t *testing.T) {
					// Exercise net/http's redirect chain, including a second hop whose path
					// does not retain the original Distribution endpoint.
					server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						if r.URL.Path == tc.path {
							http.Redirect(w, r, "/intermediate", http.StatusTemporaryRedirect)
							return
						}
						if r.URL.Path == "/intermediate" {
							http.Redirect(w, r, destination, http.StatusTemporaryRedirect)
							return
						}
						if streamed {
							w.(http.Flusher).Flush()
						} else {
							w.Header().Set("Content-Length", fmt.Sprint(tc.limit+1))
						}
						_, _ = io.Copy(w, io.LimitReader(strings.NewReader(strings.Repeat("x", tc.limit+1)), int64(tc.limit+1)))
					}))
					defer server.Close()
					ctx := documentFixtureContext(t)
					if tc.publication {
						ctx = context.WithValue(ctx, documentFallbackPublicationKey{}, &documentFallbackPublication{})
					}
					req, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+tc.path, nil)
					if err != nil {
						t.Fatal(err)
					}
					client := &http.Client{Transport: documentReadTransport{base: http.DefaultTransport}}
					response, err := client.Do(req)
					var raw []byte
					if response != nil {
						raw, err = io.ReadAll(response.Body)
						_ = response.Body.Close()
					}
					if tc.probe {
						if err != nil || len(raw) != tc.limit+1 {
							t.Fatalf("probe was bounded: len=%d err=%v", len(raw), err)
						}
					} else {
						assertRegistryCode(t, err, e.CodeSignatureInvalid)
					}
				})
			}
		}
	}
}

func TestDocumentAuthorityValidationEdges(t *testing.T) {
	t.Setenv("SSL_CERT_FILE", "")
	t.Setenv("SSL_CERT_DIR", "")
	for _, tc := range []struct {
		name, host, realm string
		http              bool
		code              e.Code
	}{
		{"GHCR token", "ghcr.io", "https://ghcr.io/token", false, ""},
		{"foreign token", "registry.example.test", "https://registry.example.test/token", false, e.CodeUsage},
		{"explicit JWT realm", "registry.example.test", "https://identity.example.test/jwt/auth", false, ""},
		{"loopback token", "127.0.0.1:12345", "https://gitlab.com/jwt/auth", true, e.CodeUsage},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := (RegistryOptions{Anonymous: true, PlainHTTP: tc.http, IsolatedTransport: !tc.http, Authority: &RegistryAuthority{RegistryHost: tc.host, TokenEndpoint: tc.realm, Repositories: []string{tc.host + "/docs"}}}).Validate()
			if tc.code != "" {
				assertRegistryCode(t, err, tc.code)
			} else if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestDocumentReferrerSizeAdmissionBeforeNetwork(t *testing.T) {
	for _, size := range []int64{0, -1, (1 << 20) + 1} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			// Invalid reference and options make a removed early size refusal observable.
			_, err := PullDocumentReferrer(t.Context(), DocumentReferrer{Reference: "invalid", ManifestSize: size}, "application/bundle", 1024, nil, RegistryOptions{Anonymous: true, Username: "invalid"})
			assertRegistryCode(t, err, e.CodeVerifyFailed)
		})
	}
}

func TestDocumentFallbackDescriptorChecks(t *testing.T) {
	hash, _ := v1.NewHash("sha256:" + strings.Repeat("a", 64))
	expected := v1.Descriptor{Digest: hash, Size: 512, MediaType: types.OCIManifestSchema1, ArtifactType: "application/bundle"}
	for _, kind := range []string{"exact", "absent", "media type", "size", "artifact type", "URL", "data", "duplicate"} {
		t.Run(kind, func(t *testing.T) {
			descriptor := expected
			switch kind {
			case "media type":
				descriptor.MediaType = types.OCIImageIndex
			case "size":
				descriptor.Size++
			case "artifact type":
				descriptor.ArtifactType = "application/other"
			case "URL":
				descriptor.URLs = []string{"https://example.invalid"}
			case "data":
				descriptor.Data = []byte("inline")
			}
			index := &v1.IndexManifest{Manifests: []v1.Descriptor{descriptor}}
			if kind == "absent" {
				index.Manifests = nil
			}
			if kind == "duplicate" {
				index.Manifests = append(index.Manifests, descriptor)
			}
			present, err := documentFallbackContains(index, expected)
			if kind == "exact" || kind == "absent" {
				if err != nil || present != (kind == "exact") {
					t.Fatalf("present=%t err=%v", present, err)
				}
			} else {
				assertRegistryCode(t, err, e.CodeVerifyFailed)
				if present {
					t.Fatal("invalid descriptor accepted")
				}
			}
		})
	}
}

func TestDocumentFallbackReadAndMergeBounds(t *testing.T) {
	for _, kind := range []string{"read count", "read subject", "merge count", "merge bytes"} {
		t.Run(kind, func(t *testing.T) {
			image, err := documentTransportImage([]byte("bundle"), "application/bundle")
			if err != nil {
				t.Fatal(err)
			}
			index := v1.IndexManifest{SchemaVersion: 2, MediaType: types.OCIImageIndex}
			count := 256
			if kind == "read count" {
				count = 257
			}
			if kind == "read subject" {
				subjectHash, _ := v1.NewHash("sha256:" + strings.Repeat("f", 64))
				index.Subject = &v1.Descriptor{MediaType: types.OCIManifestSchema1, Digest: subjectHash, Size: 1}
				count = 0
			}
			if kind == "merge bytes" {
				count = 0
				index.Annotations = map[string]string{"padding": ""}
			}
			for i := range count {
				hash, _ := v1.NewHash(fmt.Sprintf("sha256:%064x", i+1))
				index.Manifests = append(index.Manifests, v1.Descriptor{Digest: hash, MediaType: types.OCIManifestSchema1, Size: 512})
			}
			raw, err := json.Marshal(index)
			if err != nil {
				t.Fatal(err)
			}
			if kind == "merge bytes" {
				index.Annotations["padding"] = strings.Repeat("x", (4<<20)-len(raw))
				raw, err = json.Marshal(index)
				if err != nil {
					t.Fatal(err)
				}
				if len(raw) != 4<<20 {
					t.Fatal("fixture must fill index bound")
				}
			}
			var puts atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v2/" {
					return
				}
				if r.Method == http.MethodPut {
					puts.Add(1)
					w.WriteHeader(http.StatusCreated)
					return
				}
				w.Header().Set("Content-Type", string(types.OCIImageIndex))
				_, _ = w.Write(raw)
			}))
			defer server.Close()
			tag, err := name.NewTag(strings.TrimPrefix(server.URL, "http://")+"/docs:sha256-"+strings.Repeat("b", 64), name.Insecure)
			if err != nil {
				t.Fatal(err)
			}
			opts := RegistryOptions{PlainHTTP: true, Anonymous: true}
			if strings.HasPrefix(kind, "read ") {
				_, err = readDocumentFallback(documentFixtureContext(t), tag, opts)
			} else {
				err = verifyDocumentFallback(documentFixtureContext(t), tag, image, opts)
			}
			assertRegistryCode(t, err, e.CodeVerifyFailed)
			if puts.Load() != 0 {
				t.Fatal("invalid index reached repair PUT")
			}
		})
	}
}

func TestDocumentFallbackBackoffCancellation(t *testing.T) {
	for _, cancelWait := range []bool{false, true} {
		t.Run(fmt.Sprint(cancelWait), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				if cancelWait {
					time.AfterFunc(10*time.Millisecond, cancel)
				}
				start := time.Now()
				err := waitDocumentFallback(ctx, 60*time.Millisecond)
				if cancelWait {
					assertRegistryCode(t, err, e.CodeTimeout)
					if elapsed := time.Since(start); elapsed != 10*time.Millisecond {
						t.Fatalf("cancellation delayed: %s", elapsed)
					}
				} else if err != nil || time.Since(start) != 60*time.Millisecond {
					t.Fatalf("backoff=%s err=%v", time.Since(start), err)
				}
			})
		})
	}
}

func TestDocumentBearerFallbackPublication(t *testing.T) {
	t.Setenv("SSL_CERT_FILE", "")
	t.Setenv("SSL_CERT_DIR", "")
	handler := registry.New(registry.Logger(log.New(io.Discard, "", 0)), registry.WithReferrersSupport(false))
	var tokens, fallbackGets, fallbackPuts atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/auth/token" {
			user, password, ok := r.BasicAuth()
			if !ok || user != "synthetic" || password != "synthetic" || (r.URL.Query().Get("scope") != "repository:docs:push,pull" && r.URL.Query().Get("scope") != "repository:docs:pull") {
				t.Errorf("wrong token auth/scope: %q", r.URL.RawQuery)
			}
			tokens.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"token":"synthetic-access"}`)
			return
		}
		if r.Header.Get("Authorization") != "Bearer synthetic-access" {
			w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer realm="https://%s/auth/token",service="test-registry"`, r.Host))
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if strings.Contains(r.URL.Path, "/manifests/sha256-") {
			if r.Method == http.MethodGet {
				fallbackGets.Add(1)
			}
			if r.Method == http.MethodPut {
				fallbackPuts.Add(1)
			}
		}
		handler.ServeHTTP(w, r)
	}))
	defer server.Close()
	host := strings.TrimPrefix(server.URL, "https://")
	opts := RegistryOptions{Username: "synthetic", Password: "synthetic", IsolatedTransport: true, CertificateAuthority: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})), Authority: &RegistryAuthority{RegistryHost: host, Repositories: []string{host + "/docs"}}}
	subject, err := DescribeDocumentArtifact([]byte("file"), "application/test")
	if err != nil {
		t.Fatal(err)
	}
	ref, err := PushDocumentArtifactWithSubject(documentFixtureContext(t), host+"/docs", "application/bundle", []byte("bundle"), &subject, opts)
	if err != nil {
		t.Fatal(err)
	}
	if ref == "" || tokens.Load() == 0 || fallbackGets.Load() < 2 || fallbackPuts.Load() != 1 {
		t.Fatalf("ref=%s tokens=%d GETs=%d PUTs=%d", ref, tokens.Load(), fallbackGets.Load(), fallbackPuts.Load())
	}
}
