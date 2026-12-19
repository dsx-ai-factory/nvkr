// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package registryread

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"syscall"
	"testing"
	"time"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/google/go-containerregistry/pkg/v1/remote/transport"
)

func TestTransientTLSHandshakeTimeout(t *testing.T) {
	client, server := net.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = io.Copy(io.Discard, server)
	}()
	t.Cleanup(func() {
		_ = client.Close()
		_ = server.Close()
		<-done
	})
	transport := &http.Transport{
		DialContext: func(context.Context, string, string) (net.Conn, error) {
			return client, nil
		},
		TLSHandshakeTimeout: 10 * time.Millisecond,
	}
	defer transport.CloseIdleConnections()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://fixture.invalid/", nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := (&http.Client{Transport: transport}).Do(request)
	if response != nil {
		_ = response.Body.Close()
	}
	var requestErr *url.Error
	if !errors.As(err, &requestErr) || requestErr.Err.Error() != "net/http: TLS handshake timeout" {
		t.Fatalf("expected net/http TLS handshake timeout, got %v", err)
	}
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"direct", requestErr.Err},
		{"URL wrapped", err},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, transient := Transient(tc.err)
			exit := e.ExitCode(e.New(code, "registry read failed"))
			if code != e.CodeTimeout || exit != 31 || !transient {
				t.Fatalf("code=%s exit=%d transient=%t, want code=%s exit=31 transient=true", code, exit, transient, e.CodeTimeout)
			}
			if code := AcquisitionCode(t.Context(), tc.err); code != e.CodeTimeout {
				t.Fatalf("AcquisitionCode=%s, want %s", code, e.CodeTimeout)
			}
		})
	}
}

func TestTransientProxyConnect(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		code e.Code
		want bool
	}{
		{"missing DNS dial", &net.OpError{Op: "dial", Err: &net.DNSError{IsNotFound: true}}, "", false},
		{"joined unknown", fmt.Errorf("outer: %w", errors.Join(io.EOF, errors.New("local failure"))), "", false},
		{"408", &transport.Error{StatusCode: http.StatusRequestTimeout}, e.CodeUnavailable, true},
		{"refused dial", &net.OpError{Op: "proxyconnect", Err: &net.OpError{Op: "dial", Err: syscall.ECONNREFUSED}}, e.CodeUnavailable, true},
		{"certificate failure", &net.OpError{Op: "proxyconnect", Err: x509.UnknownAuthorityError{}}, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, got := Transient(tc.err)
			if code != tc.code || got != tc.want {
				t.Fatalf("Transient(%v) = (%q, %t), want (%q, %t)", tc.err, code, got, tc.code, tc.want)
			}
		})
	}
}
