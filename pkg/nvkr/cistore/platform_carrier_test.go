// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cistore

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"golang.org/x/net/http2"
)

func platformCarrierRepository() map[string]any {
	return map[string]any{"id": 1, "full_name": "Example/Source", "private": true, "visibility": "private",
		"owner": map[string]any{"login": "Example", "type": "Organization"}}
}

func platformCarrierPackage() map[string]any {
	p := privatePackage()
	p["repository"] = platformCarrierRepository()
	return p
}

func platformCarrierFixture(t *testing.T, policy func(string, int) (int, any)) *storageFixture {
	t.Helper()
	f := newStorageFixture(t, admittedPolicy)
	counts := map[string]int{}
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-secret" {
			t.Error("carrier did not use its explicit job token")
		}
		endpoint := "package"
		switch r.URL.EscapedPath() {
		case "/repos/Example/Source":
			endpoint = "source"
		case "/orgs/Example/packages/container/source%2Fci-artifacts":
		default:
			t.Errorf("unexpected endpoint %s", r.URL.EscapedPath())
		}
		counts[endpoint]++
		status, body := policy(endpoint, counts[endpoint])
		w.WriteHeader(status)
		if err := json.NewEncoder(w).Encode(body); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(api.Close)
	f.b.api, f.b.client = api.URL, api.Client()
	return f
}

