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
)

func TestSourceFetchTransient(t *testing.T) {
	for _, tt := range []struct {
		message string
		want    bool
	}{
		{"fatal: Could not resolve host: example.test", true},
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
		{"error: RPC failed; HTTP/2 503", true},
		{"error: RPC failed; HTTP/2 stream 1 was not closed cleanly: PROTOCOL_ERROR (err 1)", false},
		{"error: RPC failed; HTTP/2 stream 1 was not closed cleanly: INTERNAL_ERROR (err 2)", true},
		{"fatal: rpc failed; http/2 stream 12 was not closed cleanly: cancel", true},
		{"error: RPC failed; HTTP/2 stream 3 was not closed cleanly: REFUSED_STREAM", true},
		{"error: RPC failed; HTTP/2 stream 4 was not closed cleanly: ENHANCE_YOUR_CALM", true},
		{"error: RPC failed; HTTP/2 stream 1 was not closed cleanly: INTERNAL_ERROR_EXTRA", false},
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
	cleanup := e.New(e.CodeFetchFailed, "synthetic cleanup failure")
	for _, tt := range []struct {
		name string
		err  error
		code e.Code
	}{
		{"boundary capability", e.New(e.CodeEngineCapability, "synthetic boundary refusal"), e.CodeEngineCapability},
		{"boundary timeout", e.New(e.CodeTimeout, "synthetic bounded query timeout"), e.CodeTimeout},
		{"coded admission", e.New(e.CodeUsage, "synthetic admission refusal"), e.CodeUsage},
		{"joined cleanup", errors.Join(&exec.ExitError{Stderr: []byte("fatal: early EOF")}, cleanup), e.CodeFetchFailed},
		{"wrapped joined cleanup", fmt.Errorf("synthetic wrapper: %w", errors.Join(&exec.ExitError{Stderr: []byte("fatal: early EOF")}, cleanup)), e.CodeFetchFailed},
	} {
		t.Run(tt.name, func(t *testing.T) {
			calls, waits := 0, 0
			err := fetchSourceWithRetry(t.Context(), func() error {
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

func TestSourceFetchStderrRedaction(t *testing.T) {
	for _, tt := range []struct {
		name, input string
		forbidden   []string
	}{
		{"url and header", "https://user:secret@host/x Authorization: Bearer hidden\nnext", []string{"user", "secret", "Bearer hidden"}},
		{"controls", "https://user:\x1bsecret@host/x\rAuthorization: hidden", []string{"secret", "hidden", "\x1b", "\r"}},
		{"tail", strings.Repeat("x", 3000) + " trailing", []string{strings.Repeat("x", 2049)}},
		{"truncated line", "prefix\n... omitting 123 bytes ...\nsecret-fragment\nsafe tail", []string{"secret-fragment", "prefix"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := sourceFetchStderr(tt.input, nil)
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
			err := fetchSourceWithRetry(t.Context(), func() error {
				return &exec.ExitError{Stderr: []byte("fatal: synthetic abcdef")}
			}, func(context.Context, time.Duration) error {
				t.Fatal("unexpected retry")
				return nil
			}, []string{sourcegit.Token + "=" + tt.explicit}, false)
			want := e.New(e.CodeFetchFailed, "source Git fetch failed after 1 attempts: fatal: synthetic [redacted]")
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
		{"wrapped joined cleanup", fmt.Errorf("synthetic wrapper: %w", errors.Join(gitErr, cleanup))},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			calls := 0
			err := fetchSourceWithRetry(ctx, func() error {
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
			} else if err != tt.err || !errors.Is(err, cleanup) || code(err) != e.CodeFetchFailed {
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
		{"HTTP/2 protocol error permanent", "error: RPC failed; HTTP/2 stream 1 was not closed cleanly: PROTOCOL_ERROR (err 1)", 9, 1, e.CodeFetchFailed, false},
		{"HTTP/2 internal error retry", "error: RPC failed; HTTP/2 stream 1 was not closed cleanly: INTERNAL_ERROR (err 2)", 2, 3, "", false},
		{"HTTP/2 bare permanent", "error: RPC failed; HTTP/2", 9, 1, e.CodeFetchFailed, false},
		{"HTTP/2 503 retry", "error: RPC failed; HTTP/2 503", 2, 3, "", false},
		{"curl 56 retry", "error: RPC failed; curl 56 Recv failure: Connection reset by peer", 2, 3, "", false},
		{"HTTP 200 curl 56 retry", "error: RPC failed; HTTP 200 curl 56 Recv failure: Connection reset by peer", 2, 3, "", false},
		{"HTTP 200 curl 3 permanent", "error: RPC failed; HTTP 200 curl 3 malformed URL\nfatal: early EOF", 9, 1, e.CodeFetchFailed, false},
		{"permanent", "fatal: couldn't find remote ref", 9, 1, e.CodeFetchFailed, false},
		{"exhausted", "fatal: early EOF final-tail", 9, 3, e.CodeFetchFailed, false},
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
				// The fixture uses shell builtins only; the admitted Git environment is isolated.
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
				err := fetchSourceWithRetry(ctx, func() error {
					_, err := sourceFetchGitOut(opts, dir, "fetch", "origin", "abc")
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
				if tt.attempts == 3 && !slices.Equal(delays, []time.Duration{2 * time.Second, 6 * time.Second}) {
					t.Fatalf("delays=%v", delays)
				}
				if tt.name == "permanent" && !strings.Contains(err.Error(), "couldn't find remote ref") {
					t.Fatal(err)
				}
				if tt.name == "exhausted" && (!strings.Contains(err.Error(), "after 3 attempts") || !strings.Contains(err.Error(), "final-tail")) {
					t.Fatal(err)
				}
				if tt.name == "redaction" && (strings.Contains(err.Error(), "user:secret") || strings.Contains(err.Error(), "SYNTHETIC_TOKEN") || strings.Contains(err.Error(), "Bearer hidden")) {
					t.Fatal("credentials leaked")
				}
			})
		}
	}
}
