// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sign

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/trust"
)

// Real detached Cosign producer/consumer interoperability (issue #236).
//
// The material under testdata/detached-cosign-interop was minted by a hosted
// keyless run and is committed unmodified; provenance.json records where it came
// from. It is the legacy detached protocol NVKR selects explicitly: a raw DER
// signature, a PEM Fulcio certificate and a legacy bundle.
//
// Coverage levels, deliberately separate:
//
//   - Default suite: fixture integrity and offline NVKR-owned checks only. These
//     are compiled and run everywhere and touch no public service.
//   - NVKR_TEST_COSIGN_BINARY=<pinned cosign>: runs that binary against the exact
//     production argument sets with every network request forced to fail, so no
//     public service is contacted and nothing is signed.
//   - NVKR_TEST_COSIGN_BINARY plus NVKR_TEST_COSIGN_NETWORK=1: additionally runs
//     online verification through CosignVerifier. Cosign reads the Sigstore TUF
//     root, so this needs network access to Sigstore. It never signs and never
//     writes to Rekor or Fulcio. On Linux the stock descriptor-exec path is used;
//     elsewhere the diagnostic injected-runner path executes the same binary.
//
// A passing default run is compiled coverage only. It is not evidence that the
// pinned Cosign still interoperates; only the opt-in runs are.
const (
	interopEnvBinary  = "NVKR_TEST_COSIGN_BINARY"
	interopEnvNetwork = "NVKR_TEST_COSIGN_NETWORK"
	interopFixtureDir = "../../../testdata/detached-cosign-interop"
)

type interopProvenance struct {
	Signer struct {
		CertificateIdentity string `json:"certificateIdentity"`
		OIDCIssuer          string `json:"oidcIssuer"`
	} `json:"signer"`
	Files map[string]string `json:"files"`
}

type interopFixture struct {
	provenance interopProvenance
	files      map[string][]byte
}

