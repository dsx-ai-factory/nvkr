// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

import (
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"testing/synctest"
	"time"

	"github.com/dsx-ai-factory/nvkr/internal/testutil"
	nvkrerr "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
)

func sha256Of(b []byte) string {
	s := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(s[:])
}

// downloadVerify is fail-closed: it accepts a matching artifact, and on a digest
// mismatch it errors (CodeVerifyFailed) without publishing the poisoned temporary
// bytes or disturbing a prior destination. A non-200 response is a fetch failure.
func TestDownloadVerify(t *testing.T) {
	body := []byte("the-real-pinned-artifact-bytes")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/missing") {
			http.NotFound(w, r)
			return
		}
		w.Write(body)
	}))
	defer srv.Close()

	dir := t.TempDir()

	// happy path
	dest := filepath.Join(dir, "ok")
	sum, size, err := downloadVerify(context.Background(), srv.URL+"/tool", dir, "ok", sha256Of(body))
	if err != nil {
		t.Fatalf("matching download must succeed: %v", err)
	}
	if sum != sha256Of(body) || size != int64(len(body)) {
		t.Fatalf("wrong sum/size: %s %d", sum, size)
	}
	if _, err := os.Stat(dest); err != nil {
		t.Fatalf("verified file must remain: %v", err)
	}

	// digest mismatch -> fail closed + poisoned temp removed + prior file retained
	bad := filepath.Join(dir, "bad")
	if err := os.WriteFile(bad, []byte("previous-good-bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _, err = downloadVerify(context.Background(), srv.URL+"/tool", dir, "bad", sha256Of([]byte("something else")))
	if code(err) != nvkrerr.CodeVerifyFailed {
		t.Fatalf("mismatch must fail closed with CodeVerifyFailed, got %v", err)
	}
	if got, err := os.ReadFile(bad); err != nil || string(got) != "previous-good-bytes" {
		t.Fatalf("mismatch disturbed prior destination: %q %v", got, err)
	}

	// non-200 -> fetch failure
	if _, _, err := downloadVerify(context.Background(), srv.URL+"/missing", dir, "x", sha256Of(body)); code(err) != nvkrerr.CodeFetchFailed {
		t.Fatalf("404 must fail with CodeFetchFailed, got %v", err)
	}
}

func TestDownloadVerifyRetries(t *testing.T) {
	body := []byte("the-real-pinned-artifact-bytes")
	for _, tt := range []struct {
		name      string
		statuses  []int
		mismatch  bool
		wantCode  nvkrerr.Code
		wantTries int32
	}{
		{name: "500 then 200", statuses: []int{500, 200}, wantTries: 2},
		{name: "408 then 200", statuses: []int{408, 200}, wantTries: 2},
		{name: "429 then 200", statuses: []int{429, 200}, wantTries: 2},
		{name: "599 then 200", statuses: []int{599, 200}, wantTries: 2},
		{name: "600 then 200", statuses: []int{600, 200}, wantTries: 2},
		{name: "699 then 200", statuses: []int{699, 200}, wantTries: 2},
		{name: "404", statuses: []int{404}, wantCode: nvkrerr.CodeFetchFailed, wantTries: 1},
		{name: "408", statuses: []int{408}, wantCode: nvkrerr.CodeUnavailable, wantTries: 4},
		{name: "700", statuses: []int{700}, wantCode: nvkrerr.CodeFetchFailed, wantTries: 1},
		{name: "persistent 503", statuses: []int{503}, wantCode: nvkrerr.CodeUnavailable, wantTries: 4},
		{name: "persistent 429", statuses: []int{429}, wantCode: nvkrerr.CodeUnavailable, wantTries: 4},
		{name: "persistent 600", statuses: []int{600}, wantCode: nvkrerr.CodeUnavailable, wantTries: 4},
		{name: "last attempt succeeds", statuses: []int{503, 503, 503, 200}, wantTries: 4},
		{name: "digest mismatch", statuses: []int{200}, mismatch: true, wantCode: nvkrerr.CodeVerifyFailed, wantTries: 1},
		{name: "digest mismatch after retry", statuses: []int{500, 200}, mismatch: true, wantCode: nvkrerr.CodeVerifyFailed, wantTries: 2},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var tries atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				attempt := int(tries.Add(1)) - 1
				w.WriteHeader(tt.statuses[min(attempt, len(tt.statuses)-1)])
				_, _ = w.Write(body)
			}))
			defer srv.Close()
			root := t.TempDir()
			want := sha256Of(body)
			if tt.mismatch {
				want = sha256Of([]byte("different bytes"))
			}
			var waits []time.Duration
			sum, size, err := downloadVerifyWithRetry(context.Background(), srv.URL, root, "artifact", want, srv.Client(), func(_ context.Context, delay time.Duration) error {
				waits = append(waits, delay)
				return nil
			})
			if code(err) != tt.wantCode {
				t.Fatalf("error = %v, want code %v", err, tt.wantCode)
			}
			if got := tries.Load(); got != tt.wantTries {
				t.Fatalf("GET attempts = %d, want %d", got, tt.wantTries)
			}
			wantWaits := []time.Duration{5 * time.Second, 20 * time.Second, 60 * time.Second}[:tt.wantTries-1]
			if !slices.Equal(waits, wantWaits) {
				t.Fatalf("retry waits = %v, want %v", waits, wantWaits)
			}
			if tt.wantCode == nvkrerr.CodeUnavailable && (!nvkrerr.Retryable(err) || !strings.Contains(err.Error(), "after 4 attempts")) {
				t.Fatalf("exhaustion error must be retryable and include the attempt count: %v", err)
			}
			if tt.wantTries == 1 && err != nil && strings.Contains(err.Error(), "1 attempts") {
				t.Fatalf("first-attempt diagnostic uses plural wording: %v", err)
			}
			if err != nil {
				entries, readErr := os.ReadDir(root)
				if readErr != nil || len(entries) != 0 {
					t.Fatalf("failed download left output: %v, %v", entries, readErr)
				}
				return
			}
			if sum != want || size != int64(len(body)) {
				t.Fatalf("sum/size = %s/%d, want %s/%d", sum, size, want, len(body))
			}
			if got, err := os.ReadFile(filepath.Join(root, "artifact")); err != nil || string(got) != string(body) {
				t.Fatalf("verified output = %q, %v", got, err)
			}
		})
	}
}

