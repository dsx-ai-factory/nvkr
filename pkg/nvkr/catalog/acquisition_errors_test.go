// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package catalog

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/remote/transport"
)

func TestAcquisitionCatalogHTTPCode(t *testing.T) {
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
		{"truncated", 200, true, e.CodeUnavailable, 30},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if tc.truncated {
					w.Header().Set("Content-Length", "99")
				}
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, "part")
			}))
			defer server.Close()
			previous := http.DefaultTransport
			http.DefaultTransport = server.Client().Transport
			defer func() { http.DefaultTransport = previous }()
			for _, read := range []func(context.Context, string, int64) (string, error){
				func(ctx context.Context, url string, _ int64) (string, error) {
					pin, err := resolveToolWithClient(ctx, ToolSource{Format: "raw", URL: url, Platform: "linux/amd64", ExecutablePath: "tool"}, Pin{Tag: "v1.0.0"}, server.Client())
					return pin.ArchiveDigest, err
				},
				httpSHA256, func(ctx context.Context, url string, limit int64) (string, error) {
					body, err := httpGetBody(ctx, url, limit)
					return string(body), err
				},
			} {
				data, err := read(t.Context(), server.URL, 100)
				assertCatalogContractCode(t, err, tc.code)
				if data != "" || e.ExitCode(err) != tc.exit {
					t.Fatalf("partial=%q exit=%d want %d", data, e.ExitCode(err), tc.exit)
				}
			}
		})
	}
}

