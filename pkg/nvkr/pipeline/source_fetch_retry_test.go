// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dsx-ai-factory/nvkr/internal/sourcegit"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
)

func TestSourceFetchTransient(t *testing.T) {
	for _, tt := range []struct {
		message string
		want    bool
	}{
		{"fatal: Could not resolve host: example.test", true},
		{"error: RPC failed; HTTP 502 curl 22 The requested URL returned error: 502", true},
		{"error: RPC failed; HTTP 503 curl 22 The requested URL returned error: 503", true},
		{"error: RPC failed; HTTP 504 curl 22 The requested URL returned error: 504", true},
		{"error: RPC failed; HTTP 429 curl 22 The requested URL returned error: 429", true},
		{"error: RPC failed; HTTP 403 curl 22 The requested URL returned error: 403", false},
		{"error: RPC failed; HTTP 404 curl 22 The requested URL returned error: 404", false},
		{"error: RPC failed; HTTP 401 curl 22 The requested URL returned error: 401", false},
		{"error: RPC failed; HTTP 200 curl 22 The requested URL returned error: 200\nfatal: early EOF", false},
		{"error: RPC failed; curl 22 The requested URL returned error\nHTTP 503", false},
		{"error: RPC failed; curl 22 The requested URL returned error\nfatal: early EOF", false},
		{"error: RPC failed; curl 56 OpenSSL SSL_read: Connection reset by peer, errno 104\nfatal: early EOF", true},
		{"error: RPC failed; curl 56 LibreSSL SSL_read: Connection reset by peer", true},
		{"SSL certificate problem: unable to get local issuer certificate", false},
		{"SSL_connect: handshake failure", false},
		{"fatal: unable to access 'https://h/r.git/': Operation timed out after 30001 milliseconds with 0 bytes received", true},
		{"fatal: unable to access 'https://h/r.git/': Empty reply from server", true},
		{"fatal: unable to access 'https://h/r.git/': Send failure: Broken pipe", true},
		{"error: RPC failed; curl 92 HTTP/2 stream 5 was not closed cleanly: CANCEL (err 8)", true},
		{"error: RPC failed; curl 92 HTTP/2 stream 5 was not closed cleanly: PROTOCOL_ERROR (err 1)\nfatal: early EOF", false},
		{"error: RPC failed; curl 92 unknown failure\nHTTP/2 stream 5 was not closed cleanly: CANCEL (err 8)", false},
		{"error: RPC failed; curl 16 HTTP/2 stream 5 was not closed cleanly: CANCEL (err 8)", false},
		{"remote: HTTP 503 Service Unavailable\nfatal: repository not found", false},
		{"remote: please verify your credentials\nerror: RPC failed; curl 56 OpenSSL SSL_read: Connection reset by peer\nfatal: early EOF", true},
		{"  ReMoTe: HTTP 503 Service Unavailable\nfatal: repository not found", false},
		{"  ReMoTe: please verify your credentials\nerror: RPC failed; curl 56 Recv failure: Connection reset by peer", true},
		{"Connection reset by peer", true},
		{"Connection timed out", true},
		{"fatal: early EOF", true},
		{"error: RPC failed; curl 56 Recv failure: Connection reset by peer", true},
		{"error: RPC failed; HTTP 200 curl 56 Recv failure: Connection reset by peer", true},
		{"error: RPC failed; HTTP 200 curl 3 malformed URL\nfatal: early EOF", false},
		{"error: RPC failed; HTTP 403 curl 22 requested URL returned error\nfatal: early EOF", false},
		{"error: RPC failed; curl 18 partial file", true},
		{"error: RPC failed; curl 28 timeout", true},
		{"error: RPC failed; curl 52 empty reply", true},
		{"error: RPC failed; curl 55 send failure", true},
		{"error: RPC failed; curl 3 malformed URL\nfatal: early EOF", false},
		{"error: RPC failed; curl 3 malformed URL\nHTTP 503", false},
		{"error: RPC failed; curl 92 HTTP/2 stream 1 was not closed cleanly: PROTOCOL_ERROR (err 1)", false},
		{"error: RPC failed; curl 92 HTTP/2 stream 1 was not closed cleanly: INTERNAL_ERROR (err 2)", true},
		{"error: RPC failed; curl 92 HTTP/2 stream 3 was not closed cleanly: REFUSED_STREAM", true},
		{"error: RPC failed; curl 92 HTTP/2 stream 4 was not closed cleanly: ENHANCE_YOUR_CALM", true},
		{"error: RPC failed; curl 92 HTTP/2 stream 1 was not closed cleanly: INTERNAL_ERROR_EXTRA", false},
		{"error: RPC failed; HTTP/2", false},
		{"fetch-pack: unexpected disconnect while reading sideband packet", true},
		{"HTTP/1.1 503 Service Unavailable", true},
		{"HTTP 503 Service Unavailable", true},
		{"The requested URL returned error: 503", true},
		{"fatal: unable to access 'https://example.test/repo': The requested URL returned error: 503", true},
		{"fatal: unable to access 'https://example.test/credential/ssl': The requested URL returned error: 503", true},
		{"fatal: unable to access 'https://example.test/repo': Recv failure: Connection reset by peer", true},
		{"HTTP 403 curl 22\nfatal: early EOF", false},
		{"The requested URL returned error: 403\nfatal: early EOF", false},
		{"The requested URL returned error: 429", true},
		{"fatal: unable to access URL: Failed to connect", true},
		{"TLS connection handshake failed", false},
		{"TLS certificate verify failed", false},
		{"error: RPC failed; curl 60 SSL certificate problem", false},
		{"HTTP/2 503\nTLS certificate verify failed", false},
		{"fatal: unable to access 'https://example.test/rpc failed': certificate verification failed", false},
		{"error: 503 is not a valid object name", false},
		{"fatal: unable to access 'https://example.test/connection reset': unknown failure", false},
		{"unrelated connection reset text", false},
		{"error: RPC failed; HTTP/2 403", false},
		{"error: RPC failed; HTTP 403", false},
		{"fatal: unable to access 'https://example.test/rpc failed': unknown failure", false},
		{"fatal: unable to access 'https://example.test/error: RPC failed; curl 56': unknown failure", false},
		{"error: RPC failed", false},
		{"unrelated early EOF text", false},
		{"fatal: couldn't find remote ref", false},
		{"fatal: not our ref", false},
		{"unsupported protocol", false},
		{"RPC failed: HTTP 401", false},
		{"RPC failed: HTTP 403", false},
		{"RPC failed: HTTP 404", false},
		{"credential rejected: connection reset", false},
		{"unrecognized failure", false},
	} {
		t.Run(tt.message, func(t *testing.T) {
			if got := sourceFetchTransient(tt.message); got != tt.want {
				t.Fatalf("transient=%t, want %t", got, tt.want)
			}
		})
	}
}