func TestDownloadVerifyRetryWaitCancellation(t *testing.T) {
	var tries atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		tries.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	root := t.TempDir()
	watchdog, stop := context.WithTimeout(context.Background(), 10*time.Second)
	defer stop()
	ctx, cancel := context.WithCancel(watchdog)
	defer cancel()
	waits := 0
	_, _, err := downloadVerifyWithRetry(ctx, srv.URL, root, "artifact", sha256Of(nil), srv.Client(), func(ctx context.Context, delay time.Duration) error {
		waits++
		cancel() // Cancel only after the failed response enters backoff.
		return waitDownloadRetry(ctx, delay)
	})
	if code(err) != nvkrerr.CodeTimeout || !errors.Is(err, context.Canceled) {
		t.Fatalf("retry cancellation error = %v, want timeout", err)
	}
	if waits != 1 {
		t.Fatalf("retry waits = %d, want 1", waits)
	}
	if got := tries.Load(); got != 1 {
		t.Fatalf("GET attempts = %d, want 1", got)
	}
	if entries, err := os.ReadDir(root); err != nil || len(entries) != 0 {
		t.Fatalf("canceled download left output: %v, %v", entries, err)
	}
}

type downloadRoundTripper func(*http.Request) (*http.Response, error)

func (f downloadRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

type downloadResponseBody struct {
	io.Reader
	closed  bool
	onClose func()
}

func (b *downloadResponseBody) Close() error {
	b.closed = true
	if b.onClose != nil {
		b.onClose()
	}
	return nil
}

func TestDownloadVerifyClosesResponsesBeforeRetry(t *testing.T) {
	var bodies []*downloadResponseBody
	client := &http.Client{Transport: downloadRoundTripper(func(_ *http.Request) (*http.Response, error) {
		if len(bodies) > 0 && !bodies[len(bodies)-1].closed {
			t.Fatal("previous response body was not closed before the next request")
		}
		body := &downloadResponseBody{Reader: strings.NewReader("unavailable")}
		bodies = append(bodies, body)
		return &http.Response{StatusCode: http.StatusServiceUnavailable, Status: "503 Service Unavailable", Body: body}, nil
	})}
	waits := 0
	_, _, err := downloadVerifyWithRetry(context.Background(), "https://example.invalid/artifact", t.TempDir(), "artifact", sha256Of(nil), client, func(context.Context, time.Duration) error {
		waits++
		if !bodies[len(bodies)-1].closed {
			t.Fatal("response body was not closed before backoff")
		}
		return nil
	})
	if code(err) != nvkrerr.CodeUnavailable || len(bodies) != 4 || waits != 3 {
		t.Fatalf("exhaustion = %v, responses = %d, waits = %d", err, len(bodies), waits)
	}
	if !bodies[len(bodies)-1].closed {
		t.Fatal("final response body was not closed")
	}
}

func TestDownloadVerifyTransportErrorDoesNotRetry(t *testing.T) {
	for _, tt := range []struct {
		name     string
		cause    error
		wantCode nvkrerr.Code
	}{
		{"generic", errors.New("synthetic transport failure"), nvkrerr.CodeFetchFailed},
		{"EOF text only", errors.New("EOF"), nvkrerr.CodeFetchFailed},
		{"certificate", x509.UnknownAuthorityError{}, nvkrerr.CodeFetchFailed},
		{"EOF", io.EOF, nvkrerr.CodeUnavailable},
		{"wrapped EOF", fmt.Errorf("transport: %w", io.EOF), nvkrerr.CodeUnavailable},
		{"unexpected EOF", io.ErrUnexpectedEOF, nvkrerr.CodeUnavailable},
		{"dial", &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("synthetic connection refusal")}, nvkrerr.CodeUnavailable},
		{"dial timeout", &net.OpError{Op: "dial", Net: "tcp", Err: os.ErrDeadlineExceeded}, nvkrerr.CodeTimeout},
		{"proxy dial", &net.OpError{Op: "proxyconnect", Net: "tcp", Err: &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("synthetic connection refusal")}}, nvkrerr.CodeUnavailable},
		{"proxy dial timeout", &net.OpError{Op: "proxyconnect", Net: "tcp", Err: &net.OpError{Op: "dial", Net: "tcp", Err: os.ErrDeadlineExceeded}}, nvkrerr.CodeTimeout},
		{"proxy dial canceled", &net.OpError{Op: "proxyconnect", Net: "tcp", Err: &net.OpError{Op: "dial", Net: "tcp", Err: context.Canceled}}, nvkrerr.CodeTimeout},
		{"read", &net.OpError{Op: "read", Net: "tcp", Err: errors.New("synthetic connection reset")}, nvkrerr.CodeUnavailable},
		{"proxy read", &net.OpError{Op: "proxyconnect", Net: "tcp", Err: &net.OpError{Op: "read", Net: "tcp", Err: errors.New("synthetic connection reset")}}, nvkrerr.CodeUnavailable},
		{"canceled", context.Canceled, nvkrerr.CodeTimeout},
		{"deadline", context.DeadlineExceeded, nvkrerr.CodeTimeout},
	} {
		t.Run(tt.name, func(t *testing.T) {
			tries := 0
			client := &http.Client{Transport: downloadRoundTripper(func(_ *http.Request) (*http.Response, error) {
				tries++
				return nil, tt.cause
			})}
			root := t.TempDir()
			_, _, err := downloadVerifyWithRetry(context.Background(), "https://example.invalid/artifact", root, "artifact", sha256Of(nil), client, func(context.Context, time.Duration) error {
				t.Fatal("transport error entered backoff")
				return nil
			})
			if code(err) != tt.wantCode || !errors.Is(err, tt.cause) || tries != 1 {
				t.Fatalf("transport error = %v, attempts = %d; want %s after one attempt", err, tries, tt.wantCode)
			}
			if nvkrerr.Retryable(err) != (tt.wantCode != nvkrerr.CodeFetchFailed) {
				t.Fatalf("wrong transport retryability: %v", err)
			}
			if entries, err := os.ReadDir(root); err != nil || len(entries) != 0 {
				t.Fatalf("transport error left output: %v, %v", entries, err)
			}
		})
	}
}

