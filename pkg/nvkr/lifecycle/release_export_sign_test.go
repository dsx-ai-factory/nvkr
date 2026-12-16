// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/sign"
)

func TestSignReleaseExportPreRunRefusals(t *testing.T) {
	for _, tc := range []struct {
		name string
		code e.Code
	}{
		{"invalid statement", e.CodeVerifyFailed}, {"no subject", e.CodeVerifyFailed},
		{"subject not file", e.CodeVerifyFailed}, {"oversized file", e.CodeVerifyFailed},
		{"empty identity", e.CodeTrustPolicyMissing}, {"empty issuer", e.CodeTrustPolicyMissing},
		{"invalid identity regexp", e.CodeTrustPolicyMissing}, {"invalid pin", e.CodeUnpinnedInput},
		{"canceled", e.CodeTimeout}, {"statement cannot fit", e.CodeVerifyFailed},
		{"missing OIDC URL", e.CodeTrustPolicyMissing}, {"missing OIDC token", e.CodeTrustPolicyMissing}, {"wrong OIDC issuer", e.CodeTrustPolicyMissing},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("ACTIONS_ID_TOKEN_REQUEST_URL", "https://oidc.example.invalid/synthetic")
			t.Setenv("ACTIONS_ID_TOKEN_REQUEST_TOKEN", "synthetic")
			file := []byte("release: example\n")
			statement := exportTestStatement(file)
			identity, issuer, digest := exportTestIdentity, "https://token.actions.githubusercontent.com", ""
			ctx := t.Context()
			switch tc.name {
			case "missing OIDC URL":
				t.Setenv("ACTIONS_ID_TOKEN_REQUEST_URL", "")
			case "missing OIDC token":
				t.Setenv("ACTIONS_ID_TOKEN_REQUEST_TOKEN", "")
			case "wrong OIDC issuer":
				issuer = "https://other.example.invalid"
			case "invalid statement":
				statement.Predicate.Attempt = "0"
			case "no subject":
				statement.Subject = nil
			case "subject not file":
				file = append(file, '\n')
			case "oversized file":
				file = make([]byte, maxReleaseExportFileBytes+1)
				statement = exportTestStatement(file)
			case "statement cannot fit":
				statement.Predicate.Run = "https://github.com/" + strings.Repeat("x", 7<<20)
			case "empty identity":
				identity = ""
			case "empty issuer":
				issuer = ""
			case "invalid identity regexp":
				identity = "["
			case "invalid pin":
				digest = "bad"
			case "canceled":
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(ctx)
				cancel()
			}
			calls := 0
			runner := sign.EnvRunnerFunc(func(context.Context, string, []string, []string, io.Writer, io.Writer) error { calls++; return nil })
			workspace := filepath.Join(t.TempDir(), "absent")
			bundle, err := signReleaseExportWith(ctx, runner, "cosign", digest, identity, issuer, statement, file, workspace)
			requireLifecycleCode(t, err, tc.code)
			entries, readErr := os.ReadDir(workspace)
			if !errors.Is(readErr, os.ErrNotExist) || len(entries) != 0 || calls != 0 || bundle != nil {
				t.Fatalf("entries=%v read=%v calls=%d bundle=%d", entries, readErr, calls, len(bundle))
			}
		})
	}
	file := []byte("release: example\n")
	code := e.CodeUnpinnedInput
	if runtime.GOOS != "linux" {
		code = e.CodeEngineCapability
	}
	// The stock wrapper refuses before even trying to create a private directory.
	bundle, err := signReleaseExport(t.Context(), "cosign", "", exportTestIdentity, "https://token.actions.githubusercontent.com", exportTestStatement(file), file, "/nonexistent/export-workspace")
	requireLifecycleCode(t, err, code)
	if bundle != nil {
		t.Fatal("stock admission refusal returned a bundle")
	}
}

