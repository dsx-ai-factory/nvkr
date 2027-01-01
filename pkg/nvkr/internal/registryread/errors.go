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
	var coded *e.Error
	if errors.As(err, &coded) && coded.Code != e.CodeUnavailable && coded.Code != e.CodeTimeout {
		return "", false
	}
	var local *os.PathError
	var unknownAuthority x509.UnknownAuthorityError
	var systemRoots x509.SystemRootsError
	var invalid x509.CertificateInvalidError
	var hostname x509.HostnameError
	var verification *tls.CertificateVerificationError
	var record tls.RecordHeaderError
	var alert tls.AlertError
	var dns *net.DNSError
	if errors.As(err, &local) || errors.As(err, &unknownAuthority) || errors.As(err, &systemRoots) || errors.As(err, &invalid) ||
		errors.As(err, &hostname) || errors.As(err, &verification) || errors.As(err, &record) || errors.As(err, &alert) ||
		(errors.As(err, &dns) && dns.IsNotFound) {
		return "", false
	}
	var joined interface{ Unwrap() []error }
	if errors.As(err, &joined) {
		code := e.CodeUnavailable
		for _, cause := range joined.Unwrap() {
			next, ok := Transient(cause)
			if !ok {
				return "", false
			}
			if next == e.CodeTimeout {
				code = next
			}
		}
		return code, len(joined.Unwrap()) > 0
	}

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

	var registry *transport.Error
	if errors.As(err, &registry) {
		return e.CodeUnavailable, registry.StatusCode == http.StatusRequestTimeout || registry.StatusCode == http.StatusTooManyRequests ||
			(registry.StatusCode >= 500 && registry.StatusCode < 600)
	}
	var network net.Error
	if errors.As(err, &network) && network.Timeout() {
		return e.CodeTimeout, true
	}
	if errors.As(err, &dns) && dns.IsTemporary {
		return e.CodeUnavailable, true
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

// AcquisitionCode adds acquisition-phase deadline and permanent-fetch semantics
// to the shared transport classifier. The owning context has cancellation precedence.
// Already coded failures remain authoritative; local/integrity failures are never
// made retryable just because their underlying cause resembles a transport error.
func AcquisitionCode(ctx context.Context, err error) e.Code {
	if ctx.Err() != nil {
		return e.CodeTimeout
	}
	return acquisitionCode(err)
}

func acquisitionCode(err error) e.Code {
	if coded, ok := err.(*e.Error); ok {
		return coded.Code
	}
	// Inspect typed permanent boundaries before walking wrappers. In particular,
	// a system-root loading failure must not become a retryable underlying EOF.
	switch err.(type) {
	case *os.PathError, x509.SystemRootsError, *tls.CertificateVerificationError:
		return e.CodeFetchFailed
	}
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		code := e.CodeUnavailable
		for _, cause := range joined.Unwrap() {
			next := acquisitionCode(cause)
			if next != e.CodeUnavailable && next != e.CodeTimeout {
				if code == e.CodeUnavailable || code == e.CodeTimeout || code == e.CodeFetchFailed {
					code = next
				}
			} else if next == e.CodeTimeout && code == e.CodeUnavailable {
				code = next
			}
		}
		if len(joined.Unwrap()) == 0 {
			return e.CodeFetchFailed
		}
		return code
	}
	// Ask the shared classifier before unwrapping so net.Error semantics survive.
	// It rejects permanent and mixed causes; walk those one boundary at a time
	// to preserve their codes instead of finding a nested deadline first.
	if code, ok := Transient(err); ok {
		return code
	}
	if wrapped, ok := err.(interface{ Unwrap() error }); ok {
		return acquisitionCode(wrapped.Unwrap())
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return e.CodeTimeout
	}
	return e.CodeFetchFailed
}