func TestAcquisitionSourcePinCodes(t *testing.T) {
	for _, tc := range []struct {
		name, diagnostic string
		code             e.Code
		exit             int
	}{
		{"503", "fatal: HTTP 503", e.CodeUnavailable, 30}, {"429", "fatal: HTTP 429", e.CodeUnavailable, 30},
		{"EOF", "fatal: early EOF", e.CodeUnavailable, 30},
		{"reset", "fatal: unable to access 'https://fixture.invalid/repo': Recv failure: Connection reset by peer", e.CodeUnavailable, 30},
		{"GnuTLS", "error: RPC failed; curl 7 GnuTLS recv error (-110): The TLS connection was non-properly terminated.\nfatal: expected 'packfile'", e.CodeUnavailable, 30},
		{"OpenSSL", "error: RPC failed; curl 35 OpenSSL SSL_read: error:0A000126:SSL routines::unexpected eof while reading, errno 0\nfatal: expected 'packfile'", e.CodeUnavailable, 30},
		{"OpenSSL curl 56", "error: RPC failed; curl 56 OpenSSL SSL_read: error:0A000126:SSL routines::unexpected eof while reading, errno 0\nfatal: early EOF", e.CodeUnavailable, 30},
		{"GnuTLS certificate mixed", "error: RPC failed; curl 7 GnuTLS recv error (-110): The TLS connection was non-properly terminated.\nfatal: expected 'packfile'\nfatal: certificate verification failed", e.CodeFetchFailed, 20},
		{"OpenSSL certificate mixed", "error: RPC failed; curl 35 OpenSSL SSL_read: error:0A000126:SSL routines::unexpected eof while reading, errno 0\nfatal: expected 'packfile'\nfatal: certificate verification failed", e.CodeFetchFailed, 20},
		{"SSH timeout", "ssh: connect to host fixture.invalid port 22: Connection timed out\nfatal: Could not read from remote repository.", e.CodeTimeout, 31},
		{"SSH auth", "git@fixture.invalid: Permission denied (publickey).\nfatal: Could not read from remote repository.", e.CodeFetchFailed, 20},
		{"remote progress", "remote: warning: remote error: progress reporter unavailable\nfatal: early EOF", e.CodeUnavailable, 30},
		{"remote fatal", "remote: fatal: remote error: denied\nfatal: early EOF", e.CodeFetchFailed, 20},
		{"transport timeout", "fatal: unable to access 'https://fixture.invalid/repo': Operation timed out", e.CodeTimeout, 31},
		{"auth mixed", "fatal: Authentication failed\nfatal: early EOF", e.CodeFetchFailed, 20},
		{"404", "fatal: HTTP 404", e.CodeFetchFailed, 20},
		{"certificate", "fatal: certificate verification failed", e.CodeFetchFailed, 20},
		{"disk full mixed", "fatal: write error: No space left on device\nfatal: early EOF", e.CodeFetchFailed, 20},
		{"missing repository mixed", "fatal: repository 'https://fixture.invalid/repo' not found\nfatal: early EOF", e.CodeFetchFailed, 20},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tools := t.TempDir()
			t.Setenv("NVKR_TEST_GIT_DIAGNOSTIC", tc.diagnostic)
			if err := os.WriteFile(filepath.Join(tools, "git"), []byte("#!/bin/sh\nprintf '%s\\n' \"$NVKR_TEST_GIT_DIAGNOSTIC\" >&2\nexit 128\n"), 0700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", tools+string(os.PathListSeparator)+os.Getenv("PATH"))
			tags, err := ListTags(t.Context(), "https://fixture.invalid/repo")
			assertCatalogContractCode(t, err, tc.code)
			if tags != nil || e.ExitCode(err) != tc.exit {
				t.Fatalf("tags=%v exit=%d want %d", tags, e.ExitCode(err), tc.exit)
			}
			pin, err := ResolvePin(t.Context(), Source{Repo: "https://fixture.invalid/repo"}, "v1.0.0")
			assertCatalogContractCode(t, err, tc.code)
			if pin.Commit != "" || e.ExitCode(err) != tc.exit {
				t.Fatalf("pin=%+v exit=%d want %d", pin, e.ExitCode(err), tc.exit)
			}
			pin, err = resolveSourceRevisionWithGit(t.Context(), Source{Repo: "https://fixture.invalid/repo"}, "v1.0.0", "commit", func(_ context.Context, _ string, args ...string) (string, error) {
				if args[0] == "fetch" {
					return tc.diagnostic, errors.New("git failed")
				}
				return "", nil
			})
			assertCatalogContractCode(t, err, tc.code)
			if pin.Commit != "" || e.ExitCode(err) != tc.exit {
				t.Fatalf("pin=%+v exit=%d", pin, e.ExitCode(err))
			}
			calls := 0
			_, err = openPinnedTreeWithRetry(t.Context(), func(ctx context.Context) (pinnedTree, error) {
				calls++
				_, err := pinTreeGit(ctx, t.TempDir(), 8192, "fetch", "origin", "commit")
				return nil, err
			}, func(context.Context, time.Duration) error { return nil })
			wantCalls := 1
			if tc.code == e.CodeUnavailable || tc.code == e.CodeTimeout {
				wantCalls = 3
			}
			if calls != wantCalls {
				t.Fatalf("attempts=%d want %d", calls, wantCalls)
			}
			assertCatalogContractCode(t, err, tc.code)
			if e.ExitCode(err) != tc.exit {
				t.Fatalf("tree exit=%d", e.ExitCode(err))
			}
		})
	}
}