func TestSourceFetchStderrTruncation(t *testing.T) {
	const marker = "\n... omitting 123 bytes ...\n"
	for _, tt := range []struct {
		name, input, want string
	}{
		{"prefix contains marker ending", "progress: 12 bytes ...\nnext\n" + marker + "secret@host/x\nsafe tail", "safe tail"},
		{"prefix contains full marker", "prefix" + marker + "next" + marker + "secret@host/x\nsafe tail", ""},
		{"adjacent markers", "prefix" + marker + strings.TrimPrefix(marker, "\n") + "secret\nsafe tail", ""},
		{"partial URL userinfo", "prefix" + marker + "ser:secret@host/x\nsafe tail", "safe tail"},
		{"partial authorization value", "prefix" + marker + "arer hidden\nsafe tail", "safe tail"},
		{"no complete suffix line", "prefix" + marker + "secret@host/x", ""},
		{"ambiguous large stream", strings.Repeat("x", 64<<10) + "secret@host/x", ""},
		{"misplaced large marker", "prefix" + marker + strings.Repeat("x", 64<<10) + "\nsafe tail", ""},
		{"full retained halves", strings.Repeat("p", 32<<10) + marker + "secret@host/x\n" + strings.Repeat("s", (32<<10)-len("secret@host/x\n")), strings.Repeat("s", 2048)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := sourceFetchStderr(tt.input, nil); got != tt.want {
				t.Fatal("stderr did not retain only the expected safe text")
			}
		})
	}
}

