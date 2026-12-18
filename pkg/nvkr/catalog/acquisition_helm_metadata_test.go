// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package catalog

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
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
