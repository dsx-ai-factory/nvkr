// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sign

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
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
				"--certificate-identity-regexp", signer.identity, "--certificate-oidc-issuer", signer.issuer}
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
		{name: "mixed legacy and v0.3", bundle: func(b map[string]any) {
			b["base64Signature"] = "c3ludGhldGlj"
			b["cert"] = "c3ludGhldGlj"
			b["rekorBundle"] = map[string]any{}
		}},
		{name: "unknown envelope field", bundle: func(b map[string]any) { b["dsseEnvelope"].(map[string]any)["unknown"] = true }},
		{name: "wrong media type", bundle: func(b map[string]any) { b["mediaType"] = "wrong" }},
		{name: "no certificate", bundle: func(b map[string]any) { b["verificationMaterial"] = map[string]any{} }},
		{name: "public key", bundle: func(b map[string]any) { b["verificationMaterial"].(map[string]any)["publicKey"] = map[string]any{} }},
		{name: "null public key", bundle: func(b map[string]any) { b["verificationMaterial"].(map[string]any)["publicKey"] = nil }},
		{name: "snake public key", bundle: func(b map[string]any) { b["verificationMaterial"].(map[string]any)["public_key"] = nil }},
		{name: "snake verification material", bundle: func(b map[string]any) {
			material := b["verificationMaterial"].(map[string]any)
			material["publicKey"] = nil
			delete(b, "verificationMaterial")
			b["verification_material"] = material
		}},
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
		{"empty identity", e.CodeTrustPolicyMissing}, {"blank identity", e.CodeTrustPolicyMissing},
		{"empty issuer", e.CodeTrustPolicyMissing}, {"blank issuer", e.CodeTrustPolicyMissing},
		{"invalid identity policy", e.CodeTrustPolicyMissing},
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
			case "empty identity":
				signer.identity = ""
			case "blank identity":
				signer.identity = " \t"
			case "empty issuer":
				signer.issuer = ""
			case "blank issuer":
				signer.issuer = " \t"
			case "invalid identity policy":
				signer.identity = "["
			case "invalid reference":
				reference = "ghcr.io/example/releases:latest"
			case "file too large":
				file = make([]byte, (16<<20)+1)
			case "empty bundle":
				bundle = nil
			case "bundle too large":
				bundle = make([]byte, (8<<20)+1)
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