func TestSourceFetchRetryPreservesNonTransportErrors(t *testing.T) {
	for _, tt := range []struct {
		name string
		err  error
		code e.Code
	}{
		{"boundary capability", e.New(e.CodeEngineCapability, "synthetic boundary refusal"), e.CodeEngineCapability},
		{"boundary timeout", e.New(e.CodeTimeout, "synthetic bounded query timeout"), e.CodeTimeout},
		{"coded admission", e.New(e.CodeUsage, "synthetic admission refusal"), e.CodeUsage},
	} {
		t.Run(tt.name, func(t *testing.T) {
			calls, waits := 0, 0
			err := fetchSourceWithRetry(t.Context(), "abc", "checkout", func(context.Context) error {
				calls++
				return tt.err
			}, func(context.Context, time.Duration) error {
				waits++
				return nil
			}, nil, false)
			if calls != 1 || waits != 0 {
				t.Fatalf("run calls=%d wait calls=%d, want 1 and 0", calls, waits)
			}
			if err != tt.err || code(err) != tt.code {
				t.Fatalf("original error/code not preserved: code=%s, want %s", code(err), tt.code)
			}
		})
	}
}

func TestSourceFetchRetryJoinedErrors(t *testing.T) {
	for _, tt := range []struct {
		name        string
		gitErr      error
		cleanup     error
		wantCode    e.Code
		wantSameErr bool
		wantStderr  string
	}{
		{"timeout with cleanup", e.Wrap(e.CodeTimeout, context.DeadlineExceeded, "fetch deadline"), e.New(e.CodeFetchFailed, "cleanup failed"), e.CodeFetchFailed, false, ""},
		{"unavailable with cleanup", e.New(e.CodeUnavailable, "fetch unavailable"), errors.New("cleanup failed"), e.CodeFetchFailed, false, ""},
		{"uncoded cleanup", errors.New("synthetic fetch failure"), errors.New("synthetic cleanup failure"), e.CodeFetchFailed, false, ""},
		{"stderr present", &exec.ExitError{Stderr: []byte("fatal: early EOF")}, errors.New("synthetic cleanup failure"), e.CodeFetchFailed, false, "fatal: early EOF"},
		{"stderr secret sanitized", &exec.ExitError{Stderr: []byte("fatal: SYNTHETIC_TOKEN")}, errors.New("synthetic cleanup failure"), e.CodeFetchFailed, false, "fatal: [redacted]"},
		{"coded cleanup", errors.New("synthetic fetch failure"), e.New(e.CodeUsage, "synthetic cleanup failure"), e.CodeUsage, true, ""},
		{"coded cleanup with stderr", &exec.ExitError{Stderr: []byte("fatal: SYNTHETIC_TOKEN")}, e.New(e.CodeUsage, "synthetic cleanup failure"), e.CodeUsage, false, "fatal: [redacted]"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			joined := errors.Join(tt.gitErr, tt.cleanup)
			calls, waits := 0, 0
			err := fetchSourceWithRetry(t.Context(), "abc", "checkout", func(context.Context) error {
				calls++
				return joined
			}, func(context.Context, time.Duration) error {
				waits++
				return nil
			}, []string{sourcegit.Token + "=SYNTHETIC_TOKEN"}, false)
			if calls != 1 || waits != 0 {
				t.Fatalf("run calls=%d wait calls=%d, want 1 and 0", calls, waits)
			}
			if code(err) != tt.wantCode || !errors.Is(err, tt.gitErr) || !errors.Is(err, tt.cleanup) {
				t.Fatalf("code=%s, error=%v; want code %s and both causes", code(err), err, tt.wantCode)
			}
			if tt.wantSameErr && err != joined {
				t.Fatalf("coded joined error was replaced: %v", err)
			}
			if !tt.wantSameErr && !strings.Contains(err.Error(), "source Git fetch of commit abc into checkout failed after attempt 1 of 3 and its cleanup failed") {
				t.Fatalf("missing fetch and cleanup context: %v", err)
			}
			if tt.wantStderr != "" && (!strings.Contains(err.Error(), ": "+tt.wantStderr) || strings.Contains(err.Error(), "SYNTHETIC_TOKEN")) {
				t.Fatalf("missing sanitized stderr or exposed token: %v", err)
			}
		})
	}
}