func TestPlatformTokenCarrierPrivacyBeforePayloadAccess(t *testing.T) {
	if platformTokenPackageVisibilityMsg != "platform-token package visibility is not private or internal" {
		t.Fatal("platform-token package visibility refusal message changed")
	}
	if platformTokenLinkedRepoPublicMsg != "platform-token package linked repository is not a private or internal repository with a valid identity" {
		t.Fatal("platform-token linked repository refusal message changed")
	}
	const sentinel = "synthetic-response-sentinel"
	for _, tc := range []struct {
		name     string
		endpoint string
		status   int
		wantMsg  string
		wrapped  bool
		edit     func(map[string]any)
	}{
		{"public package", "package", 200, platformTokenPackageVisibilityMsg, false, func(p map[string]any) { p["visibility"] = "public" }},
		{"public unlinked package", "package", 200, platformTokenPackageVisibilityMsg, false, func(p map[string]any) { p["visibility"] = "public"; delete(p, "repository") }},
		{"unknown package", "package", 200, platformTokenPackageVisibilityMsg, false, func(p map[string]any) { p["visibility"] = sentinel }},
		{"missing package visibility", "package", 200, platformTokenPackageVisibilityMsg, false, func(p map[string]any) { delete(p, "visibility") }},
		{"public linked repository", "package", 200, platformTokenLinkedRepoPublicMsg, false, func(p map[string]any) {
			p["repository"] = map[string]any{"id": 2, "full_name": "Example/" + sentinel, "private": false, "visibility": "public"}
		}},
		{"non-private linked repository omitted visibility", "package", 200, platformTokenLinkedRepoPublicMsg, false, func(p map[string]any) {
			p["repository"] = map[string]any{"id": 2, "full_name": "Example/" + sentinel, "private": false}
		}},
		{"contradictory public visibility link", "package", 200, platformTokenLinkedRepoPublicMsg, false, func(p map[string]any) {
			p["repository"] = map[string]any{"id": 2, "full_name": "Example/" + sentinel, "private": true, "visibility": "public"}
		}},
		{"unknown privacy linked repository", "package", 200, platformTokenLinkedRepoPublicMsg, false, func(p map[string]any) {
			p["repository"] = map[string]any{"id": 2, "full_name": "Example/" + sentinel}
		}},
		{"null linked visibility", "package", 200, platformTokenLinkedRepoPublicMsg, false, func(p map[string]any) {
			p["repository"] = map[string]any{"id": 2, "full_name": "Example/" + sentinel, "private": true, "visibility": nil}
		}},
		{"empty linked visibility", "package", 200, platformTokenLinkedRepoPublicMsg, false, func(p map[string]any) {
			p["repository"] = map[string]any{"id": 2, "full_name": "Example/" + sentinel, "private": true, "visibility": ""}
		}},
		{"unknown linked visibility", "package", 200, platformTokenLinkedRepoPublicMsg, false, func(p map[string]any) {
			p["repository"] = map[string]any{"id": 2, "full_name": "Example/" + sentinel, "private": true, "visibility": sentinel}
		}},
		{"identity-less private linked repository", "package", 200, platformTokenLinkedRepoPublicMsg, false, func(p map[string]any) {
			p["repository"] = map[string]any{"private": true, "visibility": "private"}
		}},
		{"zero id linked repository", "package", 200, platformTokenLinkedRepoPublicMsg, false, func(p map[string]any) {
			p["repository"] = map[string]any{"id": 0, "full_name": "Example/" + sentinel, "private": true, "visibility": "private"}
		}},
		{"missing full_name linked repository", "package", 200, platformTokenLinkedRepoPublicMsg, false, func(p map[string]any) {
			p["repository"] = map[string]any{"id": 2, "private": true, "visibility": "private"}
		}},
		{"blank full_name linked repository", "package", 200, platformTokenLinkedRepoPublicMsg, false, func(p map[string]any) {
			p["repository"] = map[string]any{"id": 2, "full_name": " ", "private": true, "visibility": "private"}
		}},
		{"malformed full_name linked repository", "package", 200, platformTokenLinkedRepoPublicMsg, false, func(p map[string]any) {
			p["repository"] = map[string]any{"id": 2, "full_name": "not-a-repo-" + sentinel, "private": true, "visibility": "private"}
		}},
		{"malformed linked repository", "package", 200, platformTokenLinkedRepoPublicMsg, false, func(p map[string]any) {
			p["repository"] = []any{sentinel}
		}},
		{"wrong package", "package", 200, "platform-token package metadata is unavailable", true, func(p map[string]any) { p["name"] = "other/ci-artifacts" }},
		{"inaccessible package", "package", 403, "platform-token package metadata is unavailable", true, func(map[string]any) {}},
		{"public source", "source", 200, "platform-token package requires a private/internal source repository", false, func(p map[string]any) { p["private"], p["visibility"] = false, "public" }},
		{"unknown source", "source", 200, "platform-token package requires a private/internal source repository", false, func(p map[string]any) { delete(p, "private") }},
		{"unknown source visibility", "source", 200, "platform-token package requires a private/internal source repository", false, func(p map[string]any) { p["visibility"] = sentinel }},
		{"wrong source identity", "source", 200, "platform-token source metadata is unavailable", true, func(p map[string]any) { p["full_name"] = "Example/" + sentinel }},
		{"inaccessible source", "source", 403, "platform-token source metadata is unavailable", true, func(map[string]any) {}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reject := false
			f := platformCarrierFixture(t, func(endpoint string, _ int) (int, any) {
				body := platformCarrierPackage()
				if endpoint == "source" {
					body = platformCarrierRepository()
				}
				if reject && endpoint == tc.endpoint {
					tc.edit(body)
					return tc.status, body
				}
				return 200, body
			})
			opts := Options{Token: "test-secret", RepositoryToken: "test-secret", Username: "actor", PlatformTokenCarrier: true}
			root := t.TempDir()
			writePayload(t, root, "payload", "private payload", 0600)
			locator, err := f.b.upload(t.Context(), testRequest, root, []string{"payload"}, opts)
			if err != nil {
				t.Fatal(err)
			}
			reject = true
			calls := f.transport.calls.Load()
			_, uploadErr := f.b.upload(t.Context(), testRequest, filepath.Join(root, "absent"), []string{"payload"}, opts)
			destination := filepath.Join(root, "download")
			downloadErr := f.b.download(t.Context(), testRequest, locator, destination, opts)
			for _, got := range []struct {
				op  string
				err error
			}{
				{"upload", uploadErr},
				{"download", downloadErr},
			} {
				var coded *e.Error
				if !errors.As(got.err, &coded) || coded.Code != e.CodeTrustPolicyMissing {
					t.Fatalf("%s got %v, want coded %s", got.op, got.err, e.CodeTrustPolicyMissing)
				}
				if coded.Msg != tc.wantMsg || (coded.Err != nil) != tc.wrapped {
					t.Fatalf("%s message = %q (wrapped=%v), want %q (wrapped=%v); err=%v", got.op, coded.Msg, coded.Err != nil, tc.wantMsg, tc.wrapped, got.err)
				}
				if e.ExitCode(got.err) != 25 || e.Retryable(got.err) {
					t.Fatalf("%s exit=%d retryable=%v, want 25/false", got.op, e.ExitCode(got.err), e.Retryable(got.err))
				}
				if strings.Contains(got.err.Error(), sentinel) {
					t.Fatalf("%s error echoed response field: %v", got.op, got.err)
				}
			}
			if f.transport.calls.Load() != calls {
				t.Fatal("refused transfer touched registry payloads or seeded a package")
			}
			if _, err := os.Stat(destination); !os.IsNotExist(err) {
				t.Fatal("refused download created output")
			}
		})
	}
}

