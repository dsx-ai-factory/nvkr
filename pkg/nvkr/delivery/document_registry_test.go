// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package delivery

import (
	"bytes"
	"context"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/google/go-containerregistry/pkg/registry"
)

func TestDocumentRegistryRoundTrip(t *testing.T) {
	var tagWrites atomic.Int32
	handler := registry.New(registry.Logger(log.New(io.Discard, "", 0)))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut && strings.Contains(r.URL.Path, "/manifests/") && !strings.Contains(r.URL.Path, "/manifests/sha256:") {
			tagWrites.Add(1)
		}
		handler.ServeHTTP(w, r)
	}))
	defer server.Close()
	options := RegistryOptions{PlainHTTP: true, Anonymous: true}
	repo := strings.TrimPrefix(server.URL, "http://") + "/documents"
	media := "application/vnd.nvkr.test-document.v1+json"
	raw := []byte(`{"fixture":"exact bytes"}`)
	ref, err := PushDocumentArtifact(t.Context(), repo, media, raw, options)
	if err != nil {
		t.Fatal(err)
	}
	second, err := PushDocumentArtifact(t.Context(), repo, media, raw, options)
	if err != nil || second != ref {
		t.Fatal("document transport is not deterministic", err)
	}
	if tagWrites.Load() != 0 {
		t.Fatal("document publication wrote a tag")
	}
	for _, mode := range []string{"exact", "bound", "media", "unpinned", "canceled"} {
		t.Run(mode, func(t *testing.T) {
			pin, kind, limit := ref, media, int64(len(raw))
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			code := e.CodeVerifyFailed
			switch mode {
			case "bound":
				limit--
			case "media":
				kind = "application/vnd.nvkr.other+json"
			case "unpinned":
				pin = repo + ":latest"
				code = e.CodeUnpinnedSource
			case "canceled":
				cancel()
				code = e.CodeTimeout
			}
			got, err := PullDocumentArtifact(ctx, pin, kind, limit, options)
			if mode != "exact" {
				assertRegistryCode(t, err, code)
				if got != nil {
					t.Fatal("refused document returned bytes")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, raw) {
				t.Fatal("document bytes changed")
			}
		})
	}
}

func TestDocumentRegistryMediaTypeSelection(t *testing.T) {
	server := httptest.NewServer(registry.New(registry.Logger(log.New(io.Discard, "", 0))))
	defer server.Close()
	options := RegistryOptions{PlainHTTP: true, Anonymous: true}
	repo := strings.TrimPrefix(server.URL, "http://") + "/documents"
	const yamlMedia = "application/vnd.nvkr.release-export.v1+yaml"
	const jsonMedia = "application/vnd.nvkr.release-export.v1+json"
	for _, tc := range []struct {
		name    string
		media   string
		allowed []string
		code    e.Code
	}{
		{"YAML", yamlMedia, []string{yamlMedia, jsonMedia}, ""},
		{"JSON", jsonMedia, []string{yamlMedia, jsonMedia}, ""},
		{"unknown", "application/vnd.nvkr.other.v1+json", []string{yamlMedia, jsonMedia}, e.CodeVerifyFailed},
		{"JSON excluded", jsonMedia, []string{yamlMedia}, e.CodeVerifyFailed},
		{"empty choices", jsonMedia, nil, e.CodeUsage},
		{"invalid choice", jsonMedia, []string{jsonMedia, "not a media type"}, e.CodeUsage},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := []byte("{\"release\": \"exact\"}\n")
			ref, err := PushDocumentArtifact(t.Context(), repo, tc.media, raw, options)
			if err != nil {
				t.Fatal(err)
			}
			got, media, err := PullDocumentArtifactMediaTypes(t.Context(), ref, tc.allowed, int64(len(raw)), options)
			if tc.code != "" {
				assertRegistryCode(t, err, tc.code)
				if got != nil || media != "" {
					t.Fatal("refused document returned bytes or media type")
				}
				return
			}
			if err != nil || !bytes.Equal(got, raw) || media != tc.media {
				t.Fatalf("round trip: bytes=%q media=%q err=%v", got, media, err)
			}
		})
	}
}
