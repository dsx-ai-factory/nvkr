// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sign

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

// These opt-in tests run the pinned cosign. The signing test uses a throwaway
// local key and no transparency log: it proves cosign preserves a caller-built
// statement byte for byte, not hosted keyless signing. The verification tests
// need the public-good Sigstore trust root from the network and prove only that
// the release-export argv is accepted by the pinned tool and rejects mutation.
func releaseExportCosignBinary(t *testing.T) string {
	t.Helper()
	binary := os.Getenv("NVKR_TEST_COSIGN_BINARY")
	if binary == "" {
		t.Skip("set NVKR_TEST_COSIGN_BINARY to the pinned cosign executable")
	}
	resolved, err := exec.LookPath(binary)
	if err != nil {
		t.Fatal(err)
	}
	resolved, err = filepath.Abs(resolved)
	if err != nil {
		t.Fatal(err)
	}
	return resolved
}

func releaseExportDirectRunner(binary string) EnvRunnerFunc {
	return func(ctx context.Context, _ string, args, env []string, stdout, stderr io.Writer) error {
		command := exec.CommandContext(ctx, binary, args...)
		command.Env = env
		command.Stdout, command.Stderr = stdout, stderr
		return command.Run()
	}
}

func TestCosignAttestBlobStatementPreservesCanonicalPayload(t *testing.T) {
	binary := releaseExportCosignBinary(t)
	file := []byte("apiVersion: v1\nkind: Example\n")
	statement := ReleaseExportStatement{
		Type:          releaseExportStatementType,
		Subject:       []ReleaseExportSubject{{Name: "nvke-install.yaml", Digest: ReleaseExportSHA256{SHA256: ReleaseExportSubjectSHA256(file)}}},
		PredicateType: ReleaseExportPredicateType,
		Predicate: ReleaseExportPredicate{
			Release: "registry.example.com/nvke/releases@sha256:" + strings.Repeat("a", 64),
			Run:     "https://github.com/example/repo/actions/runs/1",
			Attempt: "2",
			Spec:    "sha256:" + strings.Repeat("b", 64),
			Schema:  "sha256:" + strings.Repeat("c", 64),
		},
	}
	want, _, err := statement.Canonical()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	dir := t.TempDir()
	environment := append(ociCosignEnvironment(os.Environ(), dir), "COSIGN_PASSWORD=")
	run := func(args ...string) {
		t.Helper()
		command := exec.CommandContext(ctx, binary, args...)
		command.Dir, command.Env = dir, environment
		if out, err := command.CombinedOutput(); err != nil {
			t.Fatalf("cosign %s: %v\n%s", args[0], err, out)
		}
	}
	run("generate-key-pair")
	statementPath := filepath.Join(dir, "statement.json")
	if err := os.WriteFile(statementPath, want, 0o600); err != nil {
		t.Fatal(err)
	}
	bundlePath := filepath.Join(dir, "bundle.json")
	run("attest-blob", "--yes", "--new-bundle-format", "--bundle", bundlePath, "--statement", statementPath,
		"--key", filepath.Join(dir, "cosign.key"), "--tlog-upload=false", "--use-signing-config=false",
		"--hash", statement.Subject[0].Digest.SHA256, "artifact")
	raw, err := os.ReadFile(bundlePath)
	if err != nil {
		t.Fatal(err)
	}
	var bundle struct {
		DSSE struct {
			Payload string `json:"payload"`
		} `json:"dsseEnvelope"`
	}
	if err := json.Unmarshal(raw, &bundle); err != nil {
		t.Fatal(err)
	}
	payload, err := base64.StdEncoding.DecodeString(bundle.DSSE.Payload)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(payload, want) {
		t.Fatalf("DSSE payload differs from the canonical statement:\n got %s\nwant %s", payload, want)
	}
	decoded, err := DecodeReleaseExportPayload(payload)
	if err != nil || decoded.Predicate != statement.Predicate {
		t.Fatalf("decoded payload = %+v, %v", decoded, err)
	}
}

const (
	aicrAttestationPath = "../../../testdata/upstream-evidence/aicr-v1.1.2/aicr-attestation.sigstore.json"
	aicrIdentity        = `^https://github\.com/NVIDIA/aicr/\.github/workflows/on-tag\.yaml@refs/tags/v1\.1\.2$`
	aicrIssuer          = "https://token.actions.githubusercontent.com"
	aicrAttestationHash = "57a1cb3771174c07dd38ae11172027400d6d22643f38f6083bcf73ecf7c8c91f"
)

