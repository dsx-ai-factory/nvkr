// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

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
	"io"
	"math/big"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/sbom"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/sign"
)

const (
	exportTestIdentity = "export@example.invalid"
	exportTestIssuer   = "https://issuer.example.invalid"
)

func exportTestStatement(file []byte) sign.ReleaseExportStatement {
	return sign.ReleaseExportStatement{
		Type:          "https://in-toto.io/Statement/v1",
		Subject:       []sign.ReleaseExportSubject{{Name: "install.yaml", Digest: sign.ReleaseExportSHA256{SHA256: sign.ReleaseExportSubjectSHA256(file)}}},
		PredicateType: sign.ReleaseExportPredicateType,
		Predicate: sign.ReleaseExportPredicate{
			Release: "ghcr.io/example/releases@sha256:" + strings.Repeat("b", 64),
			Run:     "https://github.com/example/repo/actions/runs/123", Attempt: "1",
			Spec: "sha256:" + strings.Repeat("c", 64), Schema: "sha256:" + strings.Repeat("d", 64),
		},
	}
}

// The certificate carries synthetic signer claims only. The injected cosign
// runner establishes contract behavior, not real Sigstore verification evidence.
func exportTestBundle(t *testing.T, payload []byte, identity, issuer string) []byte {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	issuerValue, err := asn1.Marshal(issuer)
	if err != nil {
		t.Fatal(err)
	}
	cert := &x509.Certificate{
		SerialNumber: big.NewInt(1), EmailAddresses: []string{identity},
		NotBefore: time.Unix(1, 0), NotAfter: time.Unix(4_102_444_800, 0), KeyUsage: x509.KeyUsageDigitalSignature,
		ExtraExtensions: []pkix.Extension{{Id: asn1.ObjectIdentifier{1, 3, 6, 1, 4, 1, 57264, 1, 1}, Value: issuerValue}},
	}
	der, err := x509.CreateCertificate(rand.Reader, cert, cert, key.Public(), key)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(map[string]any{
		"mediaType":            sbom.BundleMediaType,
		"verificationMaterial": map[string]any{"certificate": map[string]string{"rawBytes": base64.StdEncoding.EncodeToString(der)}},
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

func exportTestCanonical(t *testing.T, statement sign.ReleaseExportStatement) []byte {
	t.Helper()
	raw, _, err := statement.Canonical()
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func exportTestWrite(t *testing.T, path string, raw []byte) {
	t.Helper()
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestLifecycleReleaseExportVerification(t *testing.T) {
	for _, tc := range []struct {
		name  string
		code  e.Code
		calls int
	}{
		{"good", "", 1},
		{"empty local file", "", 1},
		{"offline trust", "", 1},
		{"wrong root pin", e.CodeUnpinnedInput, 0},
		{"wrong signer", e.CodeUntrustedSigner, 1},
		{"wrong issuer", e.CodeUntrustedSigner, 1},
		{"wrong file", e.CodeVerifyFailed, 1},
		{"wrong reference", e.CodeVerifyFailed, 1},
		{"malformed bundle", e.CodeSignatureInvalid, 0},
		{"cosign rejection", e.CodeSignatureInvalid, 1},
		{"empty identity", e.CodeTrustPolicyMissing, 0},
		{"empty issuer", e.CodeTrustPolicyMissing, 0},
		{"invalid identity regexp", e.CodeTrustPolicyMissing, 0},
		{"negative timeout", e.CodeUsage, 0},
		{"canceled context", e.CodeTimeout, 0},
		{"timeout", e.CodeTimeout, 1},
	} {
		for _, files := range []bool{false, true} {
			t.Run(fmtExportTestName(tc.name, files), func(t *testing.T) {
				file := []byte("release: example\n")
				if tc.name == "empty local file" {
					file = []byte{}
				}
				statement := exportTestStatement(file)
				reference, identity, issuer := statement.Predicate.Release, exportTestIdentity, exportTestIssuer
				options := ReleaseExportVerificationOptions{}
				ctx := t.Context()
				var cancel context.CancelFunc
				switch tc.name {
				case "offline trust", "wrong root pin":
					root := []byte(`{"mediaType":"application/vnd.dev.sigstore.trustedroot+json;version=0.1"}`)
					path := filepath.Join(t.TempDir(), "trusted-root.json")
					exportTestWrite(t, path, root)
					options.Trust = sign.ReleaseExportVerificationTrust{TrustedRootPath: path, TrustedRootDigest: "sha256:" + sign.ReleaseExportSubjectSHA256(root)}
					if tc.name == "wrong root pin" {
						options.Trust.TrustedRootDigest = "sha256:" + strings.Repeat("0", 64)
					}
				case "wrong signer":
					identity = "other@example.invalid"
				case "wrong issuer":
					issuer = "https://other.example.invalid"
				case "wrong file":
					file = append(file, '\n')
				case "wrong reference":
					reference = "ghcr.io/example/releases@sha256:" + strings.Repeat("e", 64)
				case "empty identity":
					identity = ""
				case "empty issuer":
					issuer = ""
				case "invalid identity regexp":
					identity = "["
				case "negative timeout":
					options.Timeout = -time.Second
				case "timeout":
					options.Timeout = time.Second
				case "canceled context":
					ctx, cancel = context.WithCancel(ctx)
					cancel()
				}
				bundle := exportTestBundle(t, exportTestCanonical(t, statement), exportTestIdentity, exportTestIssuer)
				if tc.name == "malformed bundle" {
					bundle = []byte("invalid")
				}
				calls := 0
				runner := sign.EnvRunnerFunc(func(ctx context.Context, _ string, args, _ []string, _, _ io.Writer) error {
					calls++
					if args[0] != "verify-blob-attestation" {
						t.Fatalf("unexpected command: %v", args)
					}
					if tc.name == "offline trust" {
						index := slices.Index(args, "--trusted-root")
						if index < 0 || !slices.Contains(args, "--offline") || args[index+1] == options.Trust.TrustedRootPath {
							t.Fatalf("local trust was not snapshotted for cosign: %q", args)
						}
					}
					deadline, ok := ctx.Deadline()
					limit := options.Timeout
					if limit == 0 {
						limit = time.Hour
					}
					if !ok || time.Until(deadline) > limit {
						t.Fatalf("missing bounded deadline: %v", deadline)
					}
					if tc.name == "cosign rejection" {
						return io.ErrUnexpectedEOF
					}
					if tc.name == "timeout" {
						<-ctx.Done()
						return ctx.Err()
					}
					return nil
				})
				var predicate sign.ReleaseExportPredicate
				var err error
				if files {
					root := t.TempDir()
					filePath, bundlePath := filepath.Join(root, "install.yaml"), filepath.Join(root, "bundle.json")
					exportTestWrite(t, filePath, file)
					exportTestWrite(t, bundlePath, bundle)
					var got ReleaseExportVerification
					got, err = verifyReleaseExportFilesWith(ctx, runner, reference, identity, issuer, filePath, bundlePath, options)
					predicate = got.Predicate
					if tc.code == "" {
						if !bytes.Equal(got.File, file) {
							t.Fatal("verified file changed")
						}
					} else if !reflect.DeepEqual(got, ReleaseExportVerification{}) {
						t.Fatalf("failure exposed result: %+v", got)
					}
				} else {
					predicate, err = verifyReleaseExportWith(ctx, runner, reference, identity, issuer, file, bundle, options)
				}
				if tc.code != "" {
					requireLifecycleCode(t, err, tc.code)
					if predicate != (sign.ReleaseExportPredicate{}) {
						t.Fatalf("failure exposed predicate: %+v", predicate)
					}
				} else if err != nil || predicate != statement.Predicate {
					t.Fatalf("predicate=%+v err=%v", predicate, err)
				}
				if calls != tc.calls {
					t.Fatalf("calls=%d want=%d", calls, tc.calls)
				}
			})
		}
	}
}

func fmtExportTestName(name string, files bool) string {
	if files {
		return name + "/files"
	}
	return name + "/bytes"
}

func TestLifecycleReleaseExportFileReadFailures(t *testing.T) {
	for _, tc := range []struct {
		name   string
		bundle bool
		code   e.Code
	}{
		{"missing file", false, e.CodeUsage}, {"missing bundle", true, e.CodeUsage},
		{"oversized file", false, e.CodeVerifyFailed}, {"oversized bundle", true, e.CodeSignatureInvalid},
		{"directory file", false, e.CodeUsage}, {"directory bundle", true, e.CodeUsage},
		{"symlink file", false, e.CodeUsage}, {"symlink bundle", true, e.CodeUsage},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			file := []byte("release: example\n")
			statement := exportTestStatement(file)
			filePath, bundlePath := filepath.Join(root, "install.yaml"), filepath.Join(root, "bundle.json")
			path := filePath
			if tc.bundle {
				path = bundlePath
				exportTestWrite(t, filePath, file)
			}
			switch {
			case strings.HasPrefix(tc.name, "oversized"):
				limit := maxReleaseExportFileBytes
				if tc.bundle {
					limit = maxReleaseExportBundleBytes
				}
				f, err := os.Create(path)
				if err != nil {
					t.Fatal(err)
				}
				if err := f.Truncate(int64(limit + 1)); err != nil {
					t.Fatal(err)
				}
				if err := f.Close(); err != nil {
					t.Fatal(err)
				}
			case strings.HasPrefix(tc.name, "directory"):
				if err := os.Mkdir(path, 0o700); err != nil {
					t.Fatal(err)
				}
			case strings.HasPrefix(tc.name, "symlink"):
				if err := os.Symlink(root, path); err != nil {
					t.Fatal(err)
				}
			}
			calls := 0
			runner := sign.RunnerFunc(func(context.Context, string, []string, io.Writer, io.Writer) error { calls++; return nil })
			got, err := verifyReleaseExportFilesWith(t.Context(), runner, statement.Predicate.Release, exportTestIdentity, exportTestIssuer, filePath, bundlePath, ReleaseExportVerificationOptions{})
			requireLifecycleCode(t, err, tc.code)
			if !strings.Contains(err.Error(), path) {
				t.Fatalf("error omitted path: %v", err)
			}
			if !reflect.DeepEqual(got, ReleaseExportVerification{}) || calls != 0 {
				t.Fatalf("result=%+v calls=%d", got, calls)
			}
		})
	}
}

func TestLifecycleReleaseExportStockAdmissionBeforeReads(t *testing.T) {
	code := e.CodeUnpinnedInput
	if runtime.GOOS != "linux" {
		code = e.CodeEngineCapability
	}
	for _, files := range []bool{false, true} {
		t.Run(fmtExportTestName("admission", files), func(t *testing.T) {
			var err error
			if files {
				got, failure := VerifyReleaseExportFiles(t.Context(), "bad reference", exportTestIdentity, exportTestIssuer, "/nonexistent/export-file", "/nonexistent/export-bundle", ReleaseExportVerificationOptions{})
				err = failure
				if !reflect.DeepEqual(got, ReleaseExportVerification{}) {
					t.Fatal("admission failure exposed result")
				}
			} else {
				got, failure := VerifyReleaseExport(t.Context(), "bad reference", exportTestIdentity, exportTestIssuer, nil, nil, ReleaseExportVerificationOptions{})
				err = failure
				if got != (sign.ReleaseExportPredicate{}) {
					t.Fatal("admission failure exposed predicate")
				}
			}
			requireLifecycleCode(t, err, code)
		})
	}
}
