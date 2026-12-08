// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package delivery

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/registry"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/types"
)

func TestDocumentSubjectRoundTrip(t *testing.T) {
	for _, api := range []bool{true, false} {
		t.Run(fmt.Sprintf("referrers-api=%t", api), func(t *testing.T) {
			server := httptest.NewServer(registry.New(registry.Logger(log.New(io.Discard, "", 0)), registry.WithReferrersSupport(api)))
			defer server.Close()
			options := RegistryOptions{PlainHTTP: true, Anonymous: true}
			repo := strings.TrimPrefix(server.URL, "http://") + "/exports/install"
			media := "application/vnd.nvkr.test-document.v1+yaml"
			bundleMedia := "application/vnd.dev.sigstore.bundle.v0.3+json"
			file, bundle := []byte("file: unchanged\n"), []byte(`{"bundle":"synthetic"}`)
			fileRef, err := PushDocumentArtifact(t.Context(), repo, media, file, options)
			if err != nil {
				t.Fatal(err)
			}
			subject, err := DescribeDocumentArtifact(file, media)
			if err != nil {
				t.Fatal(err)
			}
			if fileRef != repo+"@"+subject.Digest {
				t.Fatal("file descriptor does not reproduce reference")
			}
			bundleRef, err := PushDocumentArtifactWithSubject(t.Context(), repo, bundleMedia, bundle, &subject, options)
			if err != nil {
				t.Fatal(err)
			}
			ref, _ := name.NewDigest(bundleRef, name.Insecure)
			desc, err := remote.Get(ref, registryOptions(t.Context(), options)...)
			if err != nil {
				t.Fatal(err)
			}
			var manifest v1.Manifest
			if err := json.Unmarshal(desc.Manifest, &manifest); err != nil {
				t.Fatal(err)
			}
			if manifest.Subject == nil || manifest.Subject.Digest.String() != subject.Digest || manifest.Subject.MediaType != types.MediaType(subject.MediaType) || manifest.Subject.Size != subject.Size || len(manifest.Layers) != 1 || manifest.Config.MediaType != types.MediaType(bundleMedia) || manifest.Layers[0].MediaType != types.MediaType(bundleMedia) {
				t.Fatalf("wrong wrapper: %+v", manifest)
			}
			for _, tc := range []struct {
				name     string
				expected *DocumentSubject
				code     e.Code
			}{
				{"exact", &subject, ""}, {"missing", nil, e.CodeVerifyFailed},
				{"wrong digest", &DocumentSubject{MediaType: subject.MediaType, Digest: "sha256:" + strings.Repeat("a", 64), Size: subject.Size}, e.CodeVerifyFailed},
				{"wrong size", &DocumentSubject{MediaType: subject.MediaType, Digest: subject.Digest, Size: subject.Size + 1}, e.CodeVerifyFailed},
			} {
				t.Run(tc.name, func(t *testing.T) {
					got, err := PullDocumentArtifactWithSubject(t.Context(), bundleRef, bundleMedia, 1024, tc.expected, options)
					if tc.code != "" {
						assertRegistryCode(t, err, tc.code)
						if got != nil {
							t.Fatal("failure returned bytes")
						}
						return
					}
					if err != nil || !bytes.Equal(got, bundle) {
						t.Fatalf("got %s: %v", got, err)
					}
				})
			}
			refs, err := DocumentReferrers(t.Context(), fileRef, bundleMedia, "predicate", 32, options)
			if err != nil || !slices.Equal(refs, []string{bundleRef}) {
				t.Fatalf("refs=%v err=%v", refs, err)
			}
			again, err := PushDocumentArtifact(t.Context(), repo, media, file, options)
			if err != nil || again != fileRef {
				t.Fatal("file reference changed", err)
			}
			if !api {
				tag := strings.Replace(subject.Digest, ":", "-", 1)
				ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
				defer cancel()
				request, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+"/v2/exports/install/manifests/"+tag, nil)
				if err != nil {
					t.Fatal(err)
				}
				resp, err := http.DefaultClient.Do(request)
				if err != nil {
					t.Fatal(err)
				}
				_ = resp.Body.Close()
				if resp.StatusCode != http.StatusOK {
					t.Fatalf("fallback index missing: %d", resp.StatusCode)
				}
			}
		})
	}
}

