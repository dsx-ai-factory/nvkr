// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package registryread

import (
	"crypto/x509"
	"net"
	"syscall"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestTransientProxyConnect(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		code e.Code
		want bool
	}{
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