func TestSourceFetchStderrRedaction(t *testing.T) {
	for _, tt := range []struct {
		name, input string
		forbidden   []string
		want        string
	}{
		{"query", "fatal: unable to access 'https://h/r.git?private_token=SECRET9/': Could not resolve host: h", []string{"SECRET9", "private_token"}, "fatal: unable to access 'https://h/r.git?[redacted]': Could not resolve host: h"},
		{"apostrophe in path", "'https://h/team's/repo?access_token=SYNTHETIC_PATH'", []string{"SYNTHETIC_PATH", "access_token"}, "'https://h/team's/repo?[redacted]'"},
		{"apostrophe in query", "'https://h/r.git?access_token=SYNTHETIC'QUERY': Could not resolve host: h", []string{"SYNTHETIC", "QUERY", "access_token"}, "'https://h/r.git?[redacted]': Could not resolve host: h"},
		{"normal quoted URL", "'https://h/r.git?access_token=SYNTHETIC_QUOTED'", []string{"SYNTHETIC_QUOTED", "access_token"}, "'https://h/r.git?[redacted]'"},
		{"URL without query unchanged", "fatal: unable to access 'https://h/r.git': Could not resolve host: h", nil, "fatal: unable to access 'https://h/r.git': Could not resolve host: h"},
		{"query whitespace", "https://h/r.git?private_token=SECRET9 next", []string{"SECRET9"}, "https://h/r.git?[redacted] next"},
		{"query double quote", `"ssh://h/r.git?private_token=SECRET9" next`, []string{"SECRET9"}, `"ssh://h/r.git?[redacted] next`},
		{"remote output retained", "remote: please verify your credentials", nil, "remote: please verify your credentials"},
		{"url and header", "https://user:secret@host/x Authorization: Bearer hidden\nnext", []string{"user", "secret", "Bearer hidden"}, ""},
		{"controls", "https://user:\x1bsecret@host/x\rAuthorization: hidden", []string{"secret", "hidden", "\x1b", "\r"}, ""},
		{"tail", strings.Repeat("x", 3000) + " trailing", []string{strings.Repeat("x", 2049)}, ""},
		{"truncated line", "prefix\n... omitting 123 bytes ...\nsecret-fragment\nsafe tail", []string{"secret-fragment", "prefix"}, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := sourceFetchStderr(tt.input, nil)
			if tt.want != "" && got != tt.want {
				t.Fatalf("stderr=%q, want %q", got, tt.want)
			}
			if len(got) > 2048 {
				t.Fatalf("stderr exceeds 2 KiB: %d", len(got))
			}
			for _, secret := range tt.forbidden {
				if strings.Contains(got, secret) {
					t.Fatalf("redaction failed for %q", tt.name)
				}
			}
		})
	}
}