func TestPlatformTokenCarrierRoundTrip(t *testing.T) {
	for _, visibility := range []string{"private", "internal"} {
		for _, link := range []struct {
			name string
			edit func(map[string]any)
		}{
			{"unlinked", func(p map[string]any) { delete(p, "repository") }},
			{"null link", func(p map[string]any) { p["repository"] = nil }},
			{"linked", func(p map[string]any) { p["repository"].(map[string]any)["visibility"] = visibility }},
			{"private link", func(p map[string]any) {
				p["repository"] = map[string]any{"id": 2, "full_name": "Example/OtherPrivate", "private": true, "visibility": visibility}
			}},
			{"private link omitted visibility", func(p map[string]any) {
				p["repository"] = map[string]any{"id": 2, "full_name": "Example/OtherPrivate", "private": true}
			}},
		} {
			t.Run(visibility+"/"+link.name, func(t *testing.T) {
				f := platformCarrierFixture(t, func(endpoint string, _ int) (int, any) {
					body := platformCarrierPackage()
					if endpoint == "source" {
						body = platformCarrierRepository()
					} else {
						link.edit(body)
					}
					body["visibility"] = visibility
					return 200, body
				})
				opts := Options{Token: "test-secret", RepositoryToken: "test-secret", PlatformTokenCarrier: true}
				root := t.TempDir()
				writePayload(t, root, "payload", "private payload", 0600)
				locator, err := f.b.upload(t.Context(), testRequest, root, []string{"payload"}, opts)
				if err != nil {
					t.Fatal(err)
				}
				destination := filepath.Join(root, "download")
				if err := f.b.download(t.Context(), testRequest, locator, destination, opts); err != nil {
					t.Fatal(err)
				}
				if raw, err := os.ReadFile(filepath.Join(destination, "payload")); err != nil || string(raw) != "private payload" {
					t.Fatalf("payload = %q, %v", raw, err)
				}
			})
		}
	}
}

func TestPlatformTokenCarrierRejectsInvalidTokenPairs(t *testing.T) {
	for _, tc := range []struct {
		name, token, repoToken string
	}{
		{"mismatched", "package-token", "different-job-token"},
		{"missing repository token", "package-token", ""},
		{"missing package token", "", "job-token"},
		{"both empty", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := platformCarrierFixture(t, func(string, int) (int, any) {
				t.Fatal("invalid token pair must fail before contacting GitHub API")
				return 200, nil
			})
			opts := Options{Token: tc.token, RepositoryToken: tc.repoToken, Username: "actor", PlatformTokenCarrier: true}
			_, err := f.b.upload(t.Context(), testRequest, filepath.Join(t.TempDir(), "absent"), []string{"payload"}, opts)
			var coded *e.Error
			if !errors.As(err, &coded) || coded.Code != e.CodeTrustPolicyMissing {
				t.Fatalf("got %v, want coded %s", err, e.CodeTrustPolicyMissing)
			}
			const wantMsg = "platform-token carrier requires matching repository and package job tokens"
			if coded.Msg != wantMsg {
				t.Fatalf("invalid token pair message = %q, want %q", coded.Msg, wantMsg)
			}
			if e.ExitCode(err) != 25 || e.Retryable(err) {
				t.Fatalf("invalid token pair exit=%d retryable=%v, want 25/false", e.ExitCode(err), e.Retryable(err))
			}
			if f.transport.calls.Load() != 0 {
				t.Fatal("invalid token pair touched registry payloads")
			}
		})
	}
}

func TestPlatformTokenCarrierRechecksBeforeFirstWrite(t *testing.T) {
	for _, endpoint := range []string{"source", "package"} {
		t.Run(endpoint, func(t *testing.T) {
			f := platformCarrierFixture(t, func(requested string, count int) (int, any) {
				body := platformCarrierPackage()
				if requested == "source" {
					body = platformCarrierRepository()
				}
				if requested == endpoint && count > 1 {
					body["visibility"] = "public"
				}
				return 200, body
			})
			root := t.TempDir()
			writePayload(t, root, "payload", "private payload", 0600)
			_, err := f.b.upload(t.Context(), testRequest, root, []string{"payload"}, Options{Token: "test-secret", RepositoryToken: "test-secret", PlatformTokenCarrier: true})
			assertCode(t, err, e.CodeTrustPolicyMissing)
			if f.transport.calls.Load() != 0 {
				t.Fatal("privacy changed before upload but registry was contacted")
			}
		})
	}
}

func TestPlatformTokenCarrierPreservesCancellationCode(t *testing.T) {
	for _, endpoint := range []string{"source", "package"} {
		t.Run(endpoint, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			f := platformCarrierFixture(t, func(requested string, _ int) (int, any) {
				if requested == endpoint {
					cancel()
				}
				if requested == "source" {
					return 200, platformCarrierRepository()
				}
				return 200, platformCarrierPackage()
			})
			_, err := f.b.upload(ctx, testRequest, filepath.Join(t.TempDir(), "absent"), []string{"payload"}, Options{Token: "test-secret", RepositoryToken: "test-secret", PlatformTokenCarrier: true})
			assertCode(t, err, e.CodeTimeout)
			if f.transport.calls.Load() != 0 {
				t.Fatal("canceled admission reached payload storage")
			}
		})
	}
}