func TestReleaseExportVerifyArgvAgainstUpstreamAttestation(t *testing.T) {
	binary := releaseExportCosignBinary(t)
	raw, err := os.ReadFile(aicrAttestationPath)
	if err != nil {
		t.Fatal(err)
	}
	if got := ReleaseExportSubjectSHA256(raw); got != aicrAttestationHash {
		t.Fatalf("upstream fixture digest = %s, want %s", got, aicrAttestationHash)
	}
	signer, err := NewCosignOCISigner(CosignOCIOptions{Identity: aicrIdentity, Issuer: aicrIssuer, Runner: releaseExportDirectRunner(binary)})
	if err != nil {
		t.Fatal(err)
	}
	reference := "registry.example.com/nvke/releases@sha256:" + strings.Repeat("a", 64)
	file := []byte("unrelated release export bytes\n")

	t.Run("authentic bundle of another predicate type reaches payload validation", func(t *testing.T) {
		_, err := signer.VerifyReleaseExport(t.Context(), file, raw, reference)
		requireSignCode(t, err, e.CodeVerifyFailed)
	})
	for _, tc := range []struct {
		name     string
		bundle   []byte
		identity string
	}{
		{"signature mutation is rejected by cosign", mutateUpstreamSignature(t, raw), aicrIdentity},
		{"signed payload mutation is rejected by cosign", mutateUpstreamPayload(t, raw), aicrIdentity},
		{"other signer is rejected by cosign policy", raw, `^https://github\.com/example/other$`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			var verifyErr error
			direct := releaseExportDirectRunner(binary)
			runner := EnvRunnerFunc(func(ctx context.Context, executable string, args, env []string, stdout, stderr io.Writer) error {
				if len(args) == 0 || args[0] != "verify-blob-attestation" {
					t.Fatalf("unexpected argv: %q", args)
				}
				calls++
				verifyErr = direct(ctx, executable, args, env, stdout, stderr)
				return verifyErr
			})
			other, err := NewCosignOCISigner(CosignOCIOptions{Identity: tc.identity, Issuer: aicrIssuer, Runner: runner})
			if err != nil {
				t.Fatal(err)
			}
			_, err = other.VerifyReleaseExport(t.Context(), file, tc.bundle, reference)
			requireSignCode(t, err, e.CodeSignatureInvalid)
			if calls != 1 || verifyErr == nil {
				t.Fatalf("cosign calls=%d rejection=%v", calls, verifyErr)
			}
		})
	}
}

func mutateUpstreamSignature(t *testing.T, raw []byte) []byte {
	t.Helper()
	return mutateUpstreamBundle(t, raw, func(bundle map[string]any) {
		envelope := bundle["dsseEnvelope"].(map[string]any)
		signature := envelope["signatures"].([]any)[0].(map[string]any)
		decoded, err := base64.StdEncoding.DecodeString(signature["sig"].(string))
		if err != nil || len(decoded) == 0 {
			t.Fatalf("decoding upstream signature: %v", err)
		}
		decoded[len(decoded)-1] ^= 0x01
		signature["sig"] = base64.StdEncoding.EncodeToString(decoded)
	})
}

func mutateUpstreamPayload(t *testing.T, raw []byte) []byte {
	t.Helper()
	return mutateUpstreamBundle(t, raw, func(bundle map[string]any) {
		envelope := bundle["dsseEnvelope"].(map[string]any)
		payload, err := base64.StdEncoding.DecodeString(envelope["payload"].(string))
		if err != nil {
			t.Fatal(err)
		}
		// Change one letter inside a predicate string while keeping the JSON, the
		// subject digest and the predicate type selectable.
		index := bytes.Index(payload, []byte(`"predicate"`))
		if index < 0 {
			t.Fatal("upstream payload has no predicate")
		}
		offset := bytes.Index(payload[index:], []byte("github"))
		if offset < 0 {
			t.Fatal("upstream predicate has no github string to mutate")
		}
		payload[index+offset+5] = 'x'
		envelope["payload"] = base64.StdEncoding.EncodeToString(payload)
	})
}

func mutateUpstreamBundle(t *testing.T, raw []byte, mutate func(map[string]any)) []byte {
	t.Helper()
	var bundle map[string]any
	if err := json.Unmarshal(raw, &bundle); err != nil {
		t.Fatal(err)
	}
	mutate(bundle)
	out, err := json.Marshal(bundle)
	if err != nil {
		t.Fatal(err)
	}
	if err := canonical.ValidateJSONDocument(out); err != nil {
		t.Fatal(err)
	}
	return out
}