func TestDownloadVerifyProxyTransportFailure(t *testing.T) {
	for _, tt := range []struct {
		name     string
		cause    error
		wantCode nvkrerr.Code
	}{
		{"refused", errors.New("synthetic proxy connection refusal"), nvkrerr.CodeUnavailable},
		{"timeout", os.ErrDeadlineExceeded, nvkrerr.CodeTimeout},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var dials atomic.Int32
			transport := &http.Transport{
				Proxy: http.ProxyURL(&url.URL{Scheme: "http", Host: "proxy.invalid:3128"}),
				DialContext: func(_ context.Context, network, address string) (net.Conn, error) {
					dials.Add(1)
					if network != "tcp" || address != "proxy.invalid:3128" {
						t.Errorf("dial = %s %s, want tcp proxy.invalid:3128", network, address)
					}
					return nil, &net.OpError{Op: "dial", Net: network, Err: tt.cause}
				},
			}
			t.Cleanup(transport.CloseIdleConnections)
			root := t.TempDir()
			ctx := context.Background()
			_, _, err := downloadVerifyWithRetry(ctx, "https://example.invalid/artifact", root, "artifact", sha256Of(nil), &http.Client{Transport: transport}, func(context.Context, time.Duration) error {
				t.Fatal("proxy failure entered backoff")
				return nil
			})
			if code(err) != tt.wantCode || !errors.Is(err, tt.cause) || !nvkrerr.Retryable(err) || dials.Load() != 1 {
				t.Fatalf("proxy failure = %v, dials = %d; want retryable %s after one dial", err, dials.Load(), tt.wantCode)
			}
			var operation *net.OpError
			if !errors.As(err, &operation) || operation.Op != "proxyconnect" {
				t.Fatalf("standard transport did not supply the proxyconnect wrapper: %v", err)
			}
			if entries, err := os.ReadDir(root); err != nil || len(entries) != 0 {
				t.Fatalf("proxy failure left output: %v, %v", entries, err)
			}
		})
	}
}