func TestSourceFetchRetryOverlappingTokens(t *testing.T) {
	for _, tt := range []struct {
		name, ambient, explicit string
	}{
		{"ambient prefix", "abc", "abcdef"},
		{"explicit prefix", "abcdef", "abc"},
		{"ambient overlap", "abcd", "cdef"},
		{"explicit overlap", "cdef", "abcd"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv(sourcegit.Token, tt.ambient)
			err := fetchSourceWithRetry(t.Context(), "abc", "checkout", func(context.Context) error {
				return &exec.ExitError{Stderr: []byte("fatal: synthetic abcdef")}
			}, func(context.Context, time.Duration) error {
				t.Fatal("unexpected retry")
				return nil
			}, []string{sourcegit.Token + "=" + tt.explicit}, false)
			want := e.New(e.CodeFetchFailed, "source Git fetch of commit abc into checkout failed after attempt 1 of 3: fatal: synthetic [redacted]")
			if err == nil || code(err) != e.CodeFetchFailed || err.Error() != want.Error() {
				t.Fatal("expected fully redacted fetch error")
			}
		})
	}
}

func TestSourceFetchRetryCanceledRun(t *testing.T) {
	gitErr := &exec.ExitError{Stderr: []byte("fatal: early EOF")}
	cleanup := e.New(e.CodeFetchFailed, "synthetic cleanup failure")
	for _, tt := range []struct {
		name string
		err  error
	}{
		{"plain", gitErr},
		{"joined cleanup", errors.Join(gitErr, cleanup)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			calls := 0
			err := fetchSourceWithRetry(ctx, "abc", "checkout", func(ctx context.Context) error {
				calls++
				cancel()
				return tt.err
			}, func(context.Context, time.Duration) error {
				t.Fatal("unexpected retry")
				return nil
			}, nil, false)
			if calls != 1 {
				t.Fatalf("run calls=%d, want 1", calls)
			}
			if tt.name == "plain" {
				if code(err) != e.CodeTimeout || !errors.Is(err, context.Canceled) {
					t.Fatalf("cancellation classification lost: %v", err)
				}
			} else if !errors.Is(err, tt.err) || !errors.Is(err, cleanup) || code(err) != e.CodeFetchFailed || !strings.Contains(err.Error(), "fatal: early EOF") {
				t.Fatalf("cleanup cause lost: %v", err)
			}
		})
	}
}