func TestPlatformTokenCarrierPreservesProviderFailureCode(t *testing.T) {
	const privateMarker = "synthetic-private-provider-detail"
	remoteAlert := &net.OpError{Op: "remote error", Err: errors.New("tls: unexpected message")}
	localAlert := &net.OpError{Op: "local error", Err: errors.New("tls: unexpected message")}
	networkFailure := &net.OpError{Op: "read", Err: errors.New("synthetic network failure")}
	joinedRemote := errors.Join(networkFailure, remoteAlert)
	joinedLocal := errors.Join(networkFailure, localAlert)
	wrappedJoinedRemote := &net.OpError{Op: "read", Err: errors.Join(errors.New(privateMarker), remoteAlert)}
	wrappedJoinedLocal := &net.OpError{Op: "read", Err: errors.Join(errors.New(privateMarker), localAlert)}
	var hiddenAlert error = remoteAlert
	for range maxChunkDiagnosticNodes {
		hiddenAlert = fmt.Errorf("wrapped: %w", hiddenAlert)
	}
	for _, endpoint := range []string{"source", "package"} {
		for _, tc := range []struct {
			name         string
			status       int
			transportErr error
			bodyErr      error
			redirect     bool
			code         e.Code
			exit         int
			retry        bool
			wantWaits    int
		}{
			{name: "service unavailable", status: http.StatusServiceUnavailable, code: e.CodeUnavailable, exit: 30, retry: true, wantWaits: 3},
			{name: "throttled", status: http.StatusTooManyRequests, code: e.CodeUnavailable, exit: 30, retry: true, wantWaits: 2},
			{name: "forbidden", status: http.StatusForbidden, code: e.CodeTrustPolicyMissing, exit: 25},
			{name: "connect failure", transportErr: &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}, code: e.CodeUnavailable, exit: 30, retry: true},
			{name: "request timeout", transportErr: &net.OpError{Op: "read", Net: "tcp", Err: os.ErrDeadlineExceeded}, code: e.CodeTimeout, exit: 31, retry: true},
			{name: "wrapped timeout", transportErr: fmt.Errorf("request: %w", &net.OpError{Op: "read", Net: "tcp", Err: os.ErrDeadlineExceeded}), code: e.CodeTimeout, exit: 31, retry: true},
			{name: "body timeout", bodyErr: os.ErrDeadlineExceeded, code: e.CodeTimeout, exit: 31, retry: true},
			{name: "body reset", bodyErr: syscall.ECONNRESET, code: e.CodeUnavailable, exit: 30, retry: true},
			{name: "forbidden body timeout", status: http.StatusForbidden, bodyErr: os.ErrDeadlineExceeded, code: e.CodeTimeout, exit: 31, retry: true},
			{name: "forbidden body reset", status: http.StatusForbidden, bodyErr: syscall.ECONNRESET, code: e.CodeUnavailable, exit: 30, retry: true},
			{name: "body remote TLS alert", bodyErr: &net.OpError{Op: "remote error", Err: errors.New("tls: unexpected message")}, code: e.CodeTrustPolicyMissing, exit: 25},
			{name: "body local TLS alert", bodyErr: &net.OpError{Op: "local error", Err: errors.New("tls: unexpected message")}, code: e.CodeTrustPolicyMissing, exit: 25},
			{name: "forbidden body remote TLS alert", status: http.StatusForbidden, bodyErr: &net.OpError{Op: "remote error", Err: errors.New("tls: unexpected message")}, code: e.CodeTrustPolicyMissing, exit: 25},
			{name: "forbidden body local TLS alert", status: http.StatusForbidden, bodyErr: &net.OpError{Op: "local error", Err: errors.New("tls: unexpected message")}, code: e.CodeTrustPolicyMissing, exit: 25},
			{name: "HTTP2 peer protocol reset", transportErr: http2.StreamError{StreamID: 1, Code: http2.ErrCodeProtocol, Cause: errors.New("received from peer")}, code: e.CodeUnavailable, exit: 30, retry: true},
			{name: "HTTP2 peer internal reset", transportErr: http2.StreamError{StreamID: 1, Code: http2.ErrCodeInternal, Cause: errors.New("received from peer")}, code: e.CodeUnavailable, exit: 30, retry: true},
			{name: "HTTP2 peer refused reset", transportErr: http2.StreamError{StreamID: 1, Code: http2.ErrCodeRefusedStream, Cause: errors.New("received from peer")}, code: e.CodeUnavailable, exit: 30, retry: true},
			{name: "HTTP2 local stream error", transportErr: http2.StreamError{StreamID: 1, Code: http2.ErrCodeInternal, Cause: errors.New("local failure")}, code: e.CodeTrustPolicyMissing, exit: 25},
			{name: "HTTP2 zero stream", transportErr: http2.StreamError{Code: http2.ErrCodeInternal, Cause: errors.New("received from peer")}, code: e.CodeTrustPolicyMissing, exit: 25},
			{name: "HTTP2 other peer error", transportErr: http2.StreamError{StreamID: 1, Code: http2.ErrCodeCancel, Cause: errors.New("received from peer")}, code: e.CodeTrustPolicyMissing, exit: 25},
			{name: "body HTTP2 peer reset", bodyErr: http2.StreamError{StreamID: 1, Code: http2.ErrCodeInternal, Cause: errors.New("received from peer")}, code: e.CodeUnavailable, exit: 30, retry: true},
			{name: "body HTTP2 local error", bodyErr: http2.StreamError{StreamID: 1, Code: http2.ErrCodeInternal, Cause: errors.New("local failure")}, code: e.CodeTrustPolicyMissing, exit: 25},
			{name: "forbidden body HTTP2 peer reset", status: http.StatusForbidden, bodyErr: http2.StreamError{StreamID: 1, Code: http2.ErrCodeInternal, Cause: errors.New("received from peer")}, code: e.CodeUnavailable, exit: 30, retry: true},
			{name: "forbidden body HTTP2 local error", status: http.StatusForbidden, bodyErr: http2.StreamError{StreamID: 1, Code: http2.ErrCodeInternal, Cause: errors.New("local failure")}, code: e.CodeTrustPolicyMissing, exit: 25},
			{name: "certificate failure", transportErr: x509.UnknownAuthorityError{}, code: e.CodeTrustPolicyMissing, exit: 25},
			{name: "scheme mismatch", transportErr: http.ErrSchemeMismatch, code: e.CodeTrustPolicyMissing, exit: 25},
			{name: "opaque protocol error", transportErr: errors.New("synthetic protocol failure"), code: e.CodeTrustPolicyMissing, exit: 25},
			{name: "local TLS alert", transportErr: &net.OpError{Op: "local error", Err: errors.New("tls: unexpected message")}, code: e.CodeTrustPolicyMissing, exit: 25},
			{name: "joined remote TLS alert", transportErr: joinedRemote, code: e.CodeTrustPolicyMissing, exit: 25},
			{name: "joined local TLS alert", transportErr: joinedLocal, code: e.CodeTrustPolicyMissing, exit: 25},
			{name: "wrapped joined remote TLS alert", transportErr: wrappedJoinedRemote, code: e.CodeTrustPolicyMissing, exit: 25},
			{name: "wrapped joined local TLS alert", transportErr: wrappedJoinedLocal, code: e.CodeTrustPolicyMissing, exit: 25},
			{name: "body wrapped joined remote TLS alert", bodyErr: wrappedJoinedRemote, code: e.CodeTrustPolicyMissing, exit: 25},
			{name: "body wrapped joined local TLS alert", bodyErr: wrappedJoinedLocal, code: e.CodeTrustPolicyMissing, exit: 25},
			{name: "forbidden body wrapped joined remote TLS alert", status: http.StatusForbidden, bodyErr: wrappedJoinedRemote, code: e.CodeTrustPolicyMissing, exit: 25},
			{name: "forbidden body wrapped joined local TLS alert", status: http.StatusForbidden, bodyErr: wrappedJoinedLocal, code: e.CodeTrustPolicyMissing, exit: 25},
			{name: "joined TLS first", transportErr: errors.Join(remoteAlert, networkFailure), code: e.CodeTrustPolicyMissing, exit: 25},
			{name: "joined refused before TLS", transportErr: errors.Join(syscall.ECONNREFUSED, remoteAlert), code: e.CodeTrustPolicyMissing, exit: 25},
			{name: "joined EOF before TLS", transportErr: errors.Join(io.EOF, remoteAlert), code: e.CodeTrustPolicyMissing, exit: 25},
			{name: "joined closed before TLS", transportErr: errors.Join(net.ErrClosed, remoteAlert), code: e.CodeTrustPolicyMissing, exit: 25},
			{name: "joined coded unavailable before TLS", transportErr: errors.Join(e.New(e.CodeUnavailable, "synthetic boundary"), remoteAlert), code: e.CodeTrustPolicyMissing, exit: 25},
			{name: "joined coded timeout before TLS", transportErr: errors.Join(e.New(e.CodeTimeout, "synthetic boundary"), remoteAlert), code: e.CodeTimeout, exit: 31, retry: true},
			{name: "joined TLS before refused", transportErr: errors.Join(remoteAlert, syscall.ECONNREFUSED), code: e.CodeTrustPolicyMissing, exit: 25},
			{name: "joined TLS before EOF", transportErr: errors.Join(remoteAlert, io.EOF), code: e.CodeTrustPolicyMissing, exit: 25},
			{name: "joined TLS before closed", transportErr: errors.Join(remoteAlert, net.ErrClosed), code: e.CodeTrustPolicyMissing, exit: 25},
			{name: "joined TLS before coded unavailable", transportErr: errors.Join(remoteAlert, e.New(e.CodeUnavailable, "synthetic boundary")), code: e.CodeTrustPolicyMissing, exit: 25},
			{name: "joined coded TLS boundary", transportErr: errors.Join(networkFailure, e.Wrap(e.CodeUnavailable, remoteAlert, "synthetic boundary")), code: e.CodeUnavailable, exit: 30, retry: true},
			{name: "joined coded TLS boundary first", transportErr: errors.Join(e.Wrap(e.CodeUnavailable, remoteAlert, "synthetic boundary"), networkFailure), code: e.CodeUnavailable, exit: 30, retry: true},
			{name: "joined coded deep sibling before TLS", transportErr: errors.Join(networkFailure, e.Wrap(e.CodeUnavailable, hiddenAlert, "synthetic boundary"), remoteAlert), code: e.CodeTrustPolicyMissing, exit: 25},
			{name: "joined remote operation reset", transportErr: errors.Join(networkFailure, &net.OpError{Op: "remote error", Err: syscall.ECONNRESET}), code: e.CodeUnavailable, exit: 30, retry: true},
			{name: "body joined remote TLS alert", bodyErr: joinedRemote, code: e.CodeTrustPolicyMissing, exit: 25},
			{name: "body joined local TLS alert", bodyErr: joinedLocal, code: e.CodeTrustPolicyMissing, exit: 25},
			{name: "forbidden body joined remote TLS alert", status: http.StatusForbidden, bodyErr: joinedRemote, code: e.CodeTrustPolicyMissing, exit: 25},
			{name: "forbidden body joined local TLS alert", status: http.StatusForbidden, bodyErr: joinedLocal, code: e.CodeTrustPolicyMissing, exit: 25},
			{name: "joined network failures", transportErr: errors.Join(networkFailure, networkFailure), code: e.CodeUnavailable, exit: 30, retry: true},
			{name: "joined cancellation", transportErr: errors.Join(remoteAlert, context.Canceled), code: e.CodeTimeout, exit: 31, retry: true},
			{name: "coded unavailable wraps TLS alert", transportErr: e.Wrap(e.CodeUnavailable, remoteAlert, "synthetic boundary"), code: e.CodeUnavailable, exit: 30, retry: true},
			{name: "redirect refusal", redirect: true, code: e.CodeTrustPolicyMissing, exit: 25},
		} {
			t.Run(endpoint+"/"+tc.name, func(t *testing.T) {
				reject := false
				f := platformCarrierFixture(t, func(requested string, _ int) (int, any) {
					if reject && requested == endpoint && tc.status != 0 {
						return tc.status, map[string]string{"message": privateMarker}
					}
					if requested == "source" {
						return 200, platformCarrierRepository()
					}
					return 200, platformCarrierPackage()
				})
				baseTransport := f.b.client.Transport
				f.b.client.CheckRedirect = newBackend().client.CheckRedirect
				f.b.client.Transport = admissionTransportFunc(func(request *http.Request) (*http.Response, error) {
					if request.URL.Path == "/refused-redirect" {
						t.Error("admission followed a refused redirect")
						return nil, syscall.ECONNREFUSED
					}
					source := request.URL.Path == "/repos/Example/Source"
					if reject && source == (endpoint == "source") {
						if tc.transportErr != nil {
							return nil, tc.transportErr
						}
						if tc.bodyErr != nil {
							status := tc.status
							if status == 0 {
								status = http.StatusOK
							}
							response := admissionResponseFor(request, status, "", "")
							response.Body = io.NopCloser(chunkDiagnosticReadFunc(func([]byte) (int, error) {
								return 0, fmt.Errorf("%s: %w", privateMarker, tc.bodyErr)
							}))
							return response, nil
						}
						if tc.redirect {
							response := admissionResponseFor(request, http.StatusFound, "", "")
							response.Header.Set("Location", f.b.api+"/refused-redirect")
							return response, nil
						}
					}
					return baseTransport.RoundTrip(request)
				})
				waits := 0
				f.b.wait = func(context.Context, time.Duration) error { waits++; return nil }
				opts := Options{Token: "test-secret", RepositoryToken: "test-secret", PlatformTokenCarrier: true}
				root := t.TempDir()
				writePayload(t, root, "payload", "private payload", 0600)
				locator, err := f.b.upload(t.Context(), testRequest, root, []string{"payload"}, opts)
				if err != nil {
					t.Fatal(err)
				}
				reject = true
				calls := f.transport.calls.Load()
				destination := filepath.Join(root, "download")
				beforeUpload := waits
				_, uploadErr := f.b.upload(t.Context(), testRequest, filepath.Join(root, "absent"), []string{"payload"}, opts)
				uploadWaits := waits - beforeUpload
				beforeDownload := waits
				downloadErr := f.b.download(t.Context(), testRequest, locator, destination, opts)
				downloadWaits := waits - beforeDownload
				for _, result := range []struct {
					name  string
					err   error
					waits int
				}{
					{"upload", uploadErr, uploadWaits},
					{"download", downloadErr, downloadWaits},
				} {
					err := result.err
					assertCode(t, err, tc.code)
					if e.Retryable(err) != tc.retry || e.ExitCode(err) != tc.exit {
						t.Fatalf("wrong provider failure classification: %v", err)
					}
					if strings.Contains(err.Error(), f.b.api) || strings.Contains(err.Error(), "test-secret") || strings.Contains(err.Error(), privateMarker) {
						t.Fatalf("provider failure exposed request details: %v", err)
					}
					if tc.status == http.StatusForbidden && tc.bodyErr != nil && !strings.Contains(err.Error(), "HTTP 403") {
						t.Fatalf("diagnostic read failure lost its known status: %v", err)
					}
					if result.waits != tc.wantWaits {
						t.Errorf("%s made %d retry waits, want %d", result.name, result.waits, tc.wantWaits)
					}
				}
				if f.transport.calls.Load() != calls {
					t.Fatal("provider failure touched registry payloads")
				}
				if _, err := os.Stat(destination); !os.IsNotExist(err) {
					t.Fatalf("provider failure created output: %v", err)
				}
			})
		}
	}
}