func TestDownloadVerifyBodyResultAfterClose(t *testing.T) {
	readFailure := errors.New("synthetic body read failure")
	for _, tt := range []struct {
		name          string
		readErr       error
		mismatch      bool
		cancelOnClose bool
		wantCode      nvkrerr.Code
	}{
		{"unexpected EOF", io.ErrUnexpectedEOF, false, false, nvkrerr.CodeUnavailable},
		{"non-EOF read failure", readFailure, false, false, nvkrerr.CodeFetchFailed},
		{"unexpected EOF canceled on close", io.ErrUnexpectedEOF, false, true, nvkrerr.CodeTimeout},
		{"non-EOF failure canceled on close", readFailure, false, true, nvkrerr.CodeTimeout},
		{"digest mismatch", nil, true, false, nvkrerr.CodeVerifyFailed},
		{"digest mismatch canceled on close", nil, true, true, nvkrerr.CodeTimeout},
		{"success canceled on close", nil, false, true, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			root := t.TempDir()
			dest := filepath.Join(root, "artifact")
			const previous = "previous-good-bytes"
			const contents = "pinned-artifact-bytes"
			const location = "https://example.invalid/artifact"
			if err := os.WriteFile(dest, []byte(previous), 0o600); err != nil {
				t.Fatal(err)
			}
			var reader io.Reader = strings.NewReader(contents)
			wantFile := contents
			wantCause := tt.readErr
			if tt.readErr != nil {
				reader = io.MultiReader(reader, iotest.ErrReader(tt.readErr))
			}
			wantDigest := sha256Of([]byte(contents))
			if tt.mismatch {
				wantDigest = sha256Of([]byte("different-pinned-bytes"))
			}
			if tt.wantCode != "" {
				wantFile = previous
				if tt.cancelOnClose {
					wantCause = context.Canceled
				}
			}
			attempts, closes := 0, 0
			body := &downloadResponseBody{Reader: reader, onClose: func() {
				closes++
				if got, err := os.ReadFile(dest); err != nil || string(got) != wantFile {
					t.Errorf("destination at close = %q, %v; want %q", got, err, wantFile)
				}
				if tt.cancelOnClose {
					cancel()
				}
			}}
			client := &http.Client{Transport: downloadRoundTripper(func(*http.Request) (*http.Response, error) {
				attempts++
				return &http.Response{StatusCode: http.StatusOK, Body: body}, nil
			})}
			sum, size, err := downloadVerifyWithRetry(ctx, location, root, "artifact", wantDigest, client, func(context.Context, time.Duration) error {
				t.Fatal("body result entered backoff")
				return nil
			})
			if code(err) != tt.wantCode || (wantCause != nil && !errors.Is(err, wantCause)) {
				t.Fatalf("body result = %v, want %s with cause %v", err, tt.wantCode, wantCause)
			}
			if attempts != 1 || closes != 1 {
				t.Fatalf("attempts = %d, closes = %d; want one each", attempts, closes)
			}
			if tt.wantCode == "" {
				if err != nil || sum != sha256Of([]byte(contents)) || size != int64(len(contents)) {
					t.Fatalf("published result = %q, %d, %v", sum, size, err)
				}
			} else {
				wantRetryable := tt.wantCode == nvkrerr.CodeUnavailable || tt.wantCode == nvkrerr.CodeTimeout
				if sum != "" || size != 0 || nvkrerr.Retryable(err) != wantRetryable {
					t.Fatalf("failed result = %q, %d, %v", sum, size, err)
				}
				if strings.Count(err.Error(), "[NVKR-E-") != 1 || !strings.Contains(err.Error(), location) {
					t.Fatalf("diagnostic must retain URL and exactly one code: %v", err)
				}
			}
			if got, err := os.ReadFile(dest); err != nil || string(got) != wantFile {
				t.Fatalf("destination after close = %q, %v; want %q", got, err, wantFile)
			}
			if entries, err := os.ReadDir(root); err != nil || len(entries) != 1 || entries[0].Name() != "artifact" {
				t.Fatalf("body result left unexpected files: %v, %v", entries, err)
			}
		})
	}
}