func TestVerifyReleaseExportDeadline(t *testing.T) {
	for _, timeout := range []time.Duration{0, time.Second, 10 * time.Minute} {
		t.Run(timeout.String(), func(t *testing.T) {
			ctx := t.Context()
			if timeout != 0 {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, timeout)
				defer cancel()
			}
			file := []byte("export\n")
			statement := releaseExportTestStatement(file)
			bundle := releaseExportTestBundle(t, releaseExportTestPayload(t, statement), []string{ociObservedIdentity}, ociTestIssuer)
			started := time.Now()
			signer, _ := releaseExportTestVerifier(t, func(child context.Context, _ []string) error {
				deadline, ok := child.Deadline()
				if parent, bounded := ctx.Deadline(); bounded {
					if !ok || !deadline.Equal(parent) {
						t.Fatalf("deadline=%v, want caller deadline %v", deadline, parent)
					}
				} else if !ok || deadline.Before(started.Add(3*time.Minute)) || deadline.After(time.Now().Add(3*time.Minute)) {
					t.Fatalf("deadline=%v, want three-minute default", deadline)
				}
				return nil
			})
			_, err := signer.VerifyReleaseExport(ctx, file, bundle, statement.Predicate.Release)
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestVerifyReleaseExportCosignEnforcesSignerPolicy(t *testing.T) {
	// The v0.3 certificate claims the trusted identity. A legacy verifier could
	// instead authenticate an attacker's signature. Model that verifier's policy
	// decision: accepting .+ would wrongly authenticate this bundle.
	file := []byte("export\n")
	statement := releaseExportTestStatement(file)
	bundle := releaseExportTestBundle(t, releaseExportTestPayload(t, statement), []string{ociObservedIdentity}, ociTestIssuer)
	signer, calls := releaseExportTestVerifier(t, func(_ context.Context, args []string) error {
		identity := slices.Index(args, "--certificate-identity-regexp")
		issuer := slices.Index(args, "--certificate-oidc-issuer")
		if identity < 0 || issuer < 0 || args[identity+1] != ociTestIdentity || args[issuer+1] != ociTestIssuer {
			return nil // insecure policy would accept the other signer
		}
		return errors.New("synthetic cosign rejection: signing identity does not match policy")
	})
	got, err := signer.VerifyReleaseExport(t.Context(), file, bundle, statement.Predicate.Release)
	assertReleaseExportResult(t, got, err, e.CodeSignatureInvalid, ReleaseExportStatement{})
	if len(*calls) != 1 {
		t.Fatalf("runner calls=%d, want 1", len(*calls))
	}
}

func TestVerifyReleaseExportLocalTrustRoot(t *testing.T) {
	for _, tc := range []struct {
		name string
		code e.Code
		runs int
	}{
		{"pinned snapshot", "", 1},
		{"source replacement after snapshot", "", 1},
		{"private root mutation", e.CodeSignatureInvalid, 1},
		{"cosign rejects root", e.CodeSignatureInvalid, 1},
		{"missing pin", e.CodeUnpinnedInput, 0},
		{"missing path", e.CodeUnpinnedInput, 0},
		{"wrong pin", e.CodeUnpinnedInput, 0},
		{"missing file", e.CodeUnpinnedInput, 0},
		{"symlink", e.CodeUnpinnedInput, 0},
		{"empty root", e.CodeUnpinnedInput, 0},
		{"oversized root", e.CodeUnpinnedInput, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := []byte(`{"mediaType":"application/vnd.dev.sigstore.trustedroot+json;version=0.1"}`)
			if tc.name == "empty root" {
				root = nil
			}
			if tc.name == "oversized root" {
				root = make([]byte, maxTrustDocumentBytes+1)
			}
			path := filepath.Join(t.TempDir(), "root.json")
			if err := os.WriteFile(path, root, 0o600); err != nil {
				t.Fatal(err)
			}
			trust := ReleaseExportVerificationTrust{TrustedRootPath: path, TrustedRootDigest: "sha256:" + ReleaseExportSubjectSHA256(root)}
			switch tc.name {
			case "missing pin":
				trust.TrustedRootDigest = ""
			case "missing path":
				trust.TrustedRootPath = ""
			case "wrong pin":
				trust.TrustedRootDigest = "sha256:" + strings.Repeat("0", 64)
			case "missing file":
				trust.TrustedRootPath += ".absent"
			case "symlink":
				trust.TrustedRootPath += ".link"
				if err := os.Symlink(path, trust.TrustedRootPath); err != nil {
					t.Fatal(err)
				}
			}
			file := []byte("export\n")
			statement := releaseExportTestStatement(file)
			bundle := releaseExportTestBundle(t, releaseExportTestPayload(t, statement), []string{ociObservedIdentity}, ociTestIssuer)
			var snapshot string
			signer, calls := releaseExportTestVerifier(t, func(_ context.Context, args []string) error {
				index := slices.Index(args, "--trusted-root")
				if index < 0 || !slices.Contains(args, "--offline") || !slices.Contains(args, "--new-bundle-format=true") {
					t.Fatalf("missing offline trust arguments: %q", args)
				}
				snapshot = args[index+1]
				got, err := os.ReadFile(snapshot)
				if err != nil || snapshot == path || !bytes.Equal(got, root) {
					t.Fatalf("root snapshot=%q bytes=%q error=%v", snapshot, got, err)
				}
				if tc.name == "private root mutation" {
					return os.WriteFile(snapshot, []byte("substituted"), 0o600)
				}
				if tc.name == "source replacement after snapshot" {
					return os.WriteFile(path, []byte("substituted"), 0o600)
				}
				if tc.name == "cosign rejects root" {
					return io.ErrUnexpectedEOF
				}
				return nil
			})
			got, err := signer.VerifyReleaseExport(t.Context(), file, bundle, statement.Predicate.Release, trust)
			assertReleaseExportResult(t, got, err, tc.code, statement)
			if len(*calls) != tc.runs {
				t.Fatalf("runner calls=%d, want %d", len(*calls), tc.runs)
			}
			if snapshot != "" {
				if _, err := os.Stat(snapshot); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("private trust snapshot remains: %v", err)
				}
			}
		})
	}
}

func TestReleaseExportStatementBundleDispatch(t *testing.T) {
	t.Setenv("ACTIONS_ID_TOKEN_REQUEST_URL", "https://oidc.example.invalid/synthetic")
	t.Setenv("ACTIONS_ID_TOKEN_REQUEST_TOKEN", "synthetic")
	for _, kind := range []string{"environment runner", "plain runner", "invalid digest", "missing recheck", "keyed", "nil signer", "canceled"} {
		t.Run(kind, func(t *testing.T) {
			input, workspace := "/private/statement.json", t.TempDir()
			digest := strings.Repeat("a", 64)
			calls, rechecks := 0, 0
			run := func(ctx context.Context, binary string, args []string, _, _ io.Writer) error {
				calls++
				want := []string{"attest-blob", "--yes", "--new-bundle-format", "--bundle", filepath.Join(workspace, "bundle-1.json"), "--statement", input, "--hash", digest, "--oidc-provider", "github-actions", "--fulcio-auth-flow=token", "artifact"}
				if binary != "cosign" || !slices.Equal(args, want) {
					t.Fatalf("cosign argv=%q %q, want %q", binary, args, want)
				}
				if _, ok := ctx.Deadline(); !ok {
					t.Fatal("unbounded statement signing")
				}
				return nil
			}
			signer, _ := releaseExportTestVerifier(t, nil)
			signer.runner = EnvRunnerFunc(func(ctx context.Context, binary string, args, _ []string, stdout, stderr io.Writer) error {
				return run(ctx, binary, args, stdout, stderr)
			})
			unchanged := func(context.Context) error { rechecks++; return nil }
			ctx := t.Context()
			code := e.Code("")
			switch kind {
			case "plain runner":
				signer.runner = RunnerFunc(run)
			case "invalid digest":
				digest, code = "invalid", e.CodeUsage
			case "missing recheck":
				unchanged, code = nil, e.CodeUsage
			case "keyed":
				signer.keyTrust, code = testOCIKeyTrust(t), e.CodeEngineCapability
			case "nil signer":
				signer, code = nil, e.CodeInternal
			case "canceled":
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(ctx)
				cancel()
				code = e.CodeTimeout
			}
			got, err := signer.CreateStatementBundle(ctx, input, digest, workspace, unchanged)
			if code != "" {
				requireSignCode(t, err, code)
				if calls != 0 || rechecks != 0 || got != "" {
					t.Fatalf("refused signing did work: calls=%d rechecks=%d output=%q", calls, rechecks, got)
				}
			} else if err != nil || calls != 1 || rechecks != 1 || got != filepath.Join(workspace, "bundle-1.json") {
				t.Fatalf("calls=%d rechecks=%d output=%q error=%v", calls, rechecks, got, err)
			}
		})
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

func TestReleaseExportStatementRequiresGitHubOIDC(t *testing.T) {
	for _, missing := range []string{"url", "token", "both", "issuer"} {
		t.Run(missing, func(t *testing.T) {
			t.Setenv("ACTIONS_ID_TOKEN_REQUEST_URL", "https://oidc.example.invalid/synthetic")
			t.Setenv("ACTIONS_ID_TOKEN_REQUEST_TOKEN", "synthetic")
			if missing == "url" || missing == "both" {
				t.Setenv("ACTIONS_ID_TOKEN_REQUEST_URL", "")
			}
			if missing == "token" || missing == "both" {
				t.Setenv("ACTIONS_ID_TOKEN_REQUEST_TOKEN", "")
			}
			signer, calls := releaseExportTestVerifier(t, nil)
			if missing == "issuer" {
				signer.issuer = "https://other.example.invalid"
			}
			_, err := signer.CreateStatementBundle(t.Context(), "/must-not-read", strings.Repeat("a", 64), "/must-not-write", func(context.Context) error { t.Fatal("unexpected recheck"); return nil })
			requireSignCode(t, err, e.CodeTrustPolicyMissing)
			if len(*calls) != 0 {
				t.Fatal("missing GitHub OIDC started signing")
			}
		})
	}
}

func TestVerifyReleaseExportProtobufFieldSpellings(t *testing.T) {
	file := []byte("export\n")
	statement := releaseExportTestStatement(file)
	bundle := releaseExportTestBundle(t, releaseExportTestPayload(t, statement), []string{ociObservedIdentity}, ociTestIssuer)
	for _, snake := range []bool{false, true} {
		t.Run(fmt.Sprint(snake), func(t *testing.T) {
			raw := bytes.Clone(bundle)
			if snake {
				for _, pair := range [][2]string{{"mediaType", "media_type"}, {"dsseEnvelope", "dsse_envelope"}, {"verificationMaterial", "verification_material"}, {"rawBytes", "raw_bytes"}} {
					raw = bytes.ReplaceAll(raw, []byte(`"`+pair[0]+`"`), []byte(`"`+pair[1]+`"`))
				}
			}
			signer, calls := releaseExportTestVerifier(t, nil)
			got, err := signer.VerifyReleaseExport(t.Context(), file, raw, statement.Predicate.Release)
			assertReleaseExportResult(t, got, err, "", statement)
			if len(*calls) != 1 {
				t.Fatal("valid protobuf spelling did not reach cosign")
			}
		})
	}
}

func TestReleaseExportFulcioIssuerExtensions(t *testing.T) {
	issuer := ociTestIssuer
	issuerV2 := asn1.ObjectIdentifier{1, 3, 6, 1, 4, 1, 57264, 1, 8}
	der, err := asn1.MarshalWithParams(issuer, "utf8")
	if err != nil {
		t.Fatal(err)
	}
	other, err := asn1.MarshalWithParams("https://other.example.invalid", "utf8")
	if err != nil {
		t.Fatal(err)
	}
	legacy := pkix.Extension{Id: fulcioOIDCIssuer, Value: []byte(issuer)}
	v2 := pkix.Extension{Id: issuerV2, Value: der}
	for _, tc := range []struct {
		name       string
		extensions []pkix.Extension
		code       e.Code
	}{
		{"legacy", []pkix.Extension{legacy}, ""},
		{"v2 only", []pkix.Extension{v2}, ""},
		{"both", []pkix.Extension{legacy, v2}, ""},
		{"both reversed", []pkix.Extension{v2, legacy}, ""},
		{"conflicting", []pkix.Extension{legacy, {Id: issuerV2, Value: other}}, e.CodeSignatureInvalid},
		{"conflicting reversed", []pkix.Extension{{Id: issuerV2, Value: other}, legacy}, e.CodeSignatureInvalid},
		{"printable V2", []pkix.Extension{{Id: issuerV2, Value: append([]byte{0x13}, der[1:]...)}}, e.CodeSignatureInvalid},
		{"empty legacy next to V2", []pkix.Extension{{Id: fulcioOIDCIssuer, Value: nil}, v2}, e.CodeSignatureInvalid},
		{"raw V2", []pkix.Extension{{Id: issuerV2, Value: []byte(issuer)}}, e.CodeSignatureInvalid},
		{"trailing V2", []pkix.Extension{{Id: issuerV2, Value: append(bytes.Clone(der), 0)}}, e.CodeSignatureInvalid},
		{"duplicate", []pkix.Extension{v2, v2}, e.CodeSignatureInvalid},
		{"missing", nil, e.CodeSignatureInvalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := certificateOIDCIssuer(&x509.Certificate{Extensions: tc.extensions})
			if tc.code != "" {
				requireSignCode(t, err, tc.code)
				return
			}
			if err != nil || got != issuer {
				t.Fatalf("issuer=%q error=%v", got, err)
			}
			// Exercise the release-export certificate check with an actual leaf.
			_, key, err := ed25519.GenerateKey(rand.Reader)
			if err != nil {
				t.Fatal(err)
			}
			cert := &x509.Certificate{SerialNumber: big.NewInt(1), EmailAddresses: []string{ociObservedIdentity}, ExtraExtensions: tc.extensions}
			raw, err := x509.CreateCertificate(rand.Reader, cert, cert, key.Public(), key)
			if err != nil {
				t.Fatal(err)
			}
			signer, _ := releaseExportTestVerifier(t, nil)
			if err := signer.checkReleaseExportSigner(base64.StdEncoding.EncodeToString(raw)); err != nil {
				t.Fatal(err)
			}
		})
	}
}