func TestAcquisitionSourcePinUsesDeterministicDiagnostics(t *testing.T) {
	tools := t.TempDir()
	script := "#!/bin/sh\nif test \"$LC_ALL\" = C; then printf '%s\\n' 'fatal: HTTP 503' >&2; else printf '%s\\n' 'localized failure' >&2; fi\nexit 128\n"
	if err := os.WriteFile(filepath.Join(tools, "git"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", tools+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("LC_ALL", "fr_FR.UTF-8")
	for _, args := range [][]string{{"ls-remote", "https://fixture.invalid/repo"}, {"fetch", "origin", "commit"}} {
		out, err := gitAt(t.Context(), t.TempDir(), args...)
		if err == nil || out != "fatal: HTTP 503\n" {
			t.Fatalf("git %s diagnostics=%q error=%v", args[0], out, err)
		}
	}
	_, err := ResolvePin(t.Context(), Source{Repo: "https://fixture.invalid/repo"}, "v1.0.0")
	assertCatalogContractCode(t, err, e.CodeUnavailable)
}

func TestAcquisitionCatalogTransportCodes(t *testing.T) {
	for _, tc := range []struct {
		name  string
		cause error
		code  e.Code
		exit  int
	}{
		{"503", &transport.Error{StatusCode: 503}, e.CodeUnavailable, 30},
		{"429", &transport.Error{StatusCode: 429}, e.CodeUnavailable, 30},
		{"dial", &net.OpError{Op: "dial", Err: syscall.ECONNREFUSED}, e.CodeUnavailable, 30},
		{"temporary DNS", &net.DNSError{IsTemporary: true}, e.CodeUnavailable, 30},
		{"timeout", &net.DNSError{IsTimeout: true}, e.CodeTimeout, 31},
		{"deadline", context.DeadlineExceeded, e.CodeTimeout, 31},
		{"canceled", context.Canceled, e.CodeTimeout, 31},
		{"EOF", io.ErrUnexpectedEOF, e.CodeUnavailable, 30},
		{"auth", &transport.Error{StatusCode: 403}, e.CodeFetchFailed, 20},
		{"missing", &transport.Error{StatusCode: 404}, e.CodeFetchFailed, 20},
		{"certificate", x509.UnknownAuthorityError{}, e.CodeFetchFailed, 20},
		{"local IO", &os.PathError{Op: "write", Path: "fixture", Err: io.ErrUnexpectedEOF}, e.CodeFetchFailed, 20},
		{"mixed permanent", errors.Join(io.EOF, &transport.Error{StatusCode: 403}), e.CodeFetchFailed, 20},
		{"wrapped mixed", fmt.Errorf("outer: %w", fmt.Errorf("inner: %w", errors.Join(io.EOF, &transport.Error{StatusCode: 403}))), e.CodeFetchFailed, 20},
		{"mixed deadline", errors.Join(context.DeadlineExceeded, &transport.Error{StatusCode: 403}), e.CodeFetchFailed, 20},
		{"coded integrity", e.Wrap(e.CodeVerifyFailed, io.EOF, "digest mismatch"), e.CodeVerifyFailed, 22},
		{"wrapped coded transient", fmt.Errorf("outer: %w", fmt.Errorf("inner: %w", e.New(e.CodeUnavailable, "acquisition"))), e.CodeUnavailable, 30},
		{"local deadline", &os.PathError{Op: "write", Path: "fixture", Err: context.DeadlineExceeded}, e.CodeFetchFailed, 20},
		{"system roots", x509.SystemRootsError{Err: io.EOF}, e.CodeFetchFailed, 20},
		{"network wrapped mixed deadline", &net.OpError{Op: "read", Err: errors.Join(context.DeadlineExceeded, &transport.Error{StatusCode: 403})}, e.CodeFetchFailed, 20},
		{"network wrapped integrity deadline", &net.OpError{Op: "read", Err: e.Wrap(e.CodeVerifyFailed, context.DeadlineExceeded, "integrity failure")}, e.CodeVerifyFailed, 22},
		{"integrity with local cleanup", errors.Join(e.New(e.CodeVerifyFailed, "digest mismatch"), &os.PathError{Op: "unlink", Path: "fixture", Err: io.EOF}), e.CodeVerifyFailed, 22},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pins, err := resolveImageDigestsWith(t.Context(), "example.invalid/image:v1", []string{"amd64"}, func(context.Context, name.Reference) (pinImageSource, error) { return pinImageSource{}, tc.cause })
			assertCatalogContractCode(t, err, tc.code)
			if pins != nil || e.ExitCode(err) != tc.exit {
				t.Fatalf("pins=%v exit=%d", pins, e.ExitCode(err))
			}
			client := &http.Client{Transport: imagePinRoundTripper(func(*http.Request) (*http.Response, error) { return nil, tc.cause })}
			body, err := fetchHelmWithClient(t.Context(), client, "https://fixture.invalid/chart", 100)
			assertCatalogContractCode(t, err, tc.code)
			if len(body) != 0 || e.ExitCode(err) != tc.exit {
				t.Fatalf("body=%q exit=%d", body, e.ExitCode(err))
			}
			tool, toolErr := resolveToolWithClient(t.Context(), ToolSource{Format: "raw", URL: "https://fixture.invalid/tool", Platform: "linux/amd64", ExecutablePath: "tool"}, Pin{Tag: "v1.0.0"}, client)
			assertCatalogContractCode(t, toolErr, tc.code)
			if tool.ArchiveDigest != "" || e.ExitCode(toolErr) != tc.exit {
				t.Fatalf("tool=%+v exit=%d", tool, e.ExitCode(toolErr))
			}
			_, _, body, err = readHelmOCI(t.Context(), HelmChart{Repository: "oci://fixture.invalid/charts", Name: "demo"}, "1.0.0", func(context.Context, name.Reference) (v1.Image, error) { return nil, tc.cause })
			assertCatalogContractCode(t, err, tc.code)
			if len(body) != 0 || e.ExitCode(err) != tc.exit {
				t.Fatalf("body=%q exit=%d", body, e.ExitCode(err))
			}
		})
	}
}