func TestWaitDownloadRetryCancellation(t *testing.T) {
	for _, tt := range []struct {
		name      string
		cancelAt  time.Duration
		wantError error
		wantTime  time.Duration
	}{
		{"already canceled", 0, context.Canceled, 0},
		{"canceled during wait", time.Second, context.Canceled, time.Second},
		{"watchdog deadline", -1, context.DeadlineExceeded, 10 * time.Second},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				if tt.cancelAt == 0 {
					cancel()
				} else if tt.cancelAt > 0 {
					go func() {
						time.Sleep(tt.cancelAt)
						cancel()
					}()
				}
				started := time.Now()
				err := waitDownloadRetry(ctx, time.Hour)
				if !errors.Is(err, tt.wantError) || time.Since(started) != tt.wantTime {
					t.Fatalf("wait result = %v after %s, want %v after %s", err, time.Since(started), tt.wantError, tt.wantTime)
				}
			})
		})
	}
}

func TestDownloadVerifyCancellationDuringResponseClose(t *testing.T) {
	for _, tt := range []struct {
		name          string
		status        int
		cancelAttempt int
		wantAttempts  int
		wantCode      nvkrerr.Code
	}{
		{"before retry", 503, 1, 1, nvkrerr.CodeTimeout},
		{"exhaustion canceled", 503, 4, 4, nvkrerr.CodeTimeout},
		{"ordinary exhaustion", 503, 0, 4, nvkrerr.CodeUnavailable},
		{"permanent canceled", 404, 1, 1, nvkrerr.CodeTimeout},
		{"ordinary permanent", 404, 0, 1, nvkrerr.CodeFetchFailed},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			tries, waits := 0, 0
			client := &http.Client{Transport: downloadRoundTripper(func(_ *http.Request) (*http.Response, error) {
				tries++
				body := &downloadResponseBody{Reader: strings.NewReader("")}
				if tries == tt.cancelAttempt {
					body.onClose = cancel
				}
				return &http.Response{StatusCode: tt.status, Status: http.StatusText(tt.status), Body: body}, nil
			})}
			root := t.TempDir()
			_, _, err := downloadVerifyWithRetry(ctx, "https://example.invalid/artifact", root, "artifact", sha256Of(nil), client, func(context.Context, time.Duration) error {
				waits++
				return nil
			})
			if code(err) != tt.wantCode || tries != tt.wantAttempts || waits != tt.wantAttempts-1 {
				t.Fatalf("close result = %v, attempts = %d, waits = %d", err, tries, waits)
			}
			if tt.wantCode == nvkrerr.CodeTimeout && !errors.Is(err, context.Canceled) {
				t.Fatalf("cancellation cause was lost: %v", err)
			}
			if entries, err := os.ReadDir(root); err != nil || len(entries) != 0 {
				t.Fatalf("failed download left output: %v, %v", entries, err)
			}
		})
	}
}

