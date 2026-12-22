// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
	"github.com/google/go-containerregistry/pkg/v1/remote"
)

func TestAcquisitionSourceRetryCodes(t *testing.T) {
	for _, tc := range []struct {
		name, stderr   string
		code           e.Code
		exit, attempts int
		deadline       bool
	}{
		{"5xx", "fatal: HTTP 503", e.CodeUnavailable, 30, 3, false},
		{"429", "fatal: HTTP 429", e.CodeUnavailable, 30, 3, false},
		{"EOF", "fatal: early EOF", e.CodeUnavailable, 30, 3, false},
		{"DNS", "fatal: Could not resolve host: fixture.invalid", e.CodeUnavailable, 30, 3, false},
		{"transport timeout", "error: RPC failed; curl 28 Operation timed out", e.CodeTimeout, 31, 3, false},
		{"missing ref", "fatal: couldn't find remote ref", e.CodeFetchFailed, 20, 1, false},
		{"auth and EOF", "fatal: Authentication failed\nfatal: early EOF", e.CodeFetchFailed, 20, 1, false},
		{"certificate and EOF", "fatal: certificate verification failed\nfatal: early EOF", e.CodeFetchFailed, 20, 1, false},
		{"reset", "fatal: unable to access 'https://fixture.invalid/repo': Recv failure: Connection reset by peer", e.CodeUnavailable, 30, 3, false},
		{"GnuTLS", "error: RPC failed; curl 7 GnuTLS recv error (-110): The TLS connection was non-properly terminated.\nfatal: expected 'packfile'", e.CodeUnavailable, 30, 3, false},
		{"OpenSSL", "error: RPC failed; curl 35 OpenSSL SSL_read: error:0A000126:SSL routines::unexpected eof while reading, errno 0\nfatal: expected 'packfile'", e.CodeUnavailable, 30, 3, false},
		{"OpenSSL curl 56", "error: RPC failed; curl 56 OpenSSL SSL_read: error:0A000126:SSL routines::unexpected eof while reading, errno 0\nfatal: early EOF", e.CodeUnavailable, 30, 3, false},
		{"TLS termination", "error: RPC failed; curl 7 The TLS connection was non-properly terminated.", e.CodeFetchFailed, 20, 1, false},
		{"recv error", "error: RPC failed; curl 7 recv error (-110)", e.CodeFetchFailed, 20, 1, false},
		{"RPC early EOF", "error: RPC failed; curl 7 early EOF", e.CodeFetchFailed, 20, 1, false},
		{"RPC packfile", "error: RPC failed; curl 7 expected 'packfile'", e.CodeFetchFailed, 20, 1, false},
		{"RPC hung up", "error: RPC failed; curl 7 the remote end hung up unexpectedly", e.CodeFetchFailed, 20, 1, false},
		{"hung up following transport", "error: RPC failed; curl 7 GnuTLS recv error (-110): The TLS connection was non-properly terminated.\nfatal: the remote end hung up unexpectedly", e.CodeUnavailable, 30, 3, false},
		{"GnuTLS auth", "error: RPC failed; curl 7 GnuTLS recv error (-110): The TLS connection was non-properly terminated.\nfatal: expected 'packfile'\nfatal: Authentication failed", e.CodeFetchFailed, 20, 1, false},
		{"GnuTLS missing repo", "error: RPC failed; curl 7 GnuTLS recv error (-110): The TLS connection was non-properly terminated.\nfatal: expected 'packfile'\nfatal: repository 'https://fixture.invalid/repo' not found", e.CodeFetchFailed, 20, 1, false},
		{"GnuTLS missing ref", "error: RPC failed; curl 7 GnuTLS recv error (-110): The TLS connection was non-properly terminated.\nfatal: expected 'packfile'\nfatal: couldn't find remote ref", e.CodeFetchFailed, 20, 1, false},
		{"GnuTLS certificate", "error: RPC failed; curl 7 GnuTLS recv error (-110): The TLS connection was non-properly terminated.\nfatal: expected 'packfile'\nfatal: certificate verification failed", e.CodeFetchFailed, 20, 1, false},
		{"GnuTLS disk", "error: RPC failed; curl 7 GnuTLS recv error (-110): The TLS connection was non-properly terminated.\nfatal: expected 'packfile'\nfatal: write error: No space left on device", e.CodeFetchFailed, 20, 1, false},
		{"OpenSSL auth", "error: RPC failed; curl 35 OpenSSL SSL_read: error:0A000126:SSL routines::unexpected eof while reading, errno 0\nfatal: expected 'packfile'\nfatal: Authentication failed", e.CodeFetchFailed, 20, 1, false},
		{"OpenSSL missing repo", "error: RPC failed; curl 35 OpenSSL SSL_read: error:0A000126:SSL routines::unexpected eof while reading, errno 0\nfatal: expected 'packfile'\nfatal: repository 'https://fixture.invalid/repo' not found", e.CodeFetchFailed, 20, 1, false},
		{"OpenSSL missing ref", "error: RPC failed; curl 35 OpenSSL SSL_read: error:0A000126:SSL routines::unexpected eof while reading, errno 0\nfatal: expected 'packfile'\nfatal: couldn't find remote ref", e.CodeFetchFailed, 20, 1, false},
		{"OpenSSL certificate", "error: RPC failed; curl 35 OpenSSL SSL_read: error:0A000126:SSL routines::unexpected eof while reading, errno 0\nfatal: expected 'packfile'\nfatal: certificate verification failed", e.CodeFetchFailed, 20, 1, false},
		{"OpenSSL disk", "error: RPC failed; curl 35 OpenSSL SSL_read: error:0A000126:SSL routines::unexpected eof while reading, errno 0\nfatal: expected 'packfile'\nfatal: write error: No space left on device", e.CodeFetchFailed, 20, 1, false},
		{"attempt deadline", "", e.CodeTimeout, 31, 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			old := sourceFetchAttemptTimeout
			if tc.deadline {
				sourceFetchAttemptTimeout = time.Millisecond
			}
			defer func() { sourceFetchAttemptTimeout = old }()
			err := fetchSourceWithRetry(t.Context(), "commit", "checkout", func(ctx context.Context) error {
				calls++
				if tc.deadline {
					<-ctx.Done()
					return ctx.Err()
				}
				return &exec.ExitError{Stderr: []byte(tc.stderr)}
			}, func(context.Context, time.Duration) error { return nil }, nil, false)
			if code(err) != tc.code || e.ExitCode(err) != tc.exit || calls != tc.attempts {
				t.Fatalf("code=%s exit=%d attempts=%d: %v; want %s/%d/%d", code(err), e.ExitCode(err), calls, err, tc.code, tc.exit, tc.attempts)
			}
		})
	}
}

