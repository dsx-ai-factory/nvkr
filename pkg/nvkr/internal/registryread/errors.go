// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package registryread classifies recoverable registry read failures by cause.
package registryread

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"syscall"
	"time"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/google/go-containerregistry/pkg/v1/remote/transport"
)

// NativeAcquisitionTimeout is ADR-22's complete acquisition budget, including retries.
const NativeAcquisitionTimeout = 5 * time.Minute

// Transient admits only recoverable transport causes and registry statuses.
// Context expiry, local I/O, TLS configuration and policy failures are permanent.
func Transient(err error) (e.Code, bool) {
	for {
		var request *url.Error
		if !errors.As(err, &request) {
			break
		}
		err = request.Err // url.Error itself implements net.Error, even for policy failures.
	}
	// net/http's response-header timeout also Is(context.DeadlineExceeded).
	// Only an actual context expiry in the unwrap chain is the owner's deadline;
	// the HTTP timer is a recoverable read timeout while the owner remains live.
	for cause := err; cause != nil; cause = errors.Unwrap(cause) {
		if cause == context.Canceled || cause == context.DeadlineExceeded {
			return "", false
		}
	}
	var local *os.PathError
	var unknownAuthority x509.UnknownAuthorityError
	var invalid x509.CertificateInvalidError
	var hostname x509.HostnameError
	var verification *tls.CertificateVerificationError
	var record tls.RecordHeaderError
	var alert tls.AlertError
	var dns *net.DNSError
	if errors.As(err, &local) || errors.As(err, &unknownAuthority) || errors.As(err, &invalid) ||
		errors.As(err, &hostname) || errors.As(err, &verification) || errors.As(err, &record) || errors.As(err, &alert) ||
		(errors.As(err, &dns) && dns.IsNotFound) {
		return "", false
	}
	var registry *transport.Error
	if errors.As(err, &registry) {
		return e.CodeUnavailable, registry.StatusCode == http.StatusTooManyRequests ||
			(registry.StatusCode >= 500 && registry.StatusCode < 600)
	}
	var network net.Error
	if errors.As(err, &network) && network.Timeout() {
		return e.CodeTimeout, true
	}
	var operation *net.OpError
	if errors.As(err, &operation) && (operation.Op == "dial" || operation.Op == "read" || operation.Op == "proxyconnect") {
		return e.CodeUnavailable, true
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, syscall.ECONNRESET) {
		return e.CodeUnavailable, true
	}
	return "", false
}

// FailureCode preserves permanent local/status failures as fetch errors. Other
// permanent failures are verification failures. GCR's layer verification errors
// are internal or untyped; do not parse their messages to claim authentication.
func FailureCode(err error) e.Code {
	if code, ok := Transient(err); ok {
		return code
	}
	var local *os.PathError
	var registry *transport.Error
	if errors.As(err, &local) || errors.As(err, &registry) {
		return e.CodeFetchFailed
	}
	return e.CodeVerifyFailed
}