func TestDocumentReferrersAdmissionAndOrdering(t *testing.T) {
	media := "application/vnd.dev.sigstore.bundle.v0.3+json"
	descriptor := func(n int, hint bool) v1.Descriptor {
		hash, _ := v1.NewHash(fmt.Sprintf("sha256:%064x", n))
		d := v1.Descriptor{MediaType: types.OCIManifestSchema1, Digest: hash, Size: 512, ArtifactType: media}
		if hint {
			d.Annotations = map[string]string{"dev.sigstore.bundle.predicateType": "wanted"}
		}
		return d
	}
	for _, tc := range []struct {
		name  string
		count int
		code  e.Code
	}{
		{"ordered", 3, ""}, {"truncated search", 33, ""}, {"descriptor limit", 257, e.CodeSignatureInvalid},
		{"duplicate", 2, e.CodeSignatureInvalid}, {"external descriptor", 1, e.CodeSignatureInvalid},
		{"other artifact", 1, ""}, {"pagination", 1, e.CodeSignatureInvalid}, {"oversized index", 1, e.CodeSignatureInvalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			manifests := make([]v1.Descriptor, tc.count)
			for i := range manifests {
				manifests[i] = descriptor(tc.count-i, i == 0)
			}
			switch tc.name {
			case "duplicate":
				manifests[1] = manifests[0]
			case "external descriptor":
				manifests[0].URLs = []string{"https://must-not-fetch.invalid"}
			case "other artifact":
				manifests[0].ArtifactType = "other"
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v2/" {
					w.WriteHeader(http.StatusOK)
					return
				}
				w.Header().Set("Content-Type", string(types.OCIImageIndex))
				if tc.name == "pagination" {
					w.Header().Set("Link", "</another-page>; rel=next")
				}
				if tc.name == "oversized index" {
					_, _ = io.WriteString(w, strings.Repeat(" ", 4<<20+1))
					return
				}
				_ = json.NewEncoder(w).Encode(v1.IndexManifest{SchemaVersion: 2, MediaType: types.OCIImageIndex, Manifests: manifests})
			}))
			defer server.Close()
			repo := strings.TrimPrefix(server.URL, "http://") + "/docs"
			refs, err := DocumentReferrers(t.Context(), repo+"@sha256:"+strings.Repeat("a", 64), media, "wanted", 32, RegistryOptions{PlainHTTP: true, Anonymous: true})
			if tc.code != "" {
				assertRegistryCode(t, err, tc.code)
				if refs != nil {
					t.Fatal("failure returned candidates")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if tc.name == "other artifact" {
				if len(refs) != 0 {
					t.Fatal(refs)
				}
				return
			}
			if len(refs) != min(32, tc.count) || refs[0] != repo+"@"+manifests[0].Digest.String() {
				t.Fatalf("wrong hint priority/bound: %v", refs)
			}
			if len(refs) > 2 && refs[1] > refs[2] {
				t.Fatal("digest order not normalized")
			}
		})
	}
}

func TestDocumentSubjectAdmission(t *testing.T) {
	for _, tc := range []struct {
		name    string
		ctx     context.Context
		subject *DocumentSubject
		code    e.Code
	}{
		{"nil context", nil, nil, e.CodeUsage},
		{"bad subject", t.Context(), &DocumentSubject{}, e.CodeVerifyFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := PushDocumentArtifactWithSubject(tc.ctx, "must-not-fetch.invalid/docs", "application/test", []byte("doc"), tc.subject, RegistryOptions{Anonymous: true})
			assertRegistryCode(t, err, tc.code)
		})
	}
}