func TestAcquisitionBlobCodes(t *testing.T) {
	for _, tc := range []struct {
		name      string
		status    int
		truncated bool
		code      e.Code
		exit      int
	}{
		{"503", 503, false, e.CodeUnavailable, 30}, {"429", 429, false, e.CodeUnavailable, 30},
		{"408", 408, false, e.CodeUnavailable, 30},
		{"404", 404, false, e.CodeFetchFailed, 20}, {"auth", 403, false, e.CodeFetchFailed, 20},
		{"truncated", 200, true, e.CodeUnavailable, 30}, {"mismatch", 200, false, e.CodeVerifyFailed, 22},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v2/" {
					w.WriteHeader(200)
					return
				}
				if tc.truncated {
					w.Header().Set("Content-Length", "99")
				}
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, "partial")
			}))
			defer server.Close()
			root := t.TempDir()
			node := ociBlobPullNode(strings.TrimPrefix(server.URL, "http://"), sha256Of([]byte("expected")))
			artifact, err := (Local{}).ExecNode(node, RunOptions{Ctx: t.Context(), SourceRoot: filepath.Join(root, "src")})
			if code(err) != tc.code || e.ExitCode(err) != tc.exit || artifact != nil {
				t.Fatalf("artifact=%v code=%s exit=%d: %v; want %s/%d", artifact, code(err), e.ExitCode(err), err, tc.code, tc.exit)
			}
			release := ir.Node{ID: "pull-tool", Kind: ir.KindPull, Component: "tool", Artifact: "https://fixture.invalid/archive", Digest: sha256Of([]byte("expected executable")), Platform: "linux/amd64", Network: ir.NetworkDefault, OutputType: "host-package", ArtifactPath: "tool", Version: "1.2.3", Env: []ir.EnvVar{{Name: "SOURCE_DATE_EPOCH", Value: "1"}}, ExecutableArchive: &ir.ExecutableArchive{Digest: sha256Of([]byte("expected archive")), Member: "bin/tool"}}
			client := &http.Client{Transport: releaseExecutableRoundTripper(func(*http.Request) (*http.Response, error) {
				var body io.Reader = strings.NewReader("partial")
				if tc.truncated {
					body = releaseExecutableRoundTripReader(func([]byte) (int, error) { return 0, io.ErrUnexpectedEOF })
				}
				return &http.Response{StatusCode: tc.status, Body: io.NopCloser(body)}, nil
			})}
			_, _, err = downloadReleaseExecutableWithClient(t.Context(), release, root, "tool", client)
			if code(err) != tc.code || e.ExitCode(err) != tc.exit {
				t.Fatalf("release error=%v exit=%d want %s/%d", err, e.ExitCode(err), tc.code, tc.exit)
			}
			_ = filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
				if err == nil && !entry.IsDir() {
					t.Errorf("partial file published: %s", path)
				}
				return err
			})
		})
	}
}

