// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

import (
	"crypto/x509"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/google/go-containerregistry/pkg/v1/remote"
)

func TestAcquisitionBlobTransportGuards(t *testing.T) {
	for _, stage := range []string{"ping", "request"} {
		t.Run(stage, func(t *testing.T) {
			for _, tc := range []struct {
				name  string
				cause error
				code  e.Code
				exit  int
			}{
				{"EOF", io.ErrUnexpectedEOF, e.CodeUnavailable, 30},
				{"certificate", x509.UnknownAuthorityError{}, e.CodeFetchFailed, 20},
			} {
				t.Run(tc.name, func(t *testing.T) {
					calls := 0
					previous := remote.DefaultTransport
					remote.DefaultTransport = releaseExecutableRoundTripper(func(r *http.Request) (*http.Response, error) {
						if stage == "ping" || r.URL.Path != "/v2/" {
							calls++
							return nil, tc.cause
						}
						return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("")), Request: r}, nil
					})
					defer func() { remote.DefaultTransport = previous }()
					root := t.TempDir()
					sum, size, err := downloadOCIBlobVerify(t.Context(), "oci-blob://fixture.invalid/charts/demo@"+sha256Of(nil), root, "file", sha256Of(nil))
					if code(err) != tc.code || e.ExitCode(err) != tc.exit || !errors.Is(err, tc.cause) || calls == 0 || sum != "" || size != 0 {
						t.Fatalf("code=%s exit=%d calls=%d sum=%q size=%d error=%v", code(err), e.ExitCode(err), calls, sum, size, err)
					}
					entries, readErr := os.ReadDir(root)
					if readErr != nil || len(entries) != 0 {
						t.Fatalf("partial output: %v %v", entries, readErr)
					}
				})
			}
		})
	}
}