func TestSignReleaseExport(t *testing.T) {
	const conflict = `Error: creating bundle: signing bundle: error signing bundle: [POST /api/v1/log/entries][409] createLogEntryConflict {"code":409,"message":"synthetic conflict"}`
	for _, tc := range []struct {
		name               string
		conflicts          int
		code               e.Code
		attempts, verifies int
	}{
		{"good", 0, "", 1, 1},
		{"JSON", 0, "", 1, 1},
		{"one conflict", 1, "", 2, 1},
		{"three conflicts", 3, e.CodeSignatureInvalid, 3, 0},
		{"substituted payload", 0, e.CodeVerifyFailed, 1, 0},
		{"changed statement", 0, e.CodeSignatureInvalid, 1, 0},
		{"oversized statement", 0, e.CodeSignatureInvalid, 1, 0},
		{"missing bundle", 0, e.CodeSignatureInvalid, 1, 0},
		{"oversized bundle", 0, e.CodeSignatureInvalid, 1, 0},
		{"malformed bundle", 0, e.CodeSignatureInvalid, 1, 0},
		{"wrong signer", 0, e.CodeUntrustedSigner, 1, 1},
		{"verify rejection", 0, e.CodeSignatureInvalid, 1, 1},
		{"canceled", 0, e.CodeTimeout, 1, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("ACTIONS_ID_TOKEN_REQUEST_URL", "https://oidc.example.invalid/synthetic")
			t.Setenv("ACTIONS_ID_TOKEN_REQUEST_TOKEN", "synthetic-test-token")
			t.Setenv("COSIGN_PASSWORD", "synthetic-test-password")
			t.Setenv("DOCKER_CONFIG", "/synthetic/registry/config")
			file := []byte("release: example\n")
			if tc.name == "JSON" {
				file = []byte("{\n  \"release\": \"example\"\n}\n")
			}
			statement := exportTestStatement(file)
			if tc.name == "JSON" {
				statement.Subject[0].Name = "install.json"
			}
			exact := exportTestCanonical(t, statement)
			payload := exact
			if tc.name == "substituted payload" {
				other := statement
				other.Predicate.Attempt = "2"
				payload = exportTestCanonical(t, other)
			}
			identity := exportTestIdentity
			if tc.name == "wrong signer" {
				identity = "other@example.invalid"
			}
			want := exportTestBundle(t, payload, identity, "https://token.actions.githubusercontent.com")
			workspace := t.TempDir()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			attempts, verifies := 0, 0
			var paths []string
			var deadline time.Time
			runner := sign.EnvRunnerFunc(func(ctx context.Context, binary string, args, env []string, _, stderr io.Writer) error {
				if binary != "cosign" {
					t.Fatalf("unexpected binary %q", binary)
				}
				for _, key := range []string{"ACTIONS_ID_TOKEN_REQUEST_URL=https://oidc.example.invalid/synthetic", "ACTIONS_ID_TOKEN_REQUEST_TOKEN=synthetic-test-token"} {
					if !slices.Contains(env, key) {
						t.Fatalf("keyless identity missing: %s", strings.SplitN(key, "=", 2)[0])
					}
				}
				for _, entry := range env {
					if strings.HasPrefix(entry, "COSIGN_") || strings.HasPrefix(entry, "DOCKER_CONFIG=") {
						t.Fatal("ambient signing or registry environment retained")
					}
				}
				d, ok := ctx.Deadline()
				if !ok || (!deadline.IsZero() && !d.Equal(deadline)) {
					t.Fatalf("deadline changed: %v -> %v", deadline, d)
				}
				deadline = d
				if args[0] == "verify-blob-attestation" {
					verifies++
					if tc.name == "verify rejection" {
						return io.ErrUnexpectedEOF
					}
					return nil
				}
				attempts++
				if len(args) != 13 {
					t.Fatalf("unexpected argv: %q", args)
				}
				out, input := args[4], args[6]
				paths = append(paths, out)
				golden := []string{"attest-blob", "--yes", "--new-bundle-format", "--bundle", out, "--statement", input, "--hash", sign.ReleaseExportSubjectSHA256(file), "--oidc-provider", "github-actions", "--fulcio-auth-flow=token", "artifact"}
				if !slices.Equal(args, golden) {
					t.Fatalf("argv=%q want=%q", args, golden)
				}
				private := filepath.Dir(input)
				if filepath.Dir(private) != workspace || filepath.Dir(out) != private {
					t.Fatalf("material outside private directory: %q", args)
				}
				for _, entry := range []struct {
					path string
					mode os.FileMode
				}{{private, 0o700}, {input, 0o600}} {
					info, err := os.Stat(entry.path)
					if err != nil || info.Mode().Perm() != entry.mode {
						t.Fatalf("private mode: %s %v %v", entry.path, info, err)
					}
				}
				got, err := os.ReadFile(input)
				if err != nil || !bytes.Equal(got, exact) {
					t.Fatalf("statement=%q err=%v", got, err)
				}
				switch tc.name {
				case "changed statement":
					exportTestWrite(t, input, []byte("{}"))
				case "oversized statement":
					exportTestWrite(t, input, append(bytes.Clone(exact), '\n'))
				case "missing bundle":
					return nil
				case "oversized bundle":
					exportTestWrite(t, out, make([]byte, maxReleaseExportBundleBytes+1))
					return nil
				case "malformed bundle":
					exportTestWrite(t, out, []byte("invalid"))
					return nil
				case "canceled":
					cancel()
					return ctx.Err()
				}
				if attempts <= tc.conflicts {
					_, _ = io.WriteString(stderr, conflict)
					return io.ErrUnexpectedEOF
				}
				exportTestWrite(t, out, want)
				return nil
			})
			bundle, err := signReleaseExportWith(ctx, runner, "cosign", "", exportTestIdentity, "https://token.actions.githubusercontent.com", statement, file, workspace)
			if tc.code == "" {
				if err != nil || !bytes.Equal(bundle, want) {
					t.Fatalf("bundle mismatch=%v err=%v", !bytes.Equal(bundle, want), err)
				}
			} else {
				requireLifecycleCode(t, err, tc.code)
				if bundle != nil {
					t.Fatal("failed signing exposed a bundle")
				}
				if tc.name == "substituted payload" && !strings.Contains(err.Error(), "attestation substituted release export statement") {
					t.Fatal(err)
				}
			}
			if attempts != tc.attempts || verifies != tc.verifies {
				t.Fatalf("attempts=%d verifies=%d want=%d/%d", attempts, verifies, tc.attempts, tc.verifies)
			}
			for i, path := range paths {
				if slices.Contains(paths[:i], path) {
					t.Fatal("retry reused bundle path")
				}
				if _, err := os.Stat(filepath.Dir(path)); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("private directory retained: %v", err)
				}
			}
			entries, err := os.ReadDir(workspace)
			if err != nil || len(entries) != 0 {
				t.Fatalf("workspace retained material: %v, %v", entries, err)
			}
		})
	}
}