func TestDownloadVerifySharesDeadline(t *testing.T) {
	for _, tt := range []struct {
		name    string
		timeout time.Duration
	}{
		{name: "fallback"},
		{name: "short caller deadline", timeout: time.Minute},
		{name: "long caller deadline", timeout: time.Hour},
	} {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			ctx := context.Background()
			var want time.Time
			if tt.timeout > 0 {
				var cancel context.CancelFunc
				want = time.Now().Add(tt.timeout)
				ctx, cancel = context.WithDeadline(ctx, want)
				defer cancel()
			}
			started := time.Now()
			checkDeadline := func(ctx context.Context) {
				t.Helper()
				got, ok := ctx.Deadline()
				if !ok {
					t.Fatal("download has no deadline")
				}
				if want.IsZero() {
					if got.Before(started.Add(10*time.Minute)) || got.After(time.Now().Add(10*time.Minute)) {
						t.Fatalf("fallback deadline = %v, want ten minutes from operation start", got)
					}
					want = got
				}
				if !got.Equal(want) {
					t.Fatalf("deadline = %v, want unchanged %v", got, want)
				}
			}
			tries, waits := 0, 0
			var requestContext context.Context
			client := &http.Client{Transport: downloadRoundTripper(func(req *http.Request) (*http.Response, error) {
				tries++
				requestContext = req.Context()
				checkDeadline(requestContext)
				return &http.Response{StatusCode: http.StatusServiceUnavailable, Status: "503 Service Unavailable", Body: io.NopCloser(strings.NewReader(""))}, nil
			})}
			_, _, err := downloadVerifyWithRetry(ctx, "https://example.invalid/artifact", root, "artifact", sha256Of(nil), client, func(ctx context.Context, _ time.Duration) error {
				waits++
				checkDeadline(ctx)
				return nil
			})
			if code(err) != nvkrerr.CodeUnavailable || tries != 4 || waits != 3 {
				t.Fatalf("exhaustion = %v, attempts = %d, waits = %d", err, tries, waits)
			}
			if tt.timeout == 0 && requestContext.Err() != context.Canceled {
				t.Fatal("fallback context was not canceled on return")
			}
			if ctx.Err() != nil {
				t.Fatalf("download canceled caller context: %v", ctx.Err())
			}
		})
	}
}

