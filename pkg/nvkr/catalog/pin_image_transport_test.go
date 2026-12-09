// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package catalog

import (
	"net/http"
	"testing"

	"github.com/google/go-containerregistry/pkg/v1/remote"
)

func TestPinImageReadsUseTheirOwnBoundedConnections(t *testing.T) {
	first, ok := newPinImageHTTPTransport().(*http.Transport)
	if !ok {
		t.Fatalf("pin image transport is %T", newPinImageHTTPTransport())
	}
	second := newPinImageHTTPTransport().(*http.Transport)
	if first == second || first == remote.DefaultTransport || second == remote.DefaultTransport {
		t.Fatal("pin image reads share a connection pool")
	}
	if first.ResponseHeaderTimeout != pinImageResponseHeaderTimeout || pinImageResponseHeaderTimeout <= 0 {
		t.Fatalf("response header timeout %v", first.ResponseHeaderTimeout)
	}
	base := remote.DefaultTransport.(*http.Transport)
	if first.ResponseHeaderTimeout == base.ResponseHeaderTimeout || !first.ForceAttemptHTTP2 || first.Proxy == nil ||
		first.TLSHandshakeTimeout != base.TLSHandshakeTimeout {
		t.Fatal("pin image transport does not keep the registry defaults")
	}
}