func TestSourceFetchRetry(t *testing.T) {
	for _, tt := range []struct {
		name, stderr       string
		failures, attempts int
		wantCode           e.Code
		cancel             bool
	}{
		{"eventual success", "Connection reset", 2, 3, "", false},
		{"curl 3 permanent", "error: RPC failed; curl 3 malformed URL", 9, 1, e.CodeFetchFailed, false},
		{"HTTP 403 permanent", "HTTP 403 curl 22\nfatal: early EOF", 9, 1, e.CodeFetchFailed, false},
		{"HTTP/2 protocol error permanent", "error: RPC failed; curl 92 HTTP/2 stream 1 was not closed cleanly: PROTOCOL_ERROR (err 1)", 9, 1, e.CodeFetchFailed, false},
		{"HTTP/2 internal error retry", "error: RPC failed; curl 92 HTTP/2 stream 1 was not closed cleanly: INTERNAL_ERROR (err 2)", 2, 3, "", false},
		{"HTTP/2 bare permanent", "error: RPC failed; HTTP/2", 9, 1, e.CodeFetchFailed, false},
		{"HTTP 503 retry", "error: RPC failed; HTTP 503 curl 22 The requested URL returned error: 503", 2, 3, "", false},
		{"curl 56 retry", "error: RPC failed; curl 56 Recv failure: Connection reset by peer", 2, 3, "", false},
		{"HTTP 200 curl 56 retry", "error: RPC failed; HTTP 200 curl 56 Recv failure: Connection reset by peer", 2, 3, "", false},
		{"HTTP 200 curl 3 permanent", "error: RPC failed; HTTP 200 curl 3 malformed URL\nfatal: early EOF", 9, 1, e.CodeFetchFailed, false},
		{"permanent", "fatal: couldn't find remote ref", 9, 1, e.CodeFetchFailed, false},
		{"exhausted", "fatal: early EOF final-tail", 9, 3, e.CodeUnavailable, false},
		{"redaction", "fatal: couldn't find remote ref https://user:secret@host/x SYNTHETIC_TOKEN Authorization: Bearer hidden", 9, 1, e.CodeFetchFailed, false},
		{"cancel wait", "Connection reset", 9, 1, e.CodeTimeout, true},
	} {
		for _, route := range []string{"plain", "held"} {
			t.Run(tt.name+"/"+route, func(t *testing.T) {
				if route == "held" && runtime.GOOS != "linux" {
					t.Skip("held source descriptors require Linux")
				}
				toolDir, dir := t.TempDir(), t.TempDir()
				counter := filepath.Join(toolDir, "count")
				// The fixture uses shell builtins in the isolated Git environment.
				script := fmt.Sprintf("#!/bin/sh\nn=0\n[ ! -f %q ] || read -r n < %q\nn=$((n+1))\nprintf '%%s' \"$n\" > %q\nif [ \"$n\" -le %d ]; then printf '%%b\\n' %q >&2; exit 128; fi\n", counter, counter, counter, tt.failures, tt.stderr)
				if err := os.WriteFile(filepath.Join(toolDir, "git"), []byte(script), 0o700); err != nil {
					t.Fatal(err)
				}
				t.Setenv("PATH", toolDir+string(os.PathListSeparator)+os.Getenv("PATH"))
				t.Setenv("HOME", "")
				t.Setenv("XDG_CONFIG_HOME", "")
				t.Setenv("GIT_CONFIG_COUNT", "")
				t.Setenv(sourcegit.Token, "SYNTHETIC_TOKEN")
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				opts := RunOptions{Ctx: ctx}
				if route == "held" {
					file, err := os.Open(dir)
					if err != nil {
						t.Fatal(err)
					}
					defer file.Close()
					opts.fetchDirectory, opts.fetchRepository = file, "https://example.test/repo"
				}
				var delays []time.Duration
				err := fetchSourceWithRetry(ctx, "abc", dir, func(ctx context.Context) error {
					attemptOpts := opts
					attemptOpts.Ctx = ctx
					_, err := sourceFetchGitOut(attemptOpts, dir, "fetch", "origin", "abc")
					return err
				}, func(ctx context.Context, delay time.Duration) error {
					delays = append(delays, delay)
					if tt.cancel {
						cancel()
						return ctx.Err()
					}
					return nil
				}, []string{sourcegit.Token + "=SYNTHETIC_TOKEN"}, route == "plain")
				if code(err) != tt.wantCode {
					t.Fatalf("code=%s error=%v", code(err), err)
				}
				if tt.cancel && !errors.Is(err, context.Canceled) {
					t.Fatalf("cancellation cause lost: %v", err)
				}
				count, readErr := os.ReadFile(counter)
				if readErr != nil || string(count) != fmt.Sprint(tt.attempts) {
					t.Fatalf("attempts=%s error=%v", count, readErr)
				}
				if tt.attempts == 3 && !slices.Equal(delays, []time.Duration{5 * time.Second, 30 * time.Second}) {
					t.Fatalf("delays=%v", delays)
				}
				if tt.name == "permanent" && !strings.Contains(err.Error(), "couldn't find remote ref") {
					t.Fatal(err)
				}
				if tt.name == "exhausted" && (!strings.Contains(err.Error(), "after attempt 3 of 3") || !strings.Contains(err.Error(), "final-tail")) {
					t.Fatal(err)
				}
				if tt.name == "redaction" && (strings.Contains(err.Error(), "user:secret") || strings.Contains(err.Error(), "SYNTHETIC_TOKEN") || strings.Contains(err.Error(), "Bearer hidden")) {
					t.Fatal("credentials leaked")
				}
			})
		}
	}
}

