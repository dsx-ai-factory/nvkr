// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package catalog

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/registryread"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/registry"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/remote"
)

func TestPinImageReadsUseTheirOwnBoundedConnections(t *testing.T) {
	first, ok := newPinImageHTTPTransport().(*http.Transport)
	if !ok {
		t.Fatalf("pin image transport is %T", newPinImageHTTPTransport())
	}
	second := newPinImageHTTPTransport().(*http.Transport)
	if first == second || first == remote.DefaultTransport || second == remote.DefaultTransport {
		t.Fatal("pin image reads share a connection pool")
	}
	if first.ResponseHeaderTimeout != pinImageResponseHeaderTimeout || pinImageResponseHeaderTimeout <= 0 {
		t.Fatalf("response header timeout %v", first.ResponseHeaderTimeout)
	}
	base := remote.DefaultTransport.(*http.Transport)
	if first.ResponseHeaderTimeout == base.ResponseHeaderTimeout || !first.ForceAttemptHTTP2 || first.Proxy == nil ||
		first.TLSHandshakeTimeout != base.TLSHandshakeTimeout {
		t.Fatal("pin image transport does not keep the registry defaults")
	}
}

// Keep the real *http.Transport production branch, changing only the TLS trust
// and dial destination for this serial loopback fixture.
func installPinImageRegistryTransport(t *testing.T, server *httptest.Server) *http.Transport {
	t.Helper()
	base := remote.DefaultTransport.(*http.Transport).Clone()
	base.TLSClientConfig = server.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	base.Proxy = nil
	base.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
	}
	original := remote.DefaultTransport
	remote.DefaultTransport = base
	t.Cleanup(func() { remote.DefaultTransport = original; base.CloseIdleConnections() })
	return base
}

func TestReadPinImageProductionConnectionsAndCleanup(t *testing.T) {
	var connections atomic.Int32
	closed := make(chan struct{}, 8)
	server := httptest.NewUnstartedServer(registry.New())
	server.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			connections.Add(1)
		}
		if state == http.StateClosed {
			closed <- struct{}{}
		}
	}
	server.StartTLS()
	defer server.Close()
	base := installPinImageRegistryTransport(t, server)
	image := imagePinFixture(t, "amd64", "application/vnd.oci.image.manifest.v1+json")
	digest, err := image.Digest()
	if err != nil {
		t.Fatal(err)
	}
	ref, err := name.NewTag("example.com/fixture:v1")
	if err != nil {
		t.Fatal(err)
	}
	if err := remote.Write(ref, image, remote.WithContext(t.Context()), remote.WithTransport(base)); err != nil {
		t.Fatal(err)
	}
	before := connections.Load()
	var previous *http.Transport
	for range 2 {
		source, err := readPinImage(t.Context(), ref)
		if err != nil {
			t.Fatal(err)
		}
		actual, ok := source.transport.RoundTripper.(*http.Transport)
		if !ok || actual == base || actual == previous || actual.ResponseHeaderTimeout != time.Minute {
			t.Fatalf("production read did not get a fresh, header-bounded transport: %T", source.transport.RoundTripper)
		}
		previous = actual
		source.transport.closeIdleConnections()
		select {
		case <-closed:
		case <-time.After(2 * time.Second):
			t.Fatal("read's idle connection was not closed")
		}
	}
	if got := connections.Load() - before; got != 2 {
		t.Fatalf("two production reads opened %d connections, want 2", got)
	}
	// Metadata-only callers must close automatically on return.
	if _, err := resolveImageBindingWith(t.Context(), ref.Name(), []string{"amd64"}, readPinImage, nil); err != nil {
		t.Fatal(err)
	}
	select {
	case <-closed:
	case <-time.After(2 * time.Second):
		t.Fatal("pin resolution did not close its idle connection")
	}
	err = WithNativeImage(t.Context(), ref.Context().Digest(digest.String()).Name(), digest.String(), "linux/amd64",
		func(ctx context.Context, selection *NativeImageSelection) error {
			select {
			case <-closed:
				t.Fatal("native transport closed before lazy consumer finished")
			default:
			}
			return selection.Consume(ctx, func(_ context.Context, original v1.Image) error {
				_, err := original.RawConfigFile()
				return err
			})
		})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-closed:
	case <-time.After(2 * time.Second):
		t.Fatal("native owner did not close its idle connection")
	}
}

func TestNativeImageRealResponseHeaderTimeout(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v2/" {
			<-r.Context().Done() // Real HTTP timeout, not a synthetic net.Error.
		}
	}))
	defer server.Close()
	base := installPinImageRegistryTransport(t, server)
	base.ResponseHeaderTimeout = 20 * time.Millisecond
	err := withNativeImage(t.Context(), "example.com/fixture@sha256:"+strings.Repeat("a", 64), "sha256:"+strings.Repeat("b", 64), "linux/amd64",
		func(ctx context.Context, ref name.Reference) (pinImageSource, error) {
			return readPinImageWithTransport(ctx, ref, base)
		}, func(context.Context, *NativeImageSelection) error {
			t.Fatal("timed-out parent read reached consumer")
			return nil
		})
	assertCatalogContractCode(t, err, e.CodeTimeout)
	if _, transient := registryread.Transient(err); !transient {
		t.Fatalf("real response-header timeout was treated as owner expiry: %v", err)
	}
}

func TestNativeImageProductionMetadataSizeRejectionIsPermanent(t *testing.T) {
	var reads atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v2/" {
			return
		}
		reads.Add(1)
		w.Header().Set("Content-Length", strconv.Itoa(maxPinImageMetadataBytes+1))
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	installPinImageRegistryTransport(t, server)
	err := WithNativeImage(t.Context(), "example.com/fixture@sha256:"+strings.Repeat("a", 64), "sha256:"+strings.Repeat("b", 64), "linux/amd64",
		func(context.Context, *NativeImageSelection) error {
			t.Fatal("size-bound rejection reached consumer")
			return nil
		})
	assertCatalogContractCode(t, err, e.CodeVerifyFailed)
	if !strings.Contains(err.Error(), "response exceeds size bound") || reads.Load() != 1 {
		t.Fatalf("policy rejection = %v after %d reads", err, reads.Load())
	}
}
