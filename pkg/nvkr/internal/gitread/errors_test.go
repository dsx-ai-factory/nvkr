// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package gitread

import (
	"errors"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestFailureCodeSSLConnectionTimeout(t *testing.T) {
	for _, tc := range []struct {
		name, stderr string
		code         e.Code
		exit         int
		transient    bool
	}{
		{"fatal", "fatal: unable to access 'https://fixture.invalid/repo': SSL connection timeout", e.CodeTimeout, 31, true},
		{"error", "error: unable to access 'https://fixture.invalid/repo': SSL connection timeout", e.CodeTimeout, 31, true},
		{"bare", "SSL connection timeout", e.CodeFetchFailed, 20, false},
		{"embedded", "unrelated fatal: unable to access 'https://fixture.invalid/repo': SSL connection timeout", e.CodeFetchFailed, 20, false},
		{"remote", "remote: fatal: unable to access 'https://fixture.invalid/repo': SSL connection timeout", e.CodeFetchFailed, 20, false},
		{"suffix", "fatal: unable to access 'https://fixture.invalid/repo': SSL connection timeout unrelated", e.CodeFetchFailed, 20, false},
		{"certificate precedence", "fatal: unable to access 'https://fixture.invalid/repo': SSL connection timeout\nfatal: certificate verification failed", e.CodeFetchFailed, 20, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code := FailureCode(t.Context(), errors.New("git exited"), tc.stderr)
			exit := e.ExitCode(e.New(code, "git failed"))
			transient := Transient(tc.stderr)
			if code != tc.code || exit != tc.exit || transient != tc.transient {
				t.Fatalf("code=%s exit=%d transient=%t, want code=%s exit=%d transient=%t", code, exit, transient, tc.code, tc.exit, tc.transient)
			}
		})
	}
}

func TestFailureCodePermanentDiagnosticPrecedence(t *testing.T) {
	for _, tc := range []struct {
		name, stderr string
		code         e.Code
		exit         int
	}{
		{"permission mixed", "fatal: permission denied\nfatal: early EOF", e.CodeFetchFailed, 20},
		{"credential mixed", "fatal: credential helper failed\nfatal: early EOF", e.CodeFetchFailed, 20},
		{"authorization mixed", "fatal: authorization failed\nfatal: early EOF", e.CodeFetchFailed, 20},
		{"protocol mixed", "fatal: unsupported protocol\nfatal: early EOF", e.CodeFetchFailed, 20},
		{"ref mixed", "fatal: not our ref\nfatal: early EOF", e.CodeFetchFailed, 20},
		{"curl slow", "error: RPC failed; curl 28 Operation too slow. Less than 1 bytes/sec transferred the last 30 seconds", e.CodeTimeout, 31},
		{"interrupted", "fatal: early EOF", e.CodeUnavailable, 30},
		{"missing repository", "fatal: repository not found\nfatal: early EOF", e.CodeFetchFailed, 20},
		{"missing repository URL", "fatal: repository 'https://fixture.invalid/repo' not found\nfatal: early EOF", e.CodeFetchFailed, 20},
		{"not a repository", "fatal: '/path' does not appear to be a git repository\nfatal: early EOF", e.CodeFetchFailed, 20},
		{"disk full", "fatal: write error: No space left on device\nfatal: early EOF", e.CodeFetchFailed, 20},
		{"quota", "fatal: write error: Disk quota exceeded\nfatal: early EOF", e.CodeFetchFailed, 20},
		{"read only", "fatal: Read-only file system\nerror: RPC failed; curl 28 Operation timed out", e.CodeFetchFailed, 20},
		{"RPC DNS hostname contains verify", "error: RPC failed; curl 6 Could not resolve host: verify.example.com", e.CodeUnavailable, 30},
		{"RPC connect hostname contains credential", "error: RPC failed; curl 7 Failed to connect to credential.example.com port 443: Connection refused", e.CodeUnavailable, 30},
		{"RPC DNS with certificate failure", "error: RPC failed; curl 6 Could not resolve host: verify.example.com; certificate verification failed", e.CodeFetchFailed, 20},
		{"RPC connect with authentication failure", "error: RPC failed; curl 7 Failed to connect to credential.example.com port 443: authentication failed", e.CodeFetchFailed, 20},
		{"HTTP 408", "fatal: HTTP 408", e.CodeUnavailable, 30},
		{"RPC HTTP 408", "error: RPC failed; HTTP 408 curl 22 The requested URL returned error: 408", e.CodeUnavailable, 30},
		{"HTTP 403", "fatal: HTTP 403", e.CodeFetchFailed, 20},
		{"RPC HTTP 404", "error: RPC failed; HTTP 404 curl 22 The requested URL returned error: 404", e.CodeFetchFailed, 20},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code := FailureCode(t.Context(), errors.New("git exited"), tc.stderr)
			if code != tc.code || e.ExitCode(e.New(code, "git failed")) != tc.exit || Transient(tc.stderr) != (tc.exit == 30 || tc.exit == 31) {
				t.Fatalf("code=%s want %s (exit %d)", code, tc.code, tc.exit)
			}
		})
	}
}