func TestSourceFetchRetryFailureSource(t *testing.T) {
	const commit, dir, repo = "0123456789abcdef", "/source/checkout", "https://h/r.git"
	for _, tt := range []struct {
		name string
		err  error
	}{
		{"Git stderr", &exec.ExitError{Stderr: []byte("fatal: repository not found")}},
		{"empty Git stderr", &exec.ExitError{}},
		{"process error", errors.New("synthetic process start failure")},
	} {
		t.Run(tt.name, func(t *testing.T) {
			err := fetchSourceWithRetry(t.Context(), commit, dir, func(context.Context) error {
				return tt.err
			}, func(context.Context, time.Duration) error {
				t.Fatal("unexpected retry")
				return nil
			}, nil, true)
			if code(err) != e.CodeFetchFailed {
				t.Fatalf("code=%s, want %s", code(err), e.CodeFetchFailed)
			}
			message := err.Error()
			for _, want := range []string{commit, dir, "failed after attempt 1 of 3", sourcegit.LocalCredentialPolicy} {
				if !strings.Contains(message, want) {
					t.Fatalf("error %q missing %q", message, want)
				}
			}
			if strings.Contains(message, repo) || strings.Contains(message, "1 attempts") {
				t.Fatalf("unexpected source failure message: %s", message)
			}
			if tt.name == "Git stderr" && !strings.Contains(message, "fatal: repository not found") {
				t.Fatal("Git stderr was lost")
			}
		})
	}
}

func TestSourceFetchRetryAttemptDeadline(t *testing.T) {
	original := sourceFetchAttemptTimeout
	sourceFetchAttemptTimeout = 5 * time.Millisecond
	t.Cleanup(func() { sourceFetchAttemptTimeout = original })
	for _, tt := range []struct {
		name       string
		cancelRun  bool
		wantCode   e.Code
		wantCause  error
		wantDetail string
	}{
		{"attempt deadline", false, e.CodeTimeout, context.DeadlineExceeded, "exceeded its time limit"},
		{"parent cancellation", true, e.CodeTimeout, context.Canceled, "canceled"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			calls := 0
			err := fetchSourceWithRetry(ctx, "pinned-commit", "/source/checkout", func(attemptCtx context.Context) error {
				calls++
				if _, ok := attemptCtx.Deadline(); !ok {
					t.Fatal("attempt context has no deadline")
				}
				if tt.cancelRun {
					cancel()
				}
				<-attemptCtx.Done()
				return e.Wrap(e.CodeTimeout, attemptCtx.Err(), "Git execution canceled")
			}, func(context.Context, time.Duration) error {
				t.Fatal("unexpected retry")
				return nil
			}, nil, false)
			if calls != 1 || code(err) != tt.wantCode || !errors.Is(err, tt.wantCause) {
				t.Fatalf("calls=%d error=%v", calls, err)
			}
			if !strings.Contains(err.Error(), tt.wantDetail) {
				t.Fatalf("error missing deadline detail: %v", err)
			}
			if !tt.cancelRun {
				if ctx.Err() != nil || !strings.Contains(err.Error(), "pinned-commit") || !strings.Contains(err.Error(), "/source/checkout") {
					t.Fatalf("attempt deadline lost source or canceled parent: %v", err)
				}
			}
		})
	}
}

