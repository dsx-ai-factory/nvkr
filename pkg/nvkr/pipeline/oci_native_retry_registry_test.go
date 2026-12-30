// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

import (
	"context"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/registry"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/random"
	"github.com/google/go-containerregistry/pkg/v1/remote"
)

// Exercise Local.pull -> retry -> original image owner -> real TLS transport ->
// lazy layer materialization. GCR's three short request attempts are distinct
// from the outer acquisition retry, which must wait five seconds and rebind.
func TestNativeImagePullProductionRetryClassification(t *testing.T) {
	for _, tc := range []struct {
		name    string
		failure string
		want    e.Code
		retries bool
	}{
		{"parent 503 then success", "parent unavailable", "", true},
		{"truncated layer then success", "truncated layer", "", true},
		{"layer digest mismatch", "corrupt layer", e.CodeVerifyFailed, false},
		{"layer size mismatch", "short layer", e.CodeVerifyFailed, false},
		{"blob unauthorized", "401", e.CodeFetchFailed, false},
		{"blob forbidden", "403", e.CodeFetchFailed, false},
		{"blob missing", "404", e.CodeFetchFailed, false},
		{"metadata size policy", "metadata size", e.CodeVerifyFailed, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			image, err := random.Image(128, 1)
			if err != nil {
				t.Fatal(err)
			}
			config, err := image.ConfigFile()
			if err != nil {
				t.Fatal(err)
			}
			config.OS, config.Architecture = "linux", "amd64"
			image, err = mutate.ConfigFile(image, config)
			if err != nil {
				t.Fatal(err)
			}
			digest, err := image.Digest()
			if err != nil {
				t.Fatal(err)
			}
			manifest, err := image.Manifest()
			if err != nil {
				t.Fatal(err)
			}
			layer := manifest.Layers[0]
			var armed atomic.Bool
			var parents, blobs atomic.Int32
			backing := registry.New(registry.Logger(log.New(io.Discard, "", 0)))
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if armed.Load() && r.Method == http.MethodGet {
					if strings.Contains(r.URL.Path, "/manifests/") {
						n := parents.Add(1)
						if tc.failure == "parent unavailable" && n <= 3 {
							w.WriteHeader(http.StatusServiceUnavailable)
							return
						}
						if tc.failure == "metadata size" {
							w.Header().Set("Content-Length", strconv.Itoa((8<<20)+1))
							return
						}
					}
					if strings.HasSuffix(r.URL.Path, "/blobs/"+layer.Digest.String()) {
						n := blobs.Add(1)
						switch tc.failure {
						case "401", "403", "404":
							status, _ := strconv.Atoi(tc.failure)
							w.WriteHeader(status)
							return
						case "corrupt layer":
							w.Header().Set("Content-Length", strconv.FormatInt(layer.Size, 10))
							_, _ = w.Write([]byte(strings.Repeat("x", int(layer.Size))))
							return
						case "short layer":
							_, _ = w.Write([]byte("short")) // Clean EOF, descriptor size mismatch.
							return
						case "truncated layer":
							if n == 1 {
								w.Header().Set("Content-Length", strconv.FormatInt(layer.Size, 10))
								_, _ = w.Write([]byte("short")) // Wire truncation, unexpected EOF.
								return
							}
						}
					}
				}
				backing.ServeHTTP(w, r)
			}))
			defer server.Close()
			base := remote.DefaultTransport.(*http.Transport).Clone()
			base.Proxy = nil
			base.TLSClientConfig = server.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
			base.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
			}
			original := remote.DefaultTransport
			remote.DefaultTransport = base
			defer func() { remote.DefaultTransport = original; base.CloseIdleConnections() }()
			ref, err := name.NewTag("example.com/fixture:v1")
			if err != nil {
				t.Fatal(err)
			}
			if err := remote.Write(ref, image, remote.WithContext(t.Context()), remote.WithTransport(base)); err != nil {
				t.Fatal(err)
			}
			armed.Store(true)
			node := ir.Node{ID: "pull-image", Kind: ir.KindPull, Component: "image", OutputType: "oci-image",
				Artifact: ref.Name(), Digest: digest.String(), ImageParentDigest: digest.String(),
				Platform: "linux/amd64", Network: ir.NetworkDefault, Version: "1.0.0"}
			opts := RunOptions{Ctx: t.Context(), SourceRoot: filepath.Join(t.TempDir(), "src"), OCI: registryOCITransport{}, Stdout: io.Discard}
			started := time.Now()
			result, err := (Local{}).pull(node, opts)
			if tc.want != "" {
				if code(err) != tc.want || result != nil || parents.Load() != 1 {
					t.Fatalf("permanent failure retried/misclassified: result=%v err=%v parent reads=%d", result, err, parents.Load())
				}
				if _, err := os.Stat(filepath.Join(prebuiltDir(opts, node), "image.oci")); !os.IsNotExist(err) {
					t.Fatalf("failed acquisition committed output: %v", err)
				}
				return
			}
			if err != nil || result == nil {
				t.Fatalf("pull = %v, %v", result, err)
			}
			if tc.retries && (parents.Load() < 2 || time.Since(started) < 5*time.Second) {
				t.Fatalf("production pull bypassed acquisition retry: parent reads=%d elapsed=%v", parents.Load(), time.Since(started))
			}
			if err := verifyOCILayout(t.Context(), result.TransportPath, digest.String()); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestNativeOCIReadErrorClassification(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want e.Code
	}{
		{"full disk", &os.PathError{Op: "write", Path: "stage/blob", Err: syscall.ENOSPC}, e.CodeFetchFailed},
		{"unwritable disk", &os.PathError{Op: "open", Path: "stage/blob", Err: syscall.EACCES}, e.CodeFetchFailed},
		{"digest mismatch", errors.New("error verifying sha256 checksum"), e.CodeVerifyFailed},
		{"size mismatch", errors.New("error verifying size"), e.CodeVerifyFailed},
		{"reset", syscall.ECONNRESET, e.CodeUnavailable},
		{"truncated stream", io.ErrUnexpectedEOF, e.CodeUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := classifyOCIReadError(t.Context(), tc.err, "materializing"); code(err) != tc.want {
				t.Fatalf("got %v, want %s", err, tc.want)
			}
		})
	}
}
