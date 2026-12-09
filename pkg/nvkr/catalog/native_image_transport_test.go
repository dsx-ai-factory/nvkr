// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package catalog

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"syscall"
	"testing"
	"time"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/v1/remote/transport"
)

type timeoutError struct{}

func (timeoutError) Error() string   { return "net/http: timeout awaiting response headers" }
func (timeoutError) Timeout() bool   { return true }
func (timeoutError) Temporary() bool { return true }

func TestNativeImageMembershipKeepsTransportFailuresRetryable(t *testing.T) {
	parent := "registry.example/native@sha256:" + strings.Repeat("a", 64)
	child := "sha256:" + strings.Repeat("b", 64)
	get := func(err error) *url.Error {
		return &url.Error{Op: "Get", URL: "https://registry.example/v2/", Err: err}
	}
	for _, tc := range []struct {
		name string
		err  error
		code e.Code
	}{
		{"response header timeout", get(timeoutError{}), e.CodeTimeout},
		{"connection reset", syscall.ECONNRESET, e.CodeUnavailable},
		{"wrapped connection reset", get(syscall.ECONNRESET), e.CodeUnavailable},
		{"dial error", get(&net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}), e.CodeUnavailable},
		{"proxy dial refused", get(&net.OpError{Op: "proxyconnect", Err: &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}}), e.CodeUnavailable},
		{"proxy certificate failure", get(&net.OpError{Op: "proxyconnect", Err: x509.UnknownAuthorityError{}}), e.CodeVerifyFailed},
		{"EOF", get(io.EOF), e.CodeUnavailable},
		{"unsupported scheme", get(errors.New("unsupported protocol scheme")), e.CodeVerifyFailed},
		{"HTTP to HTTPS", get(errors.New("server gave HTTP response to HTTPS client")), e.CodeVerifyFailed},
		{"TLS record header", get(tls.RecordHeaderError{}), e.CodeVerifyFailed},
		{"TLS alert", get(tls.AlertError(40)), e.CodeVerifyFailed},
		{"redirect limit", get(errors.New("stopped after 10 redirects")), e.CodeVerifyFailed},
		{"owner expiry", get(context.DeadlineExceeded), e.CodeVerifyFailed},
		{"registry unavailable", &transport.Error{StatusCode: http.StatusServiceUnavailable}, e.CodeUnavailable},
		{"rate limited", fmt.Errorf("fetching parent: %w", &transport.Error{StatusCode: http.StatusTooManyRequests}), e.CodeUnavailable},
		{"truncated manifest", fmt.Errorf("reading manifest: %w", io.ErrUnexpectedEOF), e.CodeUnavailable},
		{"manifest unknown", &transport.Error{StatusCode: http.StatusNotFound}, e.CodeVerifyFailed},
		{"digest mismatch", errors.New("manifest digest differs from the pinned parent"), e.CodeVerifyFailed},
		{"unknown certificate authority", get(x509.UnknownAuthorityError{}), e.CodeVerifyFailed},
		{"certificate hostname mismatch", get(x509.HostnameError{Host: "registry.example"}), e.CodeVerifyFailed},
		{"invalid certificate", get(x509.CertificateInvalidError{Reason: x509.Expired}), e.CodeVerifyFailed},
		{"TLS verification failed", get(&tls.CertificateVerificationError{Err: x509.UnknownAuthorityError{}}), e.CodeVerifyFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := withNativeImage(t.Context(), parent, child, "linux/amd64",
				func(context.Context, name.Reference) (pinImageSource, error) { return pinImageSource{}, tc.err },
				func(context.Context, *NativeImageSelection) error {
					t.Fatal("consumer ran after a failed membership read")
					return nil
				})
			var failure *e.Error
			if !errors.As(err, &failure) || failure.Code != tc.code {
				t.Fatalf("err=%v, want code %s", err, tc.code)
			}
		})
	}
}

func TestOpenPinnedTreeWithRetryRejectsNilContext(t *testing.T) {
	//nolint:staticcheck // A nil context is the caller error under test.
	_, err := openPinnedTreeWithRetry(nil, func(context.Context) (pinnedTree, error) {
		t.Fatal("opened a tree without a context")
		return nil, nil
	}, func(context.Context, time.Duration) error { return nil })
	var failure *e.Error
	if !errors.As(err, &failure) || failure.Code != e.CodeUsage {
		t.Fatalf("err=%v, want %s", err, e.CodeUsage)
	}
}
