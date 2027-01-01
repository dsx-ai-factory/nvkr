// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package catalog

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/types"
)

func TestAcquisitionImageParseGuards(t *testing.T) {
	for _, stage := range []string{"index", "config"} {
		t.Run(stage, func(t *testing.T) {
			raw := []byte(`{"schemaVersion":2,`)
			source := pinImageSource{index: pinIndexBytes{manifest: raw}}
			if stage == "config" {
				config := []byte(`{"architecture":`)
				digest, size, err := v1.SHA256(bytes.NewReader(config))
				if err != nil {
					t.Fatal(err)
				}
				manifest, err := json.Marshal(v1.Manifest{SchemaVersion: 2, MediaType: types.OCIManifestSchema1, Config: v1.Descriptor{MediaType: types.OCIConfigJSON, Digest: digest, Size: size}})
				if err != nil {
					t.Fatal(err)
				}
				source = pinImageSource{image: pinImageBytes{Image: imagePinFixture(t, "amd64", types.OCIManifestSchema1), manifest: manifest, config: config}}
			}
			pins, err := resolveImageDigestsWith(t.Context(), "example.invalid/runtime:v1", []string{"amd64"}, func(context.Context, name.Reference) (pinImageSource, error) { return source, nil })
			assertCatalogContractCode(t, err, e.CodeFetchFailed)
			if pins != nil || e.ExitCode(err) != 20 {
				t.Fatalf("pins=%v error=%v", pins, err)
			}
		})
	}
}

func TestAcquisitionCatalogClientGuards(t *testing.T) {
	for _, tc := range []struct {
		name  string
		cause error
	}{
		{"certificate", x509.UnknownAuthorityError{}},
		{"missing DNS", &net.OpError{Op: "dial", Err: &net.DNSError{IsNotFound: true}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := http.DefaultTransport.(*http.Transport).Clone()
			base.Proxy = nil
			base.DialContext = func(context.Context, string, string) (net.Conn, error) { return nil, tc.cause }
			previous := http.DefaultTransport
			http.DefaultTransport = base
			defer func() { http.DefaultTransport = previous; base.CloseIdleConnections() }()
			body, err := httpGetBody(t.Context(), "https://fixture.invalid/file", 100)
			assertCatalogContractCode(t, err, e.CodeFetchFailed)
			if body != nil || e.ExitCode(err) != 20 {
				t.Fatalf("body=%q error=%v", body, err)
			}
			sum, err := httpSHA256(t.Context(), "https://fixture.invalid/file", 100)
			assertCatalogContractCode(t, err, e.CodeFetchFailed)
			if sum != "" || e.ExitCode(err) != 20 {
				t.Fatalf("sum=%q error=%v", sum, err)
			}
		})
	}
}

type acquisitionHelmImage struct {
	v1.Image
	stage string
	cause error
}

func (image acquisitionHelmImage) LayerByDigest(v1.Hash) (v1.Layer, error) {
	if image.stage == "lookup" {
		return nil, image.cause
	}
	return acquisitionHelmLayer{stage: image.stage, cause: image.cause}, nil
}

type acquisitionHelmLayer struct {
	v1.Layer
	stage string
	cause error
}

func (layer acquisitionHelmLayer) Compressed() (io.ReadCloser, error) {
	if layer.stage == "open" {
		return nil, layer.cause
	}
	return io.NopCloser(acquisitionErrorReader{cause: layer.cause}), nil
}

type acquisitionErrorReader struct{ cause error }

func (reader acquisitionErrorReader) Read([]byte) (int, error) { return 0, reader.cause }

func TestAcquisitionHelmReadGuards(t *testing.T) {
	for _, stage := range []string{"lookup", "open", "read", "HTTP read"} {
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
					var body []byte
					var err error
					if stage == "HTTP read" {
						client := &http.Client{Transport: helmRoundTripper(func(*http.Request) (*http.Response, error) {
							return &http.Response{StatusCode: 200, ContentLength: -1, Body: io.NopCloser(acquisitionErrorReader{cause: tc.cause})}, nil
						})}
						body, err = fetchHelmWithClient(t.Context(), client, "https://fixture.invalid/chart", 100)
					} else {
						hash, hashErr := v1.NewHash(pinFixtureDigest("chart"))
						if hashErr != nil {
							t.Fatal(hashErr)
						}
						image := acquisitionHelmImage{Image: helmFixtureOCI{manifest: &v1.Manifest{Config: v1.Descriptor{MediaType: helmConfigType}, Layers: []v1.Descriptor{{MediaType: helmContentType, Digest: hash, Size: 5}}}}, stage: stage, cause: tc.cause}
						_, _, body, err = readHelmOCI(t.Context(), HelmChart{Repository: "oci://fixture.invalid/charts", Name: "demo"}, "1.0.0", func(context.Context, name.Reference) (v1.Image, error) { return image, nil })
					}
					assertCatalogContractCode(t, err, tc.code)
					if body != nil || e.ExitCode(err) != tc.exit {
						t.Fatalf("partial=%q exit=%d error=%v", body, e.ExitCode(err), err)
					}
				})
			}
		})
	}
}
