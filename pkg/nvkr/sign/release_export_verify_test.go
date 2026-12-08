// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sign

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dsx-ai-factory/nvkr/internal/readbudget"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/sbom"
)

func releaseExportTestBundle(t *testing.T, payload []byte, identities []string, issuer string) []byte {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	issuerValue, err := asn1.Marshal(issuer)
	if err != nil {
		t.Fatal(err)
	}
	certificate := &x509.Certificate{
		SerialNumber: big.NewInt(1), EmailAddresses: identities,
		NotBefore: time.Unix(1, 0), NotAfter: time.Unix(4_102_444_800, 0),
		KeyUsage:        x509.KeyUsageDigitalSignature,
		ExtraExtensions: []pkix.Extension{{Id: fulcioOIDCIssuer, Value: issuerValue}},
	}
	der, err := x509.CreateCertificate(rand.Reader, certificate, certificate, key.Public(), key)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(map[string]any{
		"mediaType": sbom.BundleMediaType,
		"verificationMaterial": map[string]any{"certificate": map[string]string{
			"rawBytes": base64.StdEncoding.EncodeToString(der),
		}},
		"dsseEnvelope": map[string]any{
			"payloadType": "application/vnd.in-toto+json", "payload": base64.StdEncoding.EncodeToString(payload),
			"signatures": []any{map[string]string{"sig": "Zml4dHVyZQ=="}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func releaseExportTestPayload(t *testing.T, statement ReleaseExportStatement) []byte {
	t.Helper()
	raw, err := canonical.Marshal(statement)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func releaseExportTestStatement(file []byte) ReleaseExportStatement {
	statement := validReleaseExportStatement()
	statement.Subject[0].Digest.SHA256 = ReleaseExportSubjectSHA256(file)
	return statement
}

func releaseExportTestVerifier(t *testing.T, run func(context.Context, []string) error) (*CosignOCISigner, *[][]string) {
	t.Helper()
	var calls [][]string
	runner := EnvRunnerFunc(func(ctx context.Context, _ string, args, _ []string, _, _ io.Writer) error {
		calls = append(calls, slices.Clone(args))
		if args[0] != "verify-blob-attestation" {
			t.Fatalf("unexpected cosign operation: %v", args)
		}
		if _, ok := ctx.Deadline(); !ok {
			t.Fatal("verification has no deadline")
		}
		path := args[2]
		for _, entry := range []struct {
			path string
			perm os.FileMode
		}{{path, 0o600}, {filepath.Dir(path), 0o700}} {
			info, err := os.Stat(entry.path)
			if err != nil || info.Mode().Perm() != entry.perm {
				t.Fatalf("private material permissions: path=%s info=%v error=%v", entry.path, info, err)
			}
		}
		if run != nil {
			return run(ctx, args)
		}
		return nil
	})
	signer, err := NewCosignOCISigner(CosignOCIOptions{Identity: ociTestIdentity, Issuer: ociTestIssuer, Runner: runner})
	if err != nil {
		t.Fatal(err)
	}
	signer.bundleSource = func(context.Context, Subject, Credential) (*ociBundleSource, error) {
		t.Fatal("release export verification accessed a registry")
		return nil, e.New(e.CodeInternal, "unexpected registry access")
	}
	return signer, &calls
}

func assertReleaseExportResult(t *testing.T, got ReleaseExportStatement, err error, code e.Code, want ReleaseExportStatement) {
	t.Helper()
	if code != "" {
		requireSignCode(t, err, code)
		want = ReleaseExportStatement{}
	} else if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("statement = %+v, want %+v", got, want)
	}
}

func TestVerifyReleaseExport(t *testing.T) {
	for _, tc := range []struct {
		name       string
		pattern    string
		identities []string
		issuer     string
		wrongFile  bool
		otherRef   bool
		mutate     func(*ReleaseExportStatement)
		payload    func([]byte) []byte
		run        func(context.Context, []string) error
		code       e.Code
	}{
		{name: "verified"},
		{name: "unanchored identity", pattern: `nvkr-factory\.yml`},
		{name: "wrong identity", identities: []string{"https://untrusted.example/signer"}, code: e.CodeUntrustedSigner},
		{name: "wrong identity before payload", identities: []string{"https://untrusted.example/signer"}, wrongFile: true,
			mutate: func(s *ReleaseExportStatement) { s.Predicate.Attempt = "0" }, code: e.CodeUntrustedSigner},
		{name: "wrong issuer before file and statement", issuer: "https://untrusted.example", wrongFile: true,
			mutate: func(s *ReleaseExportStatement) { s.Predicate.Attempt = "0" }, code: e.CodeUntrustedSigner},
		{name: "ambiguous identity", pattern: ".+", identities: []string{ociObservedIdentity, "second@example.invalid"}, code: e.CodeUntrustedSigner},
		{name: "one matching identity among several", identities: []string{ociObservedIdentity, "second@example.invalid"}},
		{name: "wrong file", wrongFile: true, code: e.CodeVerifyFailed},
		{name: "other reference", otherRef: true, code: e.CodeVerifyFailed},
		{name: "other predicate is authenticated", mutate: func(s *ReleaseExportStatement) { s.PredicateType = sbom.CycloneDXPredicateType }, code: e.CodeVerifyFailed},
		{name: "reordered keys", payload: func(raw []byte) []byte {
			prefix := `{"_type":"https://in-toto.io/Statement/v1",`
			return []byte("{" + strings.TrimSuffix(strings.TrimPrefix(string(raw), prefix), "}") + `,"_type":"https://in-toto.io/Statement/v1"}`)
		}, code: e.CodeVerifyFailed},
		{name: "extra whitespace", payload: func(raw []byte) []byte { return append(raw, '\n') }, code: e.CodeVerifyFailed},
		{name: "unknown field", payload: func(raw []byte) []byte {
			return []byte(strings.Replace(string(raw), `"attempt":"1"`, `"attempt":"1","unknown":true`, 1))
		}, code: e.CodeVerifyFailed},
		{name: "runner rejection", run: func(context.Context, []string) error { return io.ErrUnexpectedEOF }, code: e.CodeSignatureInvalid},
		{name: "runner deadline", run: func(context.Context, []string) error { return context.DeadlineExceeded }, code: e.CodeTimeout},
		{name: "runner cancellation", run: func(context.Context, []string) error { return context.Canceled }, code: e.CodeTimeout},
		{name: "tool failure", run: func(context.Context, []string) error { return e.New(e.CodeUnpinnedInput, "synthetic pin mismatch") }, code: e.CodeUnpinnedInput},
		{name: "trust failure", run: func(context.Context, []string) error {
			return e.New(e.CodeTrustPolicyMissing, "synthetic trust failure")
		}, code: e.CodeTrustPolicyMissing},
		{name: "bundle mutation", run: func(_ context.Context, args []string) error {
			return os.WriteFile(args[2], []byte("{}"), 0o600)
		}, code: e.CodeSignatureInvalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			file := []byte("release: example\n")
			statement := releaseExportTestStatement(file)
			reference := statement.Predicate.Release
			if tc.mutate != nil {
				tc.mutate(&statement)
			}
			payload := releaseExportTestPayload(t, statement)
			if tc.payload != nil {
				payload = tc.payload(payload)
			}
			identities, issuer := tc.identities, tc.issuer
			if identities == nil {
				identities = []string{ociObservedIdentity}
			}
			if issuer == "" {
				issuer = ociTestIssuer
			}
			bundle := releaseExportTestBundle(t, payload, identities, issuer)
			signer, calls := releaseExportTestVerifier(t, tc.run)
			if tc.pattern != "" {
				signer.identity = tc.pattern
			}
			if tc.wrongFile {
				file = append(file, '\n')
			}
			if tc.otherRef {
				reference = "ghcr.io/example/releases@sha256:" + strings.Repeat("e", 64)
			}
			got, err := signer.VerifyReleaseExport(t.Context(), file, bundle, reference)
			assertReleaseExportResult(t, got, err, tc.code, statement)
			if len(*calls) != 1 {
				t.Fatalf("runner calls = %d, want 1", len(*calls))
			}
			args := (*calls)[0]
			want := []string{"verify-blob-attestation", "--bundle", args[2], "--type", statement.PredicateType,
				"--digest", statement.Subject[0].Digest.SHA256, "--digestAlg", "sha256",
				"--certificate-identity-regexp", ".+", "--certificate-oidc-issuer-regexp", ".+"}
			if !slices.Equal(args, want) {
				t.Fatalf("argv = %q, want %q", args, want)
			}
			if _, err := os.Stat(filepath.Dir(args[2])); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("private workspace retained: %v", err)
			}
		})
	}
}

func TestVerifyReleaseExportStatementValidation(t *testing.T) {
	for _, tc := range invalidReleaseExportStatements() {
		t.Run(tc.name, func(t *testing.T) {
			file := []byte("release: example\n")
			statement := releaseExportTestStatement(file)
			reference := statement.Predicate.Release
			tc.mutate(&statement)
			bundle := releaseExportTestBundle(t, releaseExportTestPayload(t, statement), []string{ociObservedIdentity}, ociTestIssuer)
			signer, calls := releaseExportTestVerifier(t, nil)
			code, wantCalls := e.CodeVerifyFailed, 1
			// Only a missing subject or a malformed SHA-256 selector fails before
			// cosign runs; every other shape is judged after the signer.
			if len(statement.Subject) == 0 || !canonical.IsDigest("sha256:"+statement.Subject[0].Digest.SHA256) {
				code, wantCalls = e.CodeSignatureInvalid, 0
			}
			got, err := signer.VerifyReleaseExport(t.Context(), file, bundle, reference)
			assertReleaseExportResult(t, got, err, code, ReleaseExportStatement{})
			if len(*calls) != wantCalls {
				t.Fatalf("runner calls = %d, want %d", len(*calls), wantCalls)
			}
		})
	}
}

func TestVerifyReleaseExportMalformedBundles(t *testing.T) {
	for _, tc := range []struct {
		name    string
		raw     string
		bundle  func(map[string]any)
		payload func(map[string]any)
	}{
		{name: "not JSON", raw: "not JSON"},
		{name: "duplicate bundle key", raw: `{"mediaType":"one","mediaType":"two"}`},
		{name: "wrong media type", bundle: func(b map[string]any) { b["mediaType"] = "wrong" }},
		{name: "no certificate", bundle: func(b map[string]any) { b["verificationMaterial"] = map[string]any{} }},
		{name: "public key", bundle: func(b map[string]any) { b["verificationMaterial"].(map[string]any)["publicKey"] = map[string]any{} }},
		{name: "null public key", bundle: func(b map[string]any) { b["verificationMaterial"].(map[string]any)["publicKey"] = nil }},
		{name: "wrong payload type", bundle: func(b map[string]any) { b["dsseEnvelope"].(map[string]any)["payloadType"] = "text/plain" }},
		{name: "bad base64", bundle: func(b map[string]any) { b["dsseEnvelope"].(map[string]any)["payload"] = "!" }},
		{name: "payload not JSON", bundle: func(b map[string]any) {
			b["dsseEnvelope"].(map[string]any)["payload"] = base64.StdEncoding.EncodeToString([]byte("bad"))
		}},
		{name: "short digest", payload: func(p map[string]any) {
			p["subject"].([]any)[0].(map[string]any)["digest"] = map[string]string{"sha256": "abc"}
		}},
		{name: "missing predicate type", payload: func(p map[string]any) { delete(p, "predicateType") }},
		{name: "overlong predicate type", payload: func(p map[string]any) { p["predicateType"] = strings.Repeat("a", 257) }},
		{name: "predicate control", payload: func(p map[string]any) { p["predicateType"] = "type\x00" }},
		{name: "predicate unicode control", payload: func(p map[string]any) { p["predicateType"] = "type\u0085" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			file := []byte("release: example\n")
			statement := releaseExportTestStatement(file)
			payload := releaseExportTestPayload(t, statement)
			if tc.payload != nil {
				var object map[string]any
				if err := json.Unmarshal(payload, &object); err != nil {
					t.Fatal(err)
				}
				tc.payload(object)
				var err error
				payload, err = json.Marshal(object)
				if err != nil {
					t.Fatal(err)
				}
			}
			bundle := releaseExportTestBundle(t, payload, []string{ociObservedIdentity}, ociTestIssuer)
			if tc.bundle != nil {
				var object map[string]any
				if err := json.Unmarshal(bundle, &object); err != nil {
					t.Fatal(err)
				}
				tc.bundle(object)
				var err error
				bundle, err = json.Marshal(object)
				if err != nil {
					t.Fatal(err)
				}
			}
			if tc.raw != "" {
				bundle = []byte(tc.raw)
			}
			signer, calls := releaseExportTestVerifier(t, nil)
			got, err := signer.VerifyReleaseExport(t.Context(), file, bundle, statement.Predicate.Release)
			assertReleaseExportResult(t, got, err, e.CodeSignatureInvalid, ReleaseExportStatement{})
			if len(*calls) != 0 {
				t.Fatalf("malformed bundle reached runner: %v", *calls)
			}
		})
	}
}

func TestVerifyReleaseExportAdmission(t *testing.T) {
	for _, tc := range []struct {
		name string
		code e.Code
	}{
		{"nil context", e.CodeUsage}, {"canceled context", e.CodeTimeout},
		{"nil signer", e.CodeInternal}, {"uninitialized signer", e.CodeInternal},
		{"keyed signer", e.CodeEngineCapability}, {"invalid reference", e.CodeUnverifiedRef},
		{"file too large", e.CodeVerifyFailed}, {"empty bundle", e.CodeSignatureInvalid},
		{"bundle too large", e.CodeSignatureInvalid}, {"metered without trust", e.CodeEngineCapability},
		{"stock admission", e.CodeUnpinnedInput},
	} {
		t.Run(tc.name, func(t *testing.T) {
			signer, calls := releaseExportTestVerifier(t, nil)
			file, bundle := []byte("example"), []byte("invalid bundle")
			reference := validReleaseExportStatement().Predicate.Release
			ctx := t.Context()
			code := tc.code
			switch tc.name {
			case "nil context":
				ctx = nil
			case "canceled context":
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(ctx)
				cancel()
			case "nil signer":
				signer = nil
			case "uninitialized signer":
				signer = &CosignOCISigner{}
			case "keyed signer":
				signer.keyTrust = testOCIKeyTrust(t)
				reference = "bad reference"
			case "invalid reference":
				reference = "ghcr.io/example/releases:latest"
			case "file too large":
				file = make([]byte, (16<<20)+1)
			case "empty bundle":
				bundle = nil
			case "bundle too large":
				bundle = make([]byte, maxCosignOutputBytes+1)
			case "metered without trust":
				var err error
				ctx, _, err = readbudget.WithLimit(ctx, 1024)
				if err != nil {
					t.Fatal(err)
				}
			case "stock admission":
				signer.runner, signer.binary = ExecRunner{}, "/nonexistent/release-export-cosign"
				reference, file, bundle = "bad reference", nil, nil
				if runtime.GOOS != "linux" {
					code = e.CodeEngineCapability
				}
			}
			got, err := signer.VerifyReleaseExport(ctx, file, bundle, reference)
			assertReleaseExportResult(t, got, err, code, ReleaseExportStatement{})
			if len(*calls) != 0 {
				t.Fatalf("pre-run refusal reached runner: %v", *calls)
			}
		})
	}
}

func TestVerifyReleaseExportBoundedTrust(t *testing.T) {
	for _, tc := range []struct {
		name string
		code e.Code
	}{
		{"snapshot", ""}, {"exhausted budget", e.CodeEngineCapability}, {"canceled after runner", e.CodeTimeout},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, owned, cancel := testBoundedTrustContext(t)
			file := []byte("release: example\n")
			statement := releaseExportTestStatement(file)
			bundle := releaseExportTestBundle(t, releaseExportTestPayload(t, statement), []string{ociObservedIdentity}, ociTestIssuer)
			signer, calls := releaseExportTestVerifier(t, func(_ context.Context, args []string) error {
				i := slices.Index(args, "--trusted-root")
				if i < 0 || !slices.Contains(args, "--new-bundle-format=true") {
					t.Fatalf("missing bounded trust arguments: %v", args)
				}
				raw, err := os.ReadFile(args[i+1])
				if err != nil || string(raw) != string(owned.raw) {
					t.Fatalf("trust snapshot changed: %s, %v", raw, err)
				}
				owned.mu.Lock()
				pending := owned.pending
				owned.mu.Unlock()
				if pending != 2 {
					t.Fatalf("verification lifetime not registered: pending=%d", pending)
				}
				if tc.name == "exhausted budget" {
					transport := readbudget.Transport(ctx, trustTransport(func(*http.Request) (*http.Response, error) {
						return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(strings.Repeat("x", 1025)))}, nil
					}))
					request, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://example.invalid", nil)
					if err != nil {
						t.Fatal(err)
					}
					response, err := transport.RoundTrip(request)
					if err != nil {
						t.Fatal(err)
					}
					_, _ = io.ReadAll(response.Body)
					_ = response.Body.Close()
					return io.ErrUnexpectedEOF
				}
				if tc.name == "canceled after runner" {
					cancel()
				}
				return nil
			})
			got, err := signer.VerifyReleaseExport(ctx, file, bundle, statement.Predicate.Release)
			assertReleaseExportResult(t, got, err, tc.code, statement)
			if len(*calls) != 1 || owned.pending != 0 {
				t.Fatalf("verification lifetime leaked: calls=%d pending=%d", len(*calls), owned.pending)
			}
		})
	}
}