func TestAcquisitionHTTPSReadCodes(t *testing.T) {
	for _, tc := range []struct {
		name  string
		cause error
		code  e.Code
		exit  int
	}{
		{"temporary DNS", &net.DNSError{IsTemporary: true}, e.CodeUnavailable, 30},
		{"read timeout", &net.DNSError{IsTimeout: true}, e.CodeTimeout, 31},
		{"missing DNS", &net.OpError{Op: "dial", Err: &net.DNSError{IsNotFound: true}}, e.CodeFetchFailed, 20},
		{"EOF", io.ErrUnexpectedEOF, e.CodeUnavailable, 30},
		{"deadline", context.DeadlineExceeded, e.CodeTimeout, 31},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := &http.Client{Transport: releaseExecutableRoundTripper(func(*http.Request) (*http.Response, error) { return nil, tc.cause })}
			root := t.TempDir()
			_, _, err := downloadVerifyWithRetry(t.Context(), "https://fixture.invalid/file", root, "file", sha256Of(nil), client, func(context.Context, time.Duration) error { t.Fatal("unexpected wait"); return nil })
			if code(err) != tc.code || e.ExitCode(err) != tc.exit {
				t.Fatalf("code=%s exit=%d: %v; want %s/%d", code(err), e.ExitCode(err), err, tc.code, tc.exit)
			}
			release := ir.Node{ID: "pull-tool", Kind: ir.KindPull, Component: "tool", Artifact: "https://fixture.invalid/archive", Digest: sha256Of([]byte("executable")), Platform: "linux/amd64", Network: ir.NetworkDefault, OutputType: "host-package", ArtifactPath: "tool", Version: "1.2.3", Env: []ir.EnvVar{{Name: "SOURCE_DATE_EPOCH", Value: "1"}}, ExecutableArchive: &ir.ExecutableArchive{Digest: sha256Of([]byte("archive")), Member: "bin/tool"}}
			_, _, err = downloadReleaseExecutableWithClient(t.Context(), release, root, "tool", client)
			if code(err) != tc.code || e.ExitCode(err) != tc.exit {
				t.Fatalf("release error=%v exit=%d want %s/%d", err, e.ExitCode(err), tc.code, tc.exit)
			}
			entries, readErr := os.ReadDir(root)
			if readErr != nil || len(entries) != 0 {
				t.Fatalf("partial output: %v %v", entries, readErr)
			}
		})
	}
}