func TestSignReleaseExportAdmitsBeforeInspectingInputs(t *testing.T) {
	file := []byte("release: example\n")
	statement := exportTestStatement(file)
	statement.Predicate.Attempt = "0"
	code := e.CodeUnpinnedInput
	if runtime.GOOS != "linux" {
		code = e.CodeEngineCapability
	}
	// An unadmitted stock signer must win over an invalid statement and a file
	// that does not match its subject.
	_, err := signReleaseExport(t.Context(), "cosign", "", exportTestIdentity, "https://token.actions.githubusercontent.com", statement, append(file, 'x'), t.TempDir())
	requireLifecycleCode(t, err, code)
}

func TestSignReleaseExportKeepsToolFailureCodes(t *testing.T) {
	t.Setenv("ACTIONS_ID_TOKEN_REQUEST_URL", "https://oidc.example.invalid/synthetic")
	t.Setenv("ACTIONS_ID_TOKEN_REQUEST_TOKEN", "synthetic")
	for _, tc := range []struct {
		name   string
		runErr error
		want   e.Code
	}{
		{"unpinned executable", e.New(e.CodeUnpinnedInput, "digest mismatch"), e.CodeUnpinnedInput},
		{"unsupported platform", e.New(e.CodeEngineCapability, "no descriptor exec"), e.CodeEngineCapability},
		{"cosign failure", errors.New("exit status 1"), e.CodeSignatureInvalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			file := []byte("release: example\n")
			runner := sign.EnvRunnerFunc(func(context.Context, string, []string, []string, io.Writer, io.Writer) error { return tc.runErr })
			_, err := signReleaseExportWith(t.Context(), runner, "cosign", "", exportTestIdentity, "https://token.actions.githubusercontent.com", exportTestStatement(file), file, t.TempDir())
			requireLifecycleCode(t, err, tc.want)
		})
	}
}