func TestPlatformTokenCarrierClientTimeout(t *testing.T) {
	for _, endpoint := range []string{"source", "package"} {
		for _, phase := range []string{"headers", "body", "forbidden body"} {
			t.Run(endpoint+"/"+phase, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					ctx, cancel := context.WithTimeout(t.Context(), time.Hour)
					defer cancel()
					b := newBackend()
					b.client.Timeout = time.Second
					source, err := json.Marshal(platformCarrierRepository())
					if err != nil {
						t.Fatal(err)
					}
					timedOut := 0
					b.client.Transport = admissionTransportFunc(func(request *http.Request) (*http.Response, error) {
						isSource := request.URL.Path == "/repos/Example/Source"
						if isSource == (endpoint == "source") {
							waitForTimeout := func() error {
								<-request.Context().Done()
								timedOut++
								return request.Context().Err()
							}
							if phase == "headers" {
								return nil, waitForTimeout()
							}
							status := http.StatusOK
							if phase == "forbidden body" {
								status = http.StatusForbidden
							}
							response := admissionResponseFor(request, status, "", "")
							response.Body = io.NopCloser(chunkDiagnosticReadFunc(func([]byte) (int, error) { return 0, waitForTimeout() }))
							return response, nil
						}
						return admissionResponseFor(request, http.StatusOK, "", string(source)), nil
					})
					started := time.Now()
					admitted, err := b.checkPlatformTokenCarrier(ctx, testRequest, Options{Token: "test-secret"})
					assertCode(t, err, e.CodeTimeout)
					if admitted || ctx.Err() != nil || timedOut != 1 || time.Since(started) != time.Second {
						t.Fatalf("client timeout did not preserve the live parent boundary: admitted=%v parent=%v requests=%d elapsed=%v", admitted, ctx.Err(), timedOut, time.Since(started))
					}
					if !e.Retryable(err) || e.ExitCode(err) != 31 || strings.Contains(err.Error(), b.api) || strings.Contains(err.Error(), "test-secret") {
						t.Fatalf("incorrect or unsanitized client timeout: %v", err)
					}
				})
			})
		}
	}
}