func TestAcquisitionDownloadCleanupPrecedence(t *testing.T) {
	for _, mode := range []string{"HTTPS", "OCI"} {
		for _, tc := range []struct{ cleanupFails, canceled, cancelOnClose bool }{{false, false, false}, {true, false, false}, {false, true, false}, {true, true, false}, {true, false, true}} {
			cleanupFails := tc.cleanupFails
			t.Run(fmt.Sprintf("%s/cleanupFails=%t/canceled=%t/close=%t", mode, cleanupFails, tc.canceled, tc.cancelOnClose), func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				root := t.TempDir()
				body := releaseExecutableRoundTripReader(func([]byte) (int, error) {
					if cleanupFails {
						entries, err := os.ReadDir(root)
						if err != nil || len(entries) != 1 {
							t.Fatalf("private file: %v %v", entries, err)
						}
						temporary := filepath.Join(root, entries[0].Name())
						if err := os.Rename(temporary, filepath.Join(root, "held")); err != nil {
							t.Fatal(err)
						}
						// A directory at the private name makes Unlinkat(..., 0) fail,
						// without depending on permission bits or elevated-user behavior.
						if err := os.Mkdir(temporary, 0700); err != nil {
							t.Fatal(err)
						}
					}
					if tc.canceled {
						cancel()
						return 0, errors.Join(io.ErrUnexpectedEOF, ctx.Err())
					}
					return 0, io.ErrUnexpectedEOF
				})
				roundTripper := releaseExecutableRoundTripper(func(r *http.Request) (*http.Response, error) {
					var reader io.Reader = body
					if r.URL.Path == "/v2/" {
						reader = strings.NewReader("")
					}
					responseBody := io.NopCloser(reader)
					if tc.cancelOnClose && r.URL.Path != "/v2/" {
						responseBody = &downloadResponseBody{Reader: reader, onClose: cancel}
					}
					return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: responseBody, Request: r}, nil
				})
				var err error
				var sum string
				var size int64
				if mode == "HTTPS" {
					sum, size, err = downloadVerifyWithRetry(ctx, "https://fixture.invalid/file", root, "file", sha256Of(nil), &http.Client{Transport: roundTripper}, func(context.Context, time.Duration) error { t.Fatal("unexpected retry"); return nil })
				} else {
					previous := remote.DefaultTransport
					remote.DefaultTransport = roundTripper
					defer func() { remote.DefaultTransport = previous }()
					sum, size, err = downloadOCIBlobVerify(ctx, "oci-blob://fixture.invalid/charts/demo@"+sha256Of(nil), root, "file", sha256Of(nil))
				}
				want := e.CodeUnavailable
				if tc.canceled {
					want = e.CodeTimeout
				}
				if cleanupFails {
					want = e.CodeFetchFailed
				}
				if code(err) != want || ((!tc.canceled || cleanupFails) && !errors.Is(err, io.ErrUnexpectedEOF)) || sum != "" || size != 0 {
					t.Fatalf("sum=%s size=%d code=%s want=%s error=%v", sum, size, code(err), want, err)
				}
				if tc.canceled && !errors.Is(err, context.Canceled) {
					t.Fatalf("cancellation cause missing: %v", err)
				}
				if tc.cancelOnClose && ctx.Err() != context.Canceled {
					t.Fatal("response close did not cancel the caller")
				}
				if cleanupFails && !errors.Is(err, syscall.EISDIR) && !errors.Is(err, syscall.EPERM) {
					t.Fatalf("cleanup cause missing: %v", err)
				}
				if _, statErr := os.Stat(filepath.Join(root, "file")); !os.IsNotExist(statErr) {
					t.Fatalf("partial output published: %v", statErr)
				}
				if !cleanupFails {
					entries, readErr := os.ReadDir(root)
					if readErr != nil || len(entries) != 0 {
						t.Fatalf("cleanup: %v %v", entries, readErr)
					}
				}
			})
		}
	}
}