func TestVerifyReleaseExportKeyedOptionsRefused(t *testing.T) {
	key := testOCIKeyTrust(t)
	signer, calls := releaseExportTestVerifier(t, nil)
	keyed, err := NewCosignOCISigner(CosignOCIOptions{
		KeyTrust: key, Identity: "^" + regexp.QuoteMeta(key.Identity) + "$", Issuer: ociTestIssuer, Runner: signer.runner,
	})
	if err != nil {
		t.Fatal(err)
	}
	keyed.bundleSource = signer.bundleSource
	got, err := keyed.VerifyReleaseExport(t.Context(), nil, nil, "invalid reference")
	assertReleaseExportResult(t, got, err, e.CodeEngineCapability, ReleaseExportStatement{})
	if len(*calls) != 0 {
		t.Fatal("keyed verifier reached runner")
	}
}

func TestVerifyReleaseExportSubjectShapeIsJudgedAfterSigner(t *testing.T) {
	for _, tc := range []struct {
		name    string
		payload func(map[string]any)
	}{
		{"two subjects", func(p map[string]any) { p["subject"] = append(p["subject"].([]any), p["subject"].([]any)[0]) }},
		{"extra digest", func(p map[string]any) {
			p["subject"].([]any)[0].(map[string]any)["digest"].(map[string]any)["sha512"] = "abc"
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			file := []byte("release: example\n")
			statement := releaseExportTestStatement(file)
			var object map[string]any
			if err := json.Unmarshal(releaseExportTestPayload(t, statement), &object); err != nil {
				t.Fatal(err)
			}
			tc.payload(object)
			payload, err := json.Marshal(object)
			if err != nil {
				t.Fatal(err)
			}
			reference := statement.Predicate.Release
			// A wrong signer wins over the shape, and the runner does run.
			wrong := releaseExportTestBundle(t, payload, []string{"https://example.com/other"}, ociTestIssuer)
			signer, calls := releaseExportTestVerifier(t, nil)
			_, err = signer.VerifyReleaseExport(t.Context(), file, wrong, reference)
			requireSignCode(t, err, e.CodeUntrustedSigner)
			if len(*calls) != 1 {
				t.Fatalf("runner calls = %d, want 1", len(*calls))
			}
			right := releaseExportTestBundle(t, payload, []string{ociObservedIdentity}, ociTestIssuer)
			signer, _ = releaseExportTestVerifier(t, nil)
			_, err = signer.VerifyReleaseExport(t.Context(), file, right, reference)
			requireSignCode(t, err, e.CodeVerifyFailed)
		})
	}
}