func TestPlatformTokenCarrierTLSProtocolRefusal(t *testing.T) {
	for _, endpoint := range []string{"source", "package"} {
		for _, tc := range []struct {
			name      string
			serverMax uint16
			wantAdmit bool
		}{
			{"version rejected", tls.VersionTLS12, false},
			{"compatible version", tls.VersionTLS13, true},
		} {
			t.Run(endpoint+"/"+tc.name, func(t *testing.T) {
				var requests atomic.Int32
				server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					requests.Add(1)
					body := platformCarrierPackage()
					if r.URL.Path == "/repos/Example/Source" {
						body = platformCarrierRepository()
					}
					if err := json.NewEncoder(w).Encode(body); err != nil {
						t.Error(err)
					}
				}))
				server.Config.ErrorLog = log.New(io.Discard, "", 0)
				server.TLS = &tls.Config{MinVersion: tls.VersionTLS12, MaxVersion: tc.serverMax}
				server.StartTLS()
				t.Cleanup(server.Close)
				b := newBackend()
				b.api, b.client = server.URL, server.Client()
				transport := b.client.Transport.(*http.Transport).Clone()
				transport.TLSClientConfig.MinVersion = tls.VersionTLS13
				t.Cleanup(transport.CloseIdleConnections)
				b.client.Timeout = 5 * time.Second
				b.client.Transport = admissionTransportFunc(func(request *http.Request) (*http.Response, error) {
					if (request.URL.Path == "/repos/Example/Source") == (endpoint == "source") {
						return transport.RoundTrip(request)
					}
					body := platformCarrierPackage()
					if endpoint == "package" {
						body = platformCarrierRepository()
					}
					raw, err := json.Marshal(body)
					if err != nil {
						return nil, err
					}
					return admissionResponseFor(request, http.StatusOK, "", string(raw)), nil
				})
				admitted, err := b.checkPlatformTokenCarrier(t.Context(), testRequest, Options{Token: "test-secret"})
				if tc.wantAdmit {
					if !admitted || err != nil || requests.Load() != 1 {
						t.Fatalf("compatible TLS admission failed: admitted=%v requests=%d error=%v", admitted, requests.Load(), err)
					}
					return
				}
				assertCode(t, err, e.CodeTrustPolicyMissing)
				if admitted || t.Context().Err() != nil || requests.Load() != 0 || e.Retryable(err) || e.ExitCode(err) != 25 {
					t.Fatalf("TLS protocol refusal did not fail permanently: admitted=%v requests=%d error=%v", admitted, requests.Load(), err)
				}
				if strings.Contains(err.Error(), b.api) || strings.Contains(err.Error(), "test-secret") {
					t.Fatalf("TLS protocol refusal exposed request details: %v", err)
				}
			})
		}
	}
}