func TestAcquisitionPinTreeSSHTimeout(t *testing.T) {
	for _, tc := range []struct {
		name, diagnostic string
		attempts         int
		code             e.Code
		exit             int
	}{
		{"timeout", "ssh: connect to host fixture.invalid port 22: Connection timed out\nfatal: Could not read from remote repository.", 3, e.CodeTimeout, 31},
		{"OpenSSL read reset", "fatal: unable to access '<url>': OpenSSL SSL_read: Connection reset by peer, errno 104", 3, e.CodeUnavailable, 30},
		{"OpenSSL connect reset", "fatal: unable to access '<url>': OpenSSL SSL_connect: Connection reset by peer in connection to github.com:443", 3, e.CodeUnavailable, 30},
		{"SSH temporary DNS", "ssh: Could not resolve hostname github.com: Temporary failure in name resolution", 3, e.CodeUnavailable, 30},
		{"SSH missing DNS", "ssh: Could not resolve hostname github.com: Name or service not known", 1, e.CodeFetchFailed, 20},
		{"RPC curl 6", "error: RPC failed; curl 6 Could not resolve host: github.com", 3, e.CodeUnavailable, 30},
		{"RPC curl 7", "error: RPC failed; curl 7 Failed to connect to github.com port 443", 3, e.CodeUnavailable, 30},
		{"verify hostname timeout", "ssh: connect to host verify.example.com port 22: Connection timed out\nfatal: Could not read from remote repository.", 3, e.CodeTimeout, 31},
		{"verify hostname temporary DNS", "ssh: Could not resolve hostname verify.example.com: Temporary failure in name resolution", 3, e.CodeUnavailable, 30},
		{"verify hostname auth", "ssh: connect to host verify.example.com port 22: Permission denied\nfatal: early EOF", 1, e.CodeFetchFailed, 20},
		{"verify hostname certificate", "ssh: connect to host verify.example.com port 22: certificate verification failed\nfatal: early EOF", 1, e.CodeFetchFailed, 20},
		{"auth", "git@fixture.invalid: Permission denied (publickey).\nfatal: Could not read from remote repository.", 1, e.CodeFetchFailed, 20},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tools := t.TempDir()
			t.Setenv("NVKR_TEST_GIT_DIAGNOSTIC", tc.diagnostic)
			if err := os.WriteFile(filepath.Join(tools, "git"), []byte("#!/bin/sh\nprintf '%s\\n' \"$NVKR_TEST_GIT_DIAGNOSTIC\" >&2\nexit 128\n"), 0700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", tools+string(os.PathListSeparator)+os.Getenv("PATH"))
			calls, waits := 0, 0
			tree, err := openPinnedTreeWithRetry(t.Context(), func(ctx context.Context) (pinnedTree, error) {
				calls++
				_, err := pinTreeGit(ctx, t.TempDir(), 8192, "fetch", "origin", "commit")
				return nil, err
			}, func(context.Context, time.Duration) error { waits++; return nil })
			if calls != tc.attempts || waits != tc.attempts-1 || e.ExitCode(err) != tc.exit || tree != nil {
				t.Fatalf("attempts=%d waits=%d exit=%d tree=%v error=%v; want attempts=%d exit=%d", calls, waits, e.ExitCode(err), tree, err, tc.attempts, tc.exit)
			}
			assertCatalogContractCode(t, err, tc.code)
		})
	}
}
