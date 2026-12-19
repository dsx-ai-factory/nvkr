// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package catalog

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/google/go-containerregistry/pkg/v1/types"
)

func TestAcquisitionHelmMalformedManifestIsPermanent(t *testing.T) {
	for _, raw := range []string{"", `{"schemaVersion":2,`} {
		t.Run(fmt.Sprintf("bytes_%d", len(raw)), func(t *testing.T) {
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v2/" {
					return
				}
				w.Header().Set("Content-Type", string(types.OCIManifestSchema1))
				_, _ = io.WriteString(w, raw)
			}))
			defer server.Close()
			installPinImageRegistryTransport(t, server)
			location, digest, err := resolveHelmChart(t.Context(), HelmChart{Repository: "oci://example.com/charts", Name: "demo"}, "1.0.0")
			assertCatalogContractCode(t, err, e.CodeFetchFailed)
			if location != "" || digest != "" || e.ExitCode(err) != 20 {
				t.Fatalf("partial pin=%s %s exit=%d", location, digest, e.ExitCode(err))
			}
		})
	}
}

func TestAcquisitionHelmIndexCodes(t *testing.T) {
	for _, tc := range []struct {
		name             string
		raw              string
		status           int
		truncated, child bool
		code             e.Code
	}{
		{"empty", "", 200, false, false, e.CodeFetchFailed},
		{"Docker list", `{"schemaVersion":2,`, 200, false, false, e.CodeFetchFailed},
		{"malformed", `{"schemaVersion":2,`, 200, false, false, e.CodeFetchFailed},
		{"truncated", `{"schemaVersion":2,`, 200, true, false, e.CodeUnavailable},
		{"503", "", 503, false, false, e.CodeUnavailable},
		{"429", "", 429, false, false, e.CodeUnavailable},
		{"child 503", "", 503, false, true, e.CodeUnavailable},
		{"child 429", "", 429, false, true, e.CodeUnavailable},
		{"child truncated", `{"schemaVersion":2,`, 200, true, true, e.CodeUnavailable},
		{"child malformed index", `{"schemaVersion":2,`, 200, false, true, e.CodeFetchFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var roots, targets atomic.Int32
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v2/" {
					return
				}
				media := types.OCIImageIndex
				if tc.name == "Docker list" {
					media = types.DockerManifestList
				}
				w.Header().Set("Content-Type", string(media))
				if tc.child && !strings.Contains(r.URL.Path, "sha256:") {
					roots.Add(1)
					_, _ = fmt.Fprintf(w, `{"schemaVersion":2,"mediaType":%q,"manifests":[{"mediaType":%q,"digest":"sha256:%s","size":%d,"platform":{"os":%q,"architecture":%q}}]}`, types.OCIImageIndex, types.OCIImageIndex, fmt.Sprintf("%x", sha256.Sum256([]byte(tc.raw))), len(tc.raw), "linux", "amd64")
					return
				}
				if strings.Contains(r.URL.Path, "/manifests/") {
					targets.Add(1)
				}
				if tc.truncated {
					w.Header().Set("Content-Length", "999")
				}
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.raw)
			}))
			defer server.Close()
			installPinImageRegistryTransport(t, server)
			location, digest, err := resolveHelmChart(t.Context(), HelmChart{Repository: "oci://example.com/charts", Name: "demo"}, "1.0.0")
			assertCatalogContractCode(t, err, tc.code)
			if tc.code == e.CodeFetchFailed {
				if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
					t.Errorf("parser EOF escaped: %v", err)
				}
				if targets.Load() != 1 || (tc.child && roots.Load() != 1) {
					t.Errorf("manifest requests: roots=%d targets=%d; want one per manifest", roots.Load(), targets.Load())
				}
			}
			if location != "" || digest != "" {
				t.Fatalf("partial pin: %s %s", location, digest)
			}
		})
	}
}
