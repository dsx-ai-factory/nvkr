// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package gitread classifies Git's own acquisition diagnostics, never producer output.
package gitread

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"strings"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

var sourceFetchQuotedURL = regexp.MustCompile(`(?i)'[a-z][a-z0-9+.-]*://[^'\n]*'`)
var sourceFetchSSHHost = regexp.MustCompile(`(?im)^(ssh:[ \t]*(?:connect to host|could not resolve hostname)[ \t]+)[^ \t\r\n]+`)
var sourceFetchRPCHost = regexp.MustCompile(`(?im)^((?:fatal|error):[ \t]*rpc failed;[ \t]*(?:http[ \t]+[0-9]{3}[ \t]+)?curl (?:6[ \t]+could not resolve host:|7[ \t]+failed to connect to)[ \t]+)[^ \t\r\n;]+`)
var sourceFetchRPCDial = regexp.MustCompile(`(?i)^[ \t]+(?:could not resolve host:|failed to connect\b)`)
var sourceFetchHTTPStatus = regexp.MustCompile(`(?im)(?:\bthe requested url returned error:[ \t]*|\bhttp(?:/[0-9]+(?:\.[0-9]+)?)?[ \t]+)([0-9]{3})\b`)
var sourceFetchRPCCurl = regexp.MustCompile(`(?im)^(?:fatal|error):[ \t]*rpc failed;[ \t]*(?:http[ \t]+[0-9]{3}[ \t]+)?curl ([0-9]+)\b([^\r\n]*)`)

var sourceFetchGnuTLSCut = regexp.MustCompile(`(?i)^[ \t]+gnutls recv error \(-110\): the tls connection was non-properly terminated\.[ \t]*$`)
var sourceFetchOpenSSLCut = regexp.MustCompile(`(?i)^[ \t]+openssl ssl_read: error:[0-9a-f]+:ssl routines::unexpected eof while reading, errno 0[ \t]*$`)
var sourceFetchSSLTimeout = regexp.MustCompile(`(?im)^(?:fatal|error):[ \t]*unable to access (?:'[^'\n]*'|url):[ \t]*ssl connection timeout[ \t]*\r?$`)
var sourceFetchTransport = regexp.MustCompile(`(?im)` +
	`^(?:(?:fatal|error):[ \t]*)?(?:could not resolve host\b|connection (?:reset|timed out)\b)|` +
	`^ssh:[ \t]*could not resolve hostname [^ \t\r\n]+:[ \t]*temporary failure in name resolution\b|` +
	`^ssh:[ \t]*connect to host [^\r\n]* port [0-9]+:[ \t]*connection timed out\b|` +
	`^(?:fatal|error):[ \t]*early eof\b|` +
	`^(?:fatal|error|fetch-pack|send-pack):[ \t]*unexpected disconnect\b|` +
	`^(?:fatal|error):[ \t]*unable to access (?:'[^'\n]*'|url):[ \t]*(?:operation timed out\b|empty reply from server\b|send failure\b|failed to connect\b|could not resolve host\b|connection (?:reset|timed out)\b|recv failure:[ \t]*connection reset by peer\b|openssl ssl_(?:read|connect):[ \t]*connection reset by peer\b)`)
var sourceFetchHTTP2Reset = regexp.MustCompile(`(?i)\bhttp/2[ \t]+stream[ \t]+[0-9]+[ \t]+was not closed cleanly:[ \t]*(?:internal_error|cancel|refused_stream|enhance_your_calm)\b`)
var sourceFetchRemoteFatal = regexp.MustCompile(`(?im)^[ \t]*(?:(?:(?:fatal|error):[ \t]*)?remote error:|remote:[ \t]*(?:(?:fatal|error):|remote error:))`)

// Transient recognizes only specific transport failures. Permanent
// responses take precedence even if another line mentions a transient failure.
func Transient(stderr string) bool { return diagnosticCode(stderr) != e.CodeFetchFailed }

func diagnosticCode(stderr string) e.Code {
	// A local remote-error diagnostic or a remote-prefixed fatal/error line
	// vetoes the whole stream: its payload can spoof local lines with newlines.
	// Remote progress (including warning prose containing "remote error:") is
	// discarded below and cannot veto an independent local transport diagnostic.
	if sourceFetchRemoteFatal.MatchString(stderr) {
		return e.CodeFetchFailed
	}
	lines := strings.Split(strings.ToLower(stderr), "\n")
	lines = slices.DeleteFunc(lines, func(line string) bool {
		return strings.HasPrefix(strings.TrimSpace(line), "remote:")
	})
	s := sourceFetchQuotedURL.ReplaceAllString(strings.Join(lines, "\n"), "url")
	// Endpoint names are opaque, just like quoted URLs; only diagnostic text
	// may establish a permanent failure. Keep following clauses and other lines.
	diagnostics := sourceFetchSSHHost.ReplaceAllString(s, "${1}host")
	diagnostics = sourceFetchRPCHost.ReplaceAllString(diagnostics, "${1}host")
	for _, phrase := range []string{"not our ref", "couldn't find remote ref", "repository not found", "repository url not found", "does not appear to be a git repository", "no space left on device", "disk quota exceeded", "read-only file system", "unsupported protocol", "authentication failed", "permission denied", "credential", "authorization failed", "certificate", "verify", "verification"} {
		if strings.Contains(diagnostics, phrase) {
			return e.CodeFetchFailed
		}
	}
	transientCurl, timeout := false, sourceFetchSSLTimeout.MatchString(s)
	for _, match := range sourceFetchRPCCurl.FindAllStringSubmatch(s, -1) {
		switch match[1] {
		case "22":
			statuses := sourceFetchHTTPStatus.FindAllStringSubmatch(match[0], -1)
			if len(statuses) == 0 {
				return e.CodeFetchFailed
			}
			for _, status := range statuses {
				if status[1] != "408" && status[1] != "429" && status[1][0] != '5' {
					return e.CodeFetchFailed
				}
			}
			transientCurl = true
		case "92":
			if !sourceFetchHTTP2Reset.MatchString(match[0]) {
				return e.CodeFetchFailed
			}
			transientCurl = true
		case "28":
			transientCurl, timeout = true, true
		case "18", "52", "55", "56":
			transientCurl = true
		case "6", "7":
			if !sourceFetchRPCDial.MatchString(match[2]) && (match[1] != "7" || !sourceFetchGnuTLSCut.MatchString(match[2])) {
				return e.CodeFetchFailed
			}
			transientCurl = true
		case "35":
			if !sourceFetchOpenSSLCut.MatchString(match[2]) {
				return e.CodeFetchFailed
			}
			transientCurl = true
		default:
			return e.CodeFetchFailed
		}
	}
	transientStatus := false
	for _, match := range sourceFetchHTTPStatus.FindAllStringSubmatch(s, -1) {
		status := match[1]
		if status[0] == '4' && status != "408" && status != "429" {
			return e.CodeFetchFailed
		}
		if status == "408" || status == "429" || status[0] == '5' {
			transientStatus = true
		}
	}
	if timeout || transientStatus || transientCurl || sourceFetchTransport.MatchString(s) {
		if timeout || strings.Contains(s, "timed out") {
			return e.CodeTimeout
		}
		return e.CodeUnavailable
	}
	return e.CodeFetchFailed
}

// FailureCode classifies a failed Git network operation. Callers must use the
// permanent fetch code for admission, local storage, cleanup and integrity work.
func FailureCode(ctx context.Context, err error, stderr string) e.Code {
	if ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return e.CodeTimeout
	}
	return diagnosticCode(stderr)
}
