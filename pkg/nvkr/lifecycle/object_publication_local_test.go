// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"encoding/pem"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	nvkrerr "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestLocalObjectAccessRequiresTemporaryIdentityAndCA(t *testing.T) {
	server := httptest.NewTLSServer(nil)
	server.Close()
	directory := t.TempDir()
	ca := filepath.Join(directory, "ca.pem")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	oversized := filepath.Join(directory, "oversized.pem")
	if err := os.WriteFile(oversized, append(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}), make([]byte, maxLocalS3CABytes)...), 0o600); err != nil {
		t.Fatal(err)
	}
	notCA := filepath.Join(directory, "not-ca.pem")
	if err := os.WriteFile(notCA, []byte("synthetic"), 0o600); err != nil {
		t.Fatal(err)
	}
	complete := map[string]string{LocalS3AccessKeyIDVariable: "SYNTHETICACCESS", LocalS3SecretAccessKeyVariable: "synthetic-secret",
		LocalS3SessionTokenVariable: "synthetic-token", LocalS3ExpirationVariable: time.Now().Add(time.Hour).UTC().Format(time.RFC3339), LocalS3CAFileVariable: ca}
	for _, tc := range []struct {
		name, key, value string
		code             nvkrerr.Code
	}{
		{"complete", "", "", ""},
		{"no access key", LocalS3AccessKeyIDVariable, "", nvkrerr.CodeTrustPolicyMissing},
		{"no secret", LocalS3SecretAccessKeyVariable, "", nvkrerr.CodeTrustPolicyMissing},
		{"static identity", LocalS3SessionTokenVariable, "", nvkrerr.CodeTrustPolicyMissing},
		{"no expiration", LocalS3ExpirationVariable, "", nvkrerr.CodeTrustPolicyMissing},
		{"unparsed expiration", LocalS3ExpirationVariable, "tomorrow", nvkrerr.CodeTrustPolicyMissing},
		{"expired identity", LocalS3ExpirationVariable, time.Now().Add(-time.Minute).UTC().Format(time.RFC3339), nvkrerr.CodeTrustPolicyMissing},
		{"oversized CA", LocalS3CAFileVariable, oversized, nvkrerr.CodeTrustPolicyMissing},
		{"no CA", LocalS3CAFileVariable, "", nvkrerr.CodeTrustPolicyMissing},
		{"relative CA", LocalS3CAFileVariable, "ca.pem", nvkrerr.CodeTrustPolicyMissing},
		{"missing CA", LocalS3CAFileVariable, filepath.Join(directory, "absent.pem"), nvkrerr.CodeTrustPolicyMissing},
		{"not a certificate", LocalS3CAFileVariable, notCA, nvkrerr.CodeTrustPolicyMissing},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lookup := func(key string) string {
				if key == tc.key {
					return tc.value
				}
				return complete[key]
			}
			access, err := admitLocalObjectAccess(lookup)
			if tc.code != "" {
				assertCode(t, err, tc.code)
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if access.roots == nil || !access.credentials.CanExpire || access.credentials.SessionToken != "synthetic-token" {
				t.Fatalf("admitted incomplete access: %+v", access.credentials)
			}
		})
	}
}

func TestLocalBootPhaseServesOnlyAnonymousReaders(t *testing.T) {
	for _, tc := range []struct {
		name    string
		serving *definition.BootServing
		code    nvkrerr.Code
	}{
		{"anonymous", &definition.BootServing{ReaderMode: "anonymous"}, ""},
		{"bearer", &definition.BootServing{ReaderMode: "bearer", CredentialRef: "github:BOOT_READER"}, nvkrerr.CodeEngineCapability},
		{"no serving", nil, nvkrerr.CodeEngineCapability},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := admitLocalBootServing(definition.ObjectStoreDestination{Serving: tc.serving})
			if tc.code == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			assertCode(t, err, tc.code)
		})
	}
}
