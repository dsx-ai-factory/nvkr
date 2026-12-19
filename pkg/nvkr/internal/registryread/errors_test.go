// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package registryread

import (
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"syscall"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/google/go-containerregistry/pkg/v1/remote/transport"
)

func TestTransientProxyConnect(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		code e.Code
		want bool
	}{
		{"missing DNS dial", &net.OpError{Op: "dial", Err: &net.DNSError{IsNotFound: true}}, "", false},
		{"joined unknown", fmt.Errorf("outer: %w", errors.Join(io.EOF, errors.New("local failure"))), "", false},
		{"408", &transport.Error{StatusCode: http.StatusRequestTimeout}, e.CodeUnavailable, true},
		{"refused dial", &net.OpError{Op: "proxyconnect", Err: &net.OpError{Op: "dial", Err: syscall.ECONNREFUSED}}, e.CodeUnavailable, true},
		{"certificate failure", &net.OpError{Op: "proxyconnect", Err: x509.UnknownAuthorityError{}}, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, got := Transient(tc.err)
			if code != tc.code || got != tc.want {
				t.Fatalf("Transient(%v) = (%q, %t), want (%q, %t)", tc.err, code, got, tc.code, tc.want)
			}
		})
	}
}