func TestAdmissionTLSAlertTraversalBounds(t *testing.T) {
	alert := &net.OpError{Op: "remote error", Err: errors.New("tls: unexpected message")}
	for _, tc := range []struct {
		name   string
		cause  error
		budget int
		want   bool
	}{
		{"wrapped alert", fmt.Errorf("wrapped: %w", alert), 3, true},
		{"joined alert", errors.Join(errors.New("other"), alert), 4, true},
		{"wrapper limit", fmt.Errorf("wrapped: %w", alert), 1, false},
		{"joined width limit", errors.Join(alert, errors.New("other"), errors.New("another")), 3, false},
		{"joined depth limit", errors.Join(errors.Join(alert)), 2, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			remaining := tc.budget
			if got := classifyChunkCause(tc.cause, &remaining).tlsAlert; got != tc.want || remaining < 0 {
				t.Fatalf("bounded alert traversal = %v, remaining=%d; want %v", got, remaining, tc.want)
			}
		})
	}
}

func TestPlatformTokenCarrierRealHTTP2BodyReset(t *testing.T) {
	bodies := make(map[string]string)
	for endpoint, metadata := range map[string]any{"source": platformCarrierRepository(), "package": platformCarrierPackage()} {
		raw, err := json.Marshal(metadata)
		if err != nil {
			t.Fatal(err)
		}
		bodies[endpoint] = string(raw)
	}
	for _, endpoint := range []string{"source", "package"} {
		for _, tc := range []struct {
			name  string
			reset http2.ErrCode
			code  e.Code
			exit  int
		}{
			{"protocol", http2.ErrCodeProtocol, e.CodeUnavailable, 30},
			{"internal", http2.ErrCodeInternal, e.CodeUnavailable, 30},
			{"refused", http2.ErrCodeRefusedStream, e.CodeUnavailable, 30},
			{"cancel rejected", http2.ErrCodeCancel, e.CodeTrustPolicyMissing, 25},
		} {
			t.Run(endpoint+"/"+tc.name, func(t *testing.T) {
				// The peer resets after half the advertised bytes. Padding leaves
				// complete valid metadata before the reset, so ignoring the read
				// error would admit the carrier.
				body := bodies[endpoint]
				client, api := newHTTP2ChunkServer(t, [][]byte{[]byte(body + strings.Repeat(" ", len(body)))}, 1, tc.reset)
				transport := client.Transport
				t.Cleanup(transport.(*http.Transport).CloseIdleConnections)
				resets := 0
				client.Transport = admissionTransportFunc(func(request *http.Request) (*http.Response, error) {
					requested := "package"
					if request.URL.Path == "/repos/Example/Source" {
						requested = "source"
					}
					if requested != endpoint {
						return admissionResponseFor(request, http.StatusOK, "", bodies[requested]), nil
					}
					request = request.Clone(request.Context())
					request.URL.Path, request.URL.RawPath = "/0", ""
					response, err := transport.RoundTrip(request)
					if err != nil {
						return nil, err
					}
					if response.ProtoMajor != 2 {
						t.Error("metadata fixture did not negotiate HTTP/2")
					}
					response.Body = &observedHTTP2Chunk{ReadCloser: response.Body, observed: func(n int, err error) {
						if err == nil || err == io.EOF {
							return
						}
						var stream http2.StreamError
						if !errors.As(err, &stream) || stream.Code != tc.reset || stream.StreamID == 0 ||
							stream.Cause == nil || stream.Cause.Error() != "received from peer" || n != len(body) {
							t.Errorf("expected real peer reset after metadata body progress: %T, bytes=%d", err, n)
						}
						resets++
					}}
					return response, nil
				})
				b := newBackend()
				b.api, b.client = api, client
				ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
				defer cancel()
				admitted, err := b.checkPlatformTokenCarrier(ctx, testRequest, Options{Token: "test-secret"})
				assertCode(t, err, tc.code)
				if admitted || ctx.Err() != nil || resets != 1 || e.ExitCode(err) != tc.exit || e.Retryable(err) != (tc.code == e.CodeUnavailable) {
					t.Fatalf("real HTTP/2 admission mismatch: admitted=%v parent=%v resets=%d error=%v", admitted, ctx.Err(), resets, err)
				}
				if strings.Contains(err.Error(), api) || strings.Contains(err.Error(), "test-secret") {
					t.Fatalf("real peer reset exposed request details: %v", err)
				}
			})
		}
	}
}