func TestDownloadVerifyNeverFollowsDestinationSymlinksOrPublishesPartialBytes(t *testing.T) {
	body := []byte("the-real-pinned-artifact-bytes")
	var partialRequests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/partial") {
			partialRequests.Add(1)
			w.Header().Set("Content-Length", "4096")
			_, _ = w.Write(body[:4])
			return
		}
		_, _ = w.Write(body)
	}))
	defer srv.Close()

	root := t.TempDir()
	canaryDir := t.TempDir()
	canary := filepath.Join(canaryDir, "host-canary")
	if err := os.WriteFile(canary, []byte("do-not-overwrite"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(canary, filepath.Join(root, "artifact")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := downloadVerify(context.Background(), srv.URL+"/tool", root, "artifact", sha256Of(body)); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(canary); err != nil || string(got) != "do-not-overwrite" {
		t.Fatalf("download followed destination symlink and changed host target: %q %v", got, err)
	}
	if info, err := os.Lstat(filepath.Join(root, "artifact")); err != nil || !info.Mode().IsRegular() {
		t.Fatalf("verified bytes did not replace the symlink itself: %v %v", info, err)
	}

	previous := filepath.Join(root, "partial")
	if err := os.WriteFile(previous, []byte("previous-good-bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := downloadVerify(context.Background(), srv.URL+"/partial", root, "partial", sha256Of(body)); code(err) != nvkrerr.CodeUnavailable || !errors.Is(err, io.ErrUnexpectedEOF) || !nvkrerr.Retryable(err) {
		t.Fatalf("partial response must fail without publishing bytes: %v", err)
	}
	if got := partialRequests.Load(); got != 1 {
		t.Fatalf("partial response requests = %d, want one", got)
	}
	if got, err := os.ReadFile(previous); err != nil || string(got) != "previous-good-bytes" {
		t.Fatalf("partial response changed the prior destination: %q %v", got, err)
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".nvkr-download-") {
			t.Fatalf("failed download left private temporary file %q", entry.Name())
		}
	}

	external := t.TempDir()
	if err := os.Symlink(external, filepath.Join(root, "redirect")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := downloadVerify(context.Background(), srv.URL+"/tool", root, "redirect/artifact", sha256Of(body)); code(err) != nvkrerr.CodeFetchFailed {
		t.Fatalf("symlinked parent was not rejected: %v", err)
	}
	if _, err := os.Stat(filepath.Join(external, "artifact")); !os.IsNotExist(err) {
		t.Fatalf("download escaped through a symlinked parent: %v", err)
	}
}

func TestDownloadVerifyCancellationNeverPublishes(t *testing.T) {
	missingRoot := filepath.Join(t.TempDir(), "missing-root")
	if _, _, err := downloadVerify(testutil.NilContext(), "https://example.invalid/artifact", missingRoot, "artifact", sha256Of(nil)); code(err) != nvkrerr.CodeUsage {
		t.Fatalf("nil download context error = %v, want usage", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := downloadVerify(ctx, "https://example.invalid/artifact", missingRoot, "artifact", sha256Of(nil)); code(err) != nvkrerr.CodeTimeout || !nvkrerr.Retryable(err) {
		t.Fatalf("pre-canceled download error = %v, want retryable timeout", err)
	}
	if _, err := os.Stat(missingRoot); !os.IsNotExist(err) {
		t.Fatalf("pre-canceled download touched its missing root: %v", err)
	}

	started := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		_, _ = w.Write([]byte("first-chunk"))
		if flush, ok := w.(http.Flusher); ok {
			flush.Flush()
		}
		close(started)
		<-request.Context().Done()
	}))
	defer server.Close()
	root := t.TempDir()
	destination := filepath.Join(root, "artifact")
	if err := os.WriteFile(destination, []byte("previous-good"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel = context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() {
		_, _, err := downloadVerify(ctx, server.URL, root, "artifact", sha256Of([]byte("never-completes")))
		result <- err
	}()
	select {
	case <-started:
		cancel()
	case <-time.After(2 * time.Second):
		cancel()
		t.Fatal("download did not begin")
	}
	select {
	case err := <-result:
		if code(err) != nvkrerr.CodeTimeout || !nvkrerr.Retryable(err) {
			t.Fatalf("mid-download cancellation error = %v, want retryable timeout", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("canceled download did not return")
	}
	if got, err := os.ReadFile(destination); err != nil || string(got) != "previous-good" {
		t.Fatalf("canceled download changed prior destination: %q %v", got, err)
	}
}

// The node executor verifies downloaded bytes against the pin. A tampered pin fails closed.
func TestExecNodePullRawBinary(t *testing.T) {
	body := []byte("kubectl-like-binary")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(body) }))
	defer srv.Close()

	mk := func(digest string) *ir.Graph {
		return &ir.Graph{SchemaVersion: ir.SchemaVersion, Platform: "linux/amd64", Nodes: []ir.Node{
			{ID: "pull-tool", Kind: ir.KindPull, Component: "tool", OutputType: "raw",
				Network: ir.NetworkDefault, Platform: "linux/amd64", Artifact: srv.URL + "/tool",
				Digest: digest, ArtifactPath: "tool", Version: "1.0.0"},
			{ID: "verify", Kind: ir.KindVerify, Needs: []string{"pull-tool"}},
		}}
	}
	root := filepath.Join(t.TempDir(), "src")

	// correct pin: acquire + verify pass, and the artifact digest equals the pin.
	validGraph := mk(sha256Of(body))
	rep, err := Local{}.ExecNode(validGraph.Nodes[0], RunOptions{Ctx: context.Background(), SourceRoot: root})
	if err != nil {
		t.Fatalf("valid pull must succeed: %v", err)
	}
	if rep == nil || rep.SHA256 != sha256Of(body) {
		t.Fatalf("artifact digest not recorded: %+v", rep)
	}

	// tampered pin: the served bytes no longer match -> fail closed.
	tamperedGraph := mk(sha256Of([]byte("tampered")))
	_, err = Local{}.ExecNode(tamperedGraph.Nodes[0], RunOptions{Ctx: context.Background(), SourceRoot: filepath.Join(t.TempDir(), "src")})
	if code(err) != nvkrerr.CodeVerifyFailed {
		t.Fatalf("tampered pin must fail closed, got %v", err)
	}
}