func TestExportRegistryAuthority(t *testing.T) {
	scope := &RegistryAuthority{RegistryHost: "ghcr.io", TokenEndpoint: "https://ghcr.io/token", Repositories: []string{"ghcr.io/example/project/exports/install"}}
	if err := (RegistryOptions{IsolatedTransport: true, Authority: scope}).Validate(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, endpoint, auth string
		allowed              bool
	}{
		{"exact manifest", "https://ghcr.io/v2/example/project/exports/install/manifests/sha256:abc", "Bearer synthetic", true},
		{"referrers", "https://ghcr.io/v2/example/project/exports/install/referrers/sha256:abc", "Bearer synthetic", true},
		{"fallback index", "https://ghcr.io/v2/example/project/exports/install/manifests/sha256-abc", "Bearer synthetic", true},
		{"exact token", "https://ghcr.io/token?service=ghcr.io&scope=repository%3Aexample%2Fproject%2Fexports%2Finstall%3Apush%2Cpull", "Basic synthetic", true},
		{"wrong service", "https://ghcr.io/token?service=container_registry&scope=repository%3Aexample%2Fproject%2Fexports%2Finstall%3Apull", "Basic synthetic", false},
		{"wrong token scope", "https://ghcr.io/token?service=ghcr.io&scope=repository%3Aexample%2Fproject%2Fother%3Apull", "Basic synthetic", false},
		{"sibling", "https://ghcr.io/v2/example/project/other/manifests/sha256:abc", "Bearer synthetic", false},
		{"descendant", "https://ghcr.io/v2/example/project/exports/install/child/manifests/sha256:abc", "Bearer synthetic", false},
		{"foreign token", "https://foreign.invalid/token?service=ghcr.io&scope=repository%3Aexample%2Fproject%2Fexports%2Finstall%3Apull", "Basic synthetic", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			probe := &registryAuthorityProbe{}
			request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, tc.endpoint, nil)
			if err != nil {
				t.Fatal(err)
			}
			request.Header.Set("Authorization", tc.auth)
			response, err := newHTTPSRegistryTransport(probe, scope).RoundTrip(request)
			if response != nil {
				_ = response.Body.Close()
			}
			if tc.allowed {
				if err != nil || probe.calls != 1 {
					t.Fatalf("calls=%d err=%v", probe.calls, err)
				}
				return
			}
			assertRegistryCode(t, err, e.CodeTrustPolicyMissing)
			if probe.calls != 0 {
				t.Fatal("out-of-scope request reached registry")
			}
		})
	}
}

func TestExportGenericRegistryAuthority(t *testing.T) {
	for _, tc := range []struct {
		name, host      string
		http, anonymous bool
		code            e.Code
	}{
		{"HTTPS same-registry realm", "registry.example.test", false, false, ""},
		{"loopback test registry", "127.0.0.1:12345", true, true, ""},
		{"remote HTTP refused", "registry.example.test", true, true, e.CodeUsage},
		{"HTTP credential refused", "127.0.0.1:12345", true, false, e.CodeUsage},
	} {
		t.Run(tc.name, func(t *testing.T) {
			options := RegistryOptions{PlainHTTP: tc.http, Anonymous: tc.anonymous, IsolatedTransport: !tc.http, Authority: &RegistryAuthority{RegistryHost: tc.host, Repositories: []string{tc.host + "/exports/install"}}}
			err := options.Validate()
			if tc.code != "" {
				assertRegistryCode(t, err, tc.code)
			} else if err != nil {
				t.Fatal(err)
			}
		})
	}
	scope := &RegistryAuthority{RegistryHost: "registry.example.test", Repositories: []string{"registry.example.test/exports/install"}}
	for _, tc := range []struct {
		name, endpoint, auth string
		allowed              bool
	}{
		{"same registry basic", "https://registry.example.test/v2/exports/install/manifests/sha256:abc", "Basic synthetic", true},
		{"same registry token", "https://registry.example.test/auth/token?service=registry.example.test&scope=repository%3Aexports%2Finstall%3Apull", "Basic synthetic", true},
		{"other repository scope", "https://registry.example.test/auth/token?service=registry.example.test&scope=repository%3Aother%3Apull", "Basic synthetic", false},
		{"foreign realm", "https://foreign.invalid/auth/token?service=registry.example.test&scope=repository%3Aexports%2Finstall%3Apull", "Basic synthetic", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			probe := &registryAuthorityProbe{}
			request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, tc.endpoint, nil)
			if err != nil {
				t.Fatal(err)
			}
			request.Header.Set("Authorization", tc.auth)
			response, err := newHTTPSRegistryTransport(probe, scope).RoundTrip(request)
			if response != nil {
				_ = response.Body.Close()
			}
			if tc.allowed {
				if err != nil || probe.calls != 1 {
					t.Fatalf("calls=%d err=%v", probe.calls, err)
				}
				return
			}
			assertRegistryCode(t, err, e.CodeTrustPolicyMissing)
			if probe.calls != 0 {
				t.Fatal("out-of-scope request reached registry")
			}
		})
	}
}