func loadInteropFixture(t *testing.T) interopFixture {
	t.Helper()
	fixture := interopFixture{files: map[string][]byte{}}
	raw, err := os.ReadFile(filepath.Join(interopFixtureDir, "provenance.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &fixture.provenance); err != nil {
		t.Fatal(err)
	}
	for name := range fixture.provenance.Files {
		fixture.files[name], err = os.ReadFile(filepath.Join(interopFixtureDir, name))
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"worker.json", "worker.sig", "worker.pem", "worker.bundle.json"} {
		if len(fixture.files[name]) == 0 {
			t.Fatalf("provenance.json does not list %s", name)
		}
	}
	return fixture
}

func (f interopFixture) clone() map[string][]byte {
	out := make(map[string][]byte, len(f.files))
	for name, raw := range f.files {
		out[name] = append([]byte(nil), raw...)
	}
	return out
}

func interopSHA256(raw []byte) string {
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func TestDetachedInteropFixtureMatchesProvenance(t *testing.T) {
	fixture := loadInteropFixture(t)
	for name, want := range fixture.provenance.Files {
		if got := interopSHA256(fixture.files[name]); got != want {
			t.Errorf("%s digest %s differs from provenance %s: the committed bytes were altered", name, got, want)
		}
	}
	// The committed set must be the protocol NVKR selects: raw DER signature, PEM
	// certificate, legacy bundle carrying the same signature and certificate.
	var bundle struct {
		Base64Signature string          `json:"base64Signature"`
		Cert            string          `json:"cert"`
		RekorBundle     json.RawMessage `json:"rekorBundle"`
	}
	if err := json.Unmarshal(fixture.files["worker.bundle.json"], &bundle); err != nil {
		t.Fatal(err)
	}
	sig, err := base64.StdEncoding.DecodeString(bundle.Base64Signature)
	if err != nil || !bytes.Equal(sig, fixture.files["worker.sig"]) {
		t.Fatalf("legacy bundle signature is not the detached DER signature: %v", err)
	}
	pemBytes, err := base64.StdEncoding.DecodeString(bundle.Cert)
	if err != nil || !bytes.Equal(pemBytes, fixture.files["worker.pem"]) {
		t.Fatalf("legacy bundle certificate is not the detached PEM certificate: %v", err)
	}
	if len(bundle.RekorBundle) == 0 {
		t.Fatal("legacy bundle has no rekorBundle")
	}
	signed, err := signedDocumentFromExactOutputs(fixture.files["worker.json"], fixture.files["worker.sig"],
		fixture.files["worker.pem"], fixture.files["worker.bundle.json"])
	if err != nil {
		t.Fatal(err)
	}
	if err := signed.requireExpectedClaims(fixture.provenance.Signer.CertificateIdentity, fixture.provenance.Signer.OIDCIssuer); err != nil {
		t.Fatalf("certificate claims differ from provenance: %v", err)
	}
}

// interopBinary returns the opt-in Cosign binary or skips.
func interopBinary(t *testing.T) string {
	t.Helper()
	binary := os.Getenv(interopEnvBinary)
	if binary == "" {
		t.Skipf("set %s to the pinned cosign executable to run real-binary interoperability checks", interopEnvBinary)
	}
	resolved, err := exec.LookPath(binary)
	if err != nil {
		t.Fatalf("%s=%q: %v", interopEnvBinary, binary, err)
	}
	return resolved
}

func interopNetworkBinary(t *testing.T) string {
	t.Helper()
	binary := interopBinary(t)
	if os.Getenv(interopEnvNetwork) != "1" {
		t.Skipf("set %s=1 to allow read-only network access to Sigstore (TUF root) for online verification", interopEnvNetwork)
	}
	return binary
}

func interopBinaryDigest(t *testing.T, binary string) string {
	t.Helper()
	raw, err := os.ReadFile(binary)
	if err != nil {
		t.Fatal(err)
	}
	return interopSHA256(raw)
}

// interopExecRunner is the diagnostic injected runner used off Linux, where the
// stock anonymous-descriptor execution path does not exist.
func interopExecRunner() CommandRunner {
	return RunnerFunc(func(ctx context.Context, binary string, args []string, stdout, stderr io.Writer) error {
		cmd := exec.CommandContext(ctx, binary, args...)
		cmd.Stdout, cmd.Stderr = stdout, stderr
		return cmd.Run()
	})
}

func newInteropVerifier(t *testing.T, binary string) *CosignVerifier {
	t.Helper()
	digest := interopBinaryDigest(t, binary)
	t.Logf("cosign binary %s %s (%s/%s)", binary, digest, runtime.GOOS, runtime.GOARCH)
	var verifier *CosignVerifier
	var err error
	if runtime.GOOS == "linux" {
		verifier, err = NewPinnedCosignVerifier(binary, digest)
	} else {
		t.Log("not Linux: using the diagnostic injected runner; the stock descriptor-exec path is not exercised")
		verifier, err = newPinnedCosignVerifier(binary, digest, interopExecRunner())
	}
	if err != nil {
		t.Fatal(err)
	}
	return verifier
}

// interopRequest stages the given files exactly as a consumer receives them and
// builds the verification request. A nil bundle exercises bundle-absent mode.
func interopRequest(t *testing.T, fixture interopFixture, files map[string][]byte, withBundle bool) trust.DocumentVerificationRequest {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, raw := range files {
		if err := os.WriteFile(filepath.Join(dir, name), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	material := trust.SignatureMaterial{
		SignaturePath:   filepath.Join(dir, "worker.sig"),
		CertificatePath: filepath.Join(dir, "worker.pem"),
	}
	if withBundle {
		material.BundlePath = filepath.Join(dir, "worker.bundle.json")
	}
	return trust.DocumentVerificationRequest{
		SnapshotPath:      filepath.Join(dir, "worker.json"),
		ExactBytes:        append([]byte(nil), files["worker.json"]...),
		Signature:         material,
		Role:              trust.RoleToolSmokeWorker,
		AllowedIdentities: []string{fixture.provenance.Signer.CertificateIdentity},
		OIDCIssuer:        fixture.provenance.Signer.OIDCIssuer,
	}
}

func interopContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 120*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func TestCosignDetachedInteropAcceptsExactBytes(t *testing.T) {
	binary := interopNetworkBinary(t)
	verifier := newInteropVerifier(t, binary)
	fixture := loadInteropFixture(t)
	for _, tc := range []struct {
		name       string
		withBundle bool
	}{{"bundle present", true}, {"bundle absent", false}} {
		t.Run(tc.name, func(t *testing.T) {
			req := interopRequest(t, fixture, fixture.clone(), tc.withBundle)
			evidence, err := verifier.VerifyDocument(interopContext(t), req)
			if err != nil {
				t.Fatalf("pinned cosign refused the exact fixture bytes: %v", err)
			}
			if evidence.OIDCIssuer != fixture.provenance.Signer.OIDCIssuer {
				t.Errorf("issuer %q", evidence.OIDCIssuer)
			}
			found := false
			for _, id := range evidence.CertificateIdentities {
				found = found || id == fixture.provenance.Signer.CertificateIdentity
			}
			if !found {
				t.Errorf("identities %v lack the expected workflow identity", evidence.CertificateIdentities)
			}
			// The evidence must be bound to the exact bytes carried, not re-encoded ones.
			if evidence.SignatureSHA256 != fixture.provenance.Files["worker.sig"] {
				t.Errorf("signature digest %s", evidence.SignatureSHA256)
			}
			if evidence.CertificateBlobSHA256 != fixture.provenance.Files["worker.pem"] {
				t.Errorf("certificate digest %s", evidence.CertificateBlobSHA256)
			}
			wantBundle := ""
			if tc.withBundle {
				wantBundle = fixture.provenance.Files["worker.bundle.json"]
			}
			if evidence.BundleSHA256 != wantBundle {
				t.Errorf("bundle digest %q, want %q", evidence.BundleSHA256, wantBundle)
			}
		})
	}
}

// swapBase64Char changes one base64 character inside field's value to a different
// valid character, keeping the value decodable and the length unchanged.
func swapBase64Char(t *testing.T, bundle []byte, field string, offset int) []byte {
	t.Helper()
	prefix := []byte(`"` + field + `":"`)
	start := bytes.Index(bundle, prefix)
	if start < 0 {
		t.Fatalf("bundle has no %s", field)
	}
	out := append([]byte(nil), bundle...)
	i := start + len(prefix) + offset
	if out[i] == 'A' {
		out[i] = 'B'
	} else {
		out[i] = 'A'
	}
	return out
}

func flipByte(raw []byte, index int) []byte {
	out := append([]byte(nil), raw...)
	out[index] ^= 0x01
	return out
}

type interopRefusal struct {
	name       string
	withBundle bool
	mutate     func(t *testing.T, files map[string][]byte)
	identity   string
	issuer     string
	nvkrOwned  bool // refused by NVKR before Cosign runs
}

func TestCosignDetachedInteropRefusesChangedBytes(t *testing.T) {
	binary := interopNetworkBinary(t)
	verifier := newInteropVerifier(t, binary)
	fixture := loadInteropFixture(t)
	bundleName := "worker.bundle.json"
	cases := []interopRefusal{
		{name: "document byte", mutate: func(_ *testing.T, f map[string][]byte) {
			f["worker.json"] = flipByte(f["worker.json"], len(f["worker.json"])/2)
		}},
		{name: "signature byte", mutate: func(_ *testing.T, f map[string][]byte) {
			f["worker.sig"] = flipByte(f["worker.sig"], 40)
		}},
		{name: "wrong expected identity", identity: fixture.provenance.Signer.CertificateIdentity + "-other"},
		{name: "wrong expected issuer", issuer: "https://other.example.test"},
		// Cosign accepts a changed base64Signature, a changed cert member and trailing
		// whitespace in a legacy bundle, so NVKR refuses those itself (nvkrOwned).
		// The rekorBundle case below is refused by Cosign.
		{name: "bundle certificate", withBundle: true, nvkrOwned: true, mutate: func(t *testing.T, f map[string][]byte) {
			f[bundleName] = swapBase64Char(t, f[bundleName], "cert", 120)
		}},
		{name: "bundle rekor entry", withBundle: true, mutate: func(t *testing.T, f map[string][]byte) {
			f[bundleName] = swapBase64Char(t, f[bundleName], "SignedEntryTimestamp", 40)
		}},
		{name: "bundle base64Signature", withBundle: true, nvkrOwned: true, mutate: func(t *testing.T, f map[string][]byte) {
			f[bundleName] = swapBase64Char(t, f[bundleName], "base64Signature", 40)
		}},
		{name: "bundle trailing whitespace", withBundle: true, nvkrOwned: true, mutate: func(_ *testing.T, f map[string][]byte) {
			f[bundleName] = append(f[bundleName], '\n')
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			files := fixture.clone()
			if tc.mutate != nil {
				tc.mutate(t, files)
			}
			req := interopRequest(t, fixture, files, tc.withBundle)
			if tc.identity != "" {
				req.AllowedIdentities = []string{tc.identity}
			}
			if tc.issuer != "" {
				req.OIDCIssuer = tc.issuer
			}
			ctx := interopContext(t)
			evidence, err := verifier.VerifyDocument(ctx, req)
			if err == nil {
				t.Fatalf("changed bytes were accepted (bundle digest %s)", evidence.BundleSHA256)
			}
			if ctx.Err() != nil {
				t.Fatalf("refusal came from a timeout, not from the changed bytes: %v", err)
			}
			if tc.nvkrOwned && signCode(err) != "NVKR-E-SIGNATURE-INVALID" {
				t.Fatalf("want an NVKR signature refusal before Cosign ran, got: %v", err)
			}
			t.Logf("refused: %v", err)
		})
	}
}

// productionArgsEnv forces every outbound request to fail fast so the argument
// acceptance check can never reach a public Sigstore service or sign anything.
func offlineEnv(home string) []string {
	return append(os.Environ(),
		"HOME="+home, "TUF_ROOT="+filepath.Join(home, "tuf"),
		"HTTP_PROXY=http://127.0.0.1:1", "HTTPS_PROXY=http://127.0.0.1:1",
		"http_proxy=http://127.0.0.1:1", "https_proxy=http://127.0.0.1:1",
		"NO_PROXY=", "no_proxy=", "SIGSTORE_ID_TOKEN=", "COSIGN_EXPERIMENTAL=0")
}

func requireNoUnknownFlag(t *testing.T, args []string, output string, err error) {
	t.Helper()
	for _, marker := range []string{"unknown flag", "unknown shorthand flag", "flag provided but not defined", "unknown command", "invalid argument"} {
		if strings.Contains(output, marker) {
			t.Fatalf("pinned cosign no longer accepts the production arguments %v: %s", args, output)
		}
	}
	if err == nil {
		t.Fatalf("cosign succeeded with no network and no identity, which should be impossible: %s", output)
	}
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		t.Fatalf("cosign did not run to a normal exit, so the arguments were not exercised: %v", err)
	}
}

// TestPinnedCosignAcceptsProductionArguments fails when a Cosign bump drops or
// renames any flag in the exact production sign-blob or verify-blob argument
// sets, including the deprecated, --help-hidden ones. It needs only the binary.
func TestPinnedCosignAcceptsProductionArguments(t *testing.T) {
	binary := interopBinary(t)
	fixture := loadInteropFixture(t)
	t.Logf("cosign binary %s", interopBinaryDigest(t, binary))
	run := func(t *testing.T, args []string) {
		t.Helper()
		home := t.TempDir()
		ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, binary, args...)
		cmd.Env = offlineEnv(home)
		cmd.Stdin = strings.NewReader("")
		out, err := cmd.CombinedOutput()
		if ctx.Err() != nil {
			t.Fatalf("cosign timed out, so the arguments were not exercised: %v", ctx.Err())
		}
		requireNoUnknownFlag(t, args, string(out), err)
	}
	for _, withBundle := range []bool{true, false} {
		name := map[bool]string{true: "bundle present", false: "bundle absent"}[withBundle]
		t.Run("sign-blob "+name, func(t *testing.T) {
			dir := t.TempDir()
			bundle := ""
			if withBundle {
				bundle = filepath.Join(dir, "out.bundle.json")
			}
			document := filepath.Join(dir, "doc")
			if err := os.WriteFile(document, []byte("interop\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			args := qualifiedSignBlobArgs(document, filepath.Join(dir, "out.sig"), filepath.Join(dir, "out.pem"),
				bundle, fixture.provenance.Signer.OIDCIssuer)
			run(t, args)
			for _, produced := range []string{"out.sig", "out.pem", "out.bundle.json"} {
				if info, err := os.Stat(filepath.Join(dir, produced)); err == nil && info.Size() > 0 {
					t.Fatalf("%s was produced: this check must never sign", produced)
				}
			}
		})
		if !withBundle {
			continue // the bundle-present verify-blob argument set is a superset
		}
		t.Run("verify-blob "+name, func(t *testing.T) {
			req := interopRequest(t, fixture, fixture.clone(), withBundle)
			args, err := qualifiedVerifyBlobArgs(req, false)
			if err != nil {
				t.Fatal(err)
			}
			run(t, args)
		})
	}
}

// TestLegacyBundleGuardOverCommittedFixture is the offline default-suite coverage
// of NVKR's own legacy-bundle refusals, using the real producer's bytes.
func TestLegacyBundleGuardOverCommittedFixture(t *testing.T) {
	fixture := loadInteropFixture(t)
	bundle := fixture.files["worker.bundle.json"]
	certificate := fixture.files["worker.pem"]
	signature := fixture.files["worker.sig"]
	if _, _, err := bindBundleCertificate(bundle, certificate, signature); err != nil {
		t.Fatalf("the exact fixture bytes were refused: %v", err)
	}
	cases := []struct {
		name   string
		bundle []byte
		sig    []byte
	}{
		{name: "changed base64Signature", bundle: swapBase64Char(t, bundle, "base64Signature", 40)},
		{name: "changed cert", bundle: swapBase64Char(t, bundle, "cert", 120)},
		{name: "different detached signature", bundle: bundle, sig: flipByte(signature, 40)},
		{name: "trailing whitespace", bundle: append(append([]byte(nil), bundle...), '\n')},
		{name: "leading whitespace", bundle: append([]byte(" "), bundle...)},
		{name: "empty base64Signature", bundle: bytes.Replace(bundle, []byte(`"base64Signature":"`), []byte(`"base64Signature":"","x":"`), 1)},
		{name: "invalid base64 cert", bundle: bytes.Replace(bundle, []byte(`"cert":"`), []byte(`"cert":"!`), 1)},
		{name: "duplicated member", bundle: bytes.Replace(bundle, []byte(`{`), []byte(`{"cert":"AAAA",`), 1)},
		{name: "case-variant member", bundle: bytes.Replace(bundle, []byte(`{`), []byte(`{"CERT":"AAAA",`), 1)},
		{name: "escaped line break in cert", bundle: bytes.Replace(bundle, []byte(`"cert":"`), []byte(`"cert":"\n`), 1)},
		{name: "no legacy members", bundle: []byte(`{"rekorBundle":{}}`)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sig := signature
			if tc.sig != nil {
				sig = tc.sig
			}
			_, _, err := bindBundleCertificate(tc.bundle, certificate, sig)
			if err == nil {
				t.Fatal("the changed legacy bundle was accepted")
			}
			if signCode(err) != "NVKR-E-SIGNATURE-INVALID" {
				t.Fatalf("want NVKR-E-SIGNATURE-INVALID, got: %v", err)
			}
		})
	}
}