func TestSourceFetchLocalRoute(t *testing.T) {
	originalWait, originalTimeout := sourceFetchWait, sourceFetchAttemptTimeout
	sourceFetchWait = func(context.Context, time.Duration) error { return nil }
	t.Cleanup(func() {
		sourceFetchWait, sourceFetchAttemptTimeout = originalWait, originalTimeout
	})
	for _, tt := range []struct {
		name, stderr string
		attempts     int
		wantCode     e.Code
		block        bool
	}{
		{"transient", "error: RPC failed; HTTP 503 curl 22 The requested URL returned error: 503", 2, "", false},
		{"permanent", "fatal: repository not found", 1, e.CodeFetchFailed, false},
		{"attempt deadline", "", 1, e.CodeTimeout, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			tools, root := t.TempDir(), t.TempDir()
			counter := filepath.Join(tools, "count")
			node := ir.Node{Kind: ir.KindFetch, Repo: "https://h/r.git", Commit: testSourceCommit, TreeHash: testSourceTree, Dest: "checkout"}
			// Match operations after the same global options used by the local Git owner.
			script := fmt.Sprintf(`#!/bin/sh
for arg do
  case "$arg" in
    fetch)
      n=0
      [ ! -f %[1]q ] || read -r n < %[1]q
      n=$((n+1))
      printf '%%s' "$n" > %[1]q
      if [ %[2]t = true ]
      then
        exec sleep 600
      fi
      if [ "$n" -eq 1 ]
      then
        printf '%%s\n' %[3]q >&2
        exit 128
      fi
      exit 0
      ;;
    rev-parse)
      [ -f %[1]q ] || exit 128
      case "$*" in
        *'HEAD^{tree}'*) printf '%%s\n' %[5]q ;;
        *) printf '%%s\n' %[4]q ;;
      esac
      exit 0
      ;;
    init|remote|checkout|status) exit 0 ;;
  esac
done
exit 128
`, counter, tt.block, tt.stderr, node.Commit, node.TreeHash)
			if err := os.WriteFile(filepath.Join(tools, "git"), []byte(script), 0o700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", tools+string(os.PathListSeparator)+os.Getenv("PATH"))
			t.Setenv("HOME", "")
			t.Setenv("XDG_CONFIG_HOME", "")
			t.Setenv("GIT_CONFIG_COUNT", "")
			sourceFetchAttemptTimeout = originalTimeout
			parentTimeout := 5 * time.Second
			if tt.block {
				// The deadline only needs to outlast shell startup of the fake git.
				sourceFetchAttemptTimeout = 3 * time.Second
				parentTimeout = 30 * time.Second
			}
			ctx, cancel := context.WithTimeout(t.Context(), parentTimeout)
			defer cancel()
			err := (Local{}).fetch(node, RunOptions{Ctx: ctx, SourceRoot: root})
			if code(err) != tt.wantCode {
				t.Fatalf("code=%s, want %s, error=%v", code(err), tt.wantCode, err)
			}
			count, readErr := os.ReadFile(counter)
			if readErr != nil || string(count) != fmt.Sprint(tt.attempts) {
				t.Fatalf("fetch calls=%s, want %d, read error=%v", count, tt.attempts, readErr)
			}
			if err != nil {
				for _, want := range []string{node.Commit, filepath.Join(root, node.Dest), sourcegit.LocalCredentialPolicy} {
					if !strings.Contains(err.Error(), want) {
						t.Fatalf("error %q missing %q", err, want)
					}
				}
				if strings.Contains(err.Error(), node.Repo) {
					t.Fatalf("error contains repository URL: %v", err)
				}
				if tt.block && !strings.Contains(err.Error(), "exceeded its time limit") {
					t.Fatalf("attempt deadline detail lost: %v", err)
				}
			}
		})
	}
}

func TestSourceFetchCanceledCallerCleanupPrecedence(t *testing.T) {
	for _, cleanup := range []error{errors.New("cleanup failed"), e.New(e.CodeFetchFailed, "cleanup failed")} {
		t.Run(cleanup.Error(), func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			calls := 0
			err := fetchSourceWithRetry(ctx, "abc", "checkout", func(context.Context) error {
				calls++
				cancel()
				return errors.Join(context.Canceled, cleanup)
			}, func(context.Context, time.Duration) error { t.Fatal("unexpected retry"); return nil }, nil, false)
			if calls != 1 || code(err) != e.CodeFetchFailed || e.ExitCode(err) != 20 || !errors.Is(err, cleanup) || !errors.Is(err, context.Canceled) {
				t.Fatalf("attempts=%d code=%s error=%v", calls, code(err), err)
			}
		})
	}
}