func TestDocumentSubjectFallbackRecovery(t *testing.T) {
	handler := registry.New(registry.Logger(log.New(io.Discard, "", 0)), registry.WithReferrersSupport(false))
	denyFallback := true
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if denyFallback && r.Method == http.MethodPut && strings.Contains(r.URL.Path, "/manifests/sha256-") {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		handler.ServeHTTP(w, r)
	}))
	defer server.Close()
	opts := RegistryOptions{PlainHTTP: true, Anonymous: true}
	repo := strings.TrimPrefix(server.URL, "http://") + "/exports/install"
	fileRef, err := PushDocumentArtifact(t.Context(), repo, "application/test", []byte("file"), opts)
	if err != nil {
		t.Fatal(err)
	}
	subject, err := DescribeDocumentArtifact([]byte("file"), "application/test")
	if err != nil {
		t.Fatal(err)
	}
	attempted, err := PushDocumentArtifactWithSubject(t.Context(), repo, "application/bundle", []byte("bundle"), &subject, opts)
	assertRegistryCode(t, err, e.CodeRegistryAuthFailed)
	// The immutable manifest survived the failed fallback update.
	ref, err := name.NewDigest(attempted, name.Insecure)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := remote.Head(ref, registryOptions(t.Context(), opts)...); err != nil {
		t.Fatal(err)
	}
	denyFallback = false
	got, err := PushDocumentArtifactWithSubject(t.Context(), repo, "application/bundle", []byte("bundle"), &subject, opts)
	if err != nil || got != attempted {
		t.Fatalf("retry=%s error=%v", got, err)
	}
	refs, err := DocumentReferrers(t.Context(), fileRef, "application/bundle", "predicate", 32, opts)
	if err != nil || !slices.Equal(refs, []string{got}) {
		t.Fatalf("unrepaired fallback=%v error=%v", refs, err)
	}
}

func TestDocumentReadEndpointBounds(t *testing.T) {
	for _, tc := range []struct {
		path   string
		size   int
		reject bool
	}{
		{"/v2/team/referrers/exports/install/blobs/sha256:abc", 5 << 20, false},
		{"/v2/team/manifests/exports/install/blobs/sha256:abc", 5 << 20, false},
		{"/v2/team/referrers/exports/install/manifests/sha256:abc", 2 << 20, true},
		{"/v2/team/manifests/exports/install/referrers/sha256:abc", 5 << 20, true},
		{"/v2/team/manifests/exports/install/manifests/sha256-abc", 3 << 20, false},
	} {
		t.Run(tc.path, func(t *testing.T) {
			tr := documentReadTransport{base: documentTestTransport(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), ContentLength: int64(tc.size), Body: io.NopCloser(strings.NewReader(strings.Repeat("x", tc.size)))}, nil
			})}
			req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://registry.example.invalid"+tc.path, nil)
			if err != nil {
				t.Fatal(err)
			}
			resp, err := tr.RoundTrip(req)
			if resp != nil {
				defer resp.Body.Close()
			}
			if tc.reject {
				assertRegistryCode(t, err, e.CodeSignatureInvalid)
			} else if err != nil {
				t.Fatal(err)
			}
		})
	}
}

type documentTestTransport func(*http.Request) (*http.Response, error)

func (f documentTestTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestExportGitLabRegistryAuthority(t *testing.T) {
	scope := &RegistryAuthority{RegistryHost: "registry.gitlab.com", TokenEndpoint: "https://gitlab.com/jwt/auth", Repositories: []string{"registry.gitlab.com/group/project/exports/install"}}
	for _, tc := range []struct {
		name, endpoint string
		allowed        bool
	}{
		{"admitted token realm", "https://gitlab.com/jwt/auth?service=container_registry&scope=repository%3Agroup%2Fproject%2Fexports%2Finstall%3Apush%2Cpull", true},
		{"foreign token realm", "https://attacker.invalid/jwt/auth?service=container_registry&scope=repository%3Agroup%2Fproject%2Fexports%2Finstall%3Apush%2Cpull", false},
		{"sibling scope", "https://gitlab.com/jwt/auth?service=container_registry&scope=repository%3Agroup%2Fproject%2Fother%3Apush%2Cpull", false},
		{"wrong service", "https://gitlab.com/jwt/auth?service=other&scope=repository%3Agroup%2Fproject%2Fexports%2Finstall%3Apush%2Cpull", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			probe := &registryAuthorityProbe{}
			request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, tc.endpoint, nil)
			if err != nil {
				t.Fatal(err)
			}
			request.Header.Set("Authorization", "Basic synthetic")
			response, err := newHTTPSRegistryTransport(probe, scope).RoundTrip(request)
			if response != nil {
				_ = response.Body.Close()
			}
			if tc.allowed {
				if err != nil || probe.calls != 1 {
					t.Fatalf("calls=%d error=%v", probe.calls, err)
				}
			} else {
				assertRegistryCode(t, err, e.CodeTrustPolicyMissing)
				if probe.calls != 0 {
					t.Fatal("credentials escaped the selected realm and repository")
				}
			}
		})
	}
}