func TestFailureCodeMidstreamCuts(t *testing.T) {
	for _, tc := range []struct {
		name, stderr string
		code         e.Code
		exit         int
	}{
		{"reset", "fatal: unable to access 'https://fixture.invalid/repo': Recv failure: Connection reset by peer", e.CodeUnavailable, 30},
		{"GnuTLS", "error: RPC failed; curl 7 GnuTLS recv error (-110): The TLS connection was non-properly terminated.\nfatal: expected 'packfile'", e.CodeUnavailable, 30},
		{"OpenSSL", "error: RPC failed; curl 35 OpenSSL SSL_read: error:0A000126:SSL routines::unexpected eof while reading, errno 0\nfatal: expected 'packfile'", e.CodeUnavailable, 30},
		{"OpenSSL curl 56", "error: RPC failed; curl 56 OpenSSL SSL_read: error:0A000126:SSL routines::unexpected eof while reading, errno 0\nfatal: early EOF", e.CodeUnavailable, 30},
		{"TLS termination", "error: RPC failed; curl 7 The TLS connection was non-properly terminated.", e.CodeFetchFailed, 20},
		{"recv error", "error: RPC failed; curl 7 recv error (-110)", e.CodeFetchFailed, 20},
		{"RPC early EOF", "error: RPC failed; curl 7 early EOF", e.CodeFetchFailed, 20},
		{"RPC packfile", "error: RPC failed; curl 7 expected 'packfile'", e.CodeFetchFailed, 20},
		{"RPC hung up", "error: RPC failed; curl 7 the remote end hung up unexpectedly", e.CodeFetchFailed, 20},
		{"hung up following transport", "error: RPC failed; curl 7 GnuTLS recv error (-110): The TLS connection was non-properly terminated.\nfatal: the remote end hung up unexpectedly", e.CodeUnavailable, 30},
		{"bare packfile", "fatal: expected 'packfile'", e.CodeFetchFailed, 20},
		{"bare hangup", "fatal: the remote end hung up unexpectedly", e.CodeFetchFailed, 20},
		{"bare TLS", "TLS connection was non-properly terminated", e.CodeFetchFailed, 20},
		{"remote impersonation", "remote: error: RPC failed; curl 7 GnuTLS recv error (-110)", e.CodeFetchFailed, 20},
		{"remote progress", "remote: warning: remote error: progress reporter unavailable\nfatal: early EOF", e.CodeUnavailable, 30},
		{"remote fatal without marker", "remote: fatal: denied\nfatal: early EOF", e.CodeFetchFailed, 20},
		{"remote prefixed fatal", "remote: fatal: remote error: denied\nfatal: early EOF", e.CodeFetchFailed, 20},
		{"remote prefixed error", "remote: remote error: denied\nfatal: early EOF", e.CodeFetchFailed, 20},
		{"remote prefixed newline spoof", "remote: fatal: remote error: denied\nerror: RPC failed; curl 7 GnuTLS recv error (-110): The TLS connection was non-properly terminated.", e.CodeFetchFailed, 20},
		{"remote fatal newline spoof", "fatal: remote error: denied\nerror: RPC failed; curl 7 GnuTLS recv error (-110): The TLS connection was non-properly terminated.", e.CodeFetchFailed, 20},
		{"unrelated curl code", "error: RPC failed; curl 67 GnuTLS recv error (-110): The TLS connection was non-properly terminated.", e.CodeFetchFailed, 20},
		{"other GnuTLS error", "error: RPC failed; curl 7 GnuTLS recv error (-54): Error in the pull function.", e.CodeFetchFailed, 20},
		{"injected OpenSSL prose", "error: RPC failed; curl 35 OpenSSL SSL_read: handshake failed but unexpected eof", e.CodeFetchFailed, 20},
		{"embedded RPC", "unrelated error: RPC failed; curl 7 GnuTLS recv error (-110)", e.CodeFetchFailed, 20},
		{"unrelated TLS", "error: RPC failed; curl 7 unrelated TLS connection was non-properly terminated", e.CodeFetchFailed, 20},
		{"recv prefix", "error: RPC failed; curl 7 recv errors_are_not_cuts", e.CodeFetchFailed, 20},
		{"handshake", "error: RPC failed; curl 35 OpenSSL SSL_connect: handshake failure", e.CodeFetchFailed, 20},
		{"malformed URL", "error: RPC failed; curl 3 malformed URL\nfatal: early EOF", e.CodeFetchFailed, 20},
		{"HTTP refusal", "error: RPC failed; HTTP 403 curl 22 The requested URL returned error: 403\nerror: RPC failed; curl 7 GnuTLS recv error (-110): The TLS connection was non-properly terminated.\nfatal: expected 'packfile'", e.CodeFetchFailed, 20},
		{"HTTP2 protocol", "error: RPC failed; curl 92 HTTP/2 stream 1 was not closed cleanly: PROTOCOL_ERROR (err 1)\nerror: RPC failed; curl 7 GnuTLS recv error (-110): The TLS connection was non-properly terminated.\nfatal: expected 'packfile'", e.CodeFetchFailed, 20},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := FailureCode(t.Context(), errors.New("git exited"), tc.stderr)
			if got != tc.code || e.ExitCode(e.New(got, "git failed")) != tc.exit || Transient(tc.stderr) != (tc.exit == 30) {
				t.Fatalf("code=%s want %s (exit %d)", got, tc.code, tc.exit)
			}
		})
	}
}
