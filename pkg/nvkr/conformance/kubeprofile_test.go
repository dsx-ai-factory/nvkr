// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/heldfile"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/kubeprofile"
)

func TestKubeconfigAdmissionCodes(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("private kubeconfig admission requires Linux or macOS")
	}
	if err := requireExecutionSupport(true); err != nil {
		t.Skipf("conformance admission requires native execution support: %v", err)
	}
	for _, tc := range []struct {
		name         string
		mode         os.FileMode
		raw          string
		missing      bool
		missingPin   bool
		malformedPin bool
		wrongPin     bool
		context      string
		canceled     bool
		code         e.Code
		message      string
	}{
		{name: "owner only"},
		{name: "exactly MaxBytes", raw: kubeFixture + "#" + strings.Repeat(" ", kubeprofile.MaxBytes-len(kubeFixture)-2) + "\n"},
		{name: "missing pin before open", missing: true, missingPin: true, code: e.CodeUnpinnedInput,
			message: "[NVKR-E-UNPINNED-INPUT] conformance requires an exact kubeconfig access pin"},
		{name: "malformed pin before open", missing: true, malformedPin: true, code: e.CodeUnpinnedInput,
			message: "[NVKR-E-UNPINNED-INPUT] conformance requires an exact kubeconfig access pin"},
		{name: "group readable", mode: 0o640, code: e.CodeUnpinnedInput,
			message: "[NVKR-E-UNPINNED-INPUT] holding private kubeconfig: [NVKR-E-VERIFY-FAILED] conformance: kubeconfig must be an owner-only regular file"},
		{name: "world readable", mode: 0o604, code: e.CodeUnpinnedInput,
			message: "[NVKR-E-UNPINNED-INPUT] holding private kubeconfig: [NVKR-E-VERIFY-FAILED] conformance: kubeconfig must be an owner-only regular file"},
		{name: "oversize", raw: strings.Repeat("x", kubeprofile.MaxBytes+1), code: e.CodeUnpinnedInput,
			message: "[NVKR-E-UNPINNED-INPUT] holding private kubeconfig: [NVKR-E-VERIFY-FAILED] conformance: kubeconfig byte budget"},
		{name: "digest mismatch", wrongPin: true, code: e.CodeUnpinnedInput,
			message: "[NVKR-E-UNPINNED-INPUT] holding private kubeconfig: held private-kubeconfig digest " + blobDigest([]byte(kubeFixture)) + " does not match pinned sha256:" + strings.Repeat("0", 64)},
		{name: "missing file", missing: true, code: e.CodeUnpinnedInput},
		{name: "wrong context", context: "other", code: e.CodeVerifyFailed,
			message: "[NVKR-E-VERIFY-FAILED] conformance: single exact kubeconfig context required"},
		{name: "invalid YAML", raw: "a: [", code: e.CodeVerifyFailed,
			message: "[NVKR-E-VERIFY-FAILED] conformance: invalid private kubeconfig YAML"},
		{name: "exec plugin", raw: strings.Replace(kubeFixture, "token: private-token", "exec: {command: unpinned}", 1), code: e.CodeVerifyFailed,
			message: "[NVKR-E-VERIFY-FAILED] conformance: kubeconfig requires embedded credentials without external files or plugins"},
		{name: "already canceled", missing: true, canceled: true, code: e.CodeTimeout,
			message: "[NVKR-E-TIMEOUT] conformance canceled before admission: context canceled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := localOptionsFixture()
			o.localDiagnostic = true
			raw := tc.raw
			if raw == "" {
				raw = kubeFixture
			}
			o.Kubeconfig = Tool{Path: filepath.Join(t.TempDir(), "kubeconfig"), Digest: blobDigest([]byte(raw))}
			if !tc.missing {
				if err := os.WriteFile(o.Kubeconfig.Path, []byte(raw), 0o600); err != nil {
					t.Fatal(err)
				}
				mode := tc.mode
				if mode == 0 {
					mode = 0o600
				}
				if err := os.Chmod(o.Kubeconfig.Path, mode); err != nil {
					t.Fatal(err)
				}
			}
			if tc.missingPin {
				o.Kubeconfig.Digest = ""
			}
			if tc.malformedPin {
				o.Kubeconfig.Digest = "sha256:abc"
			}
			if tc.wrongPin {
				o.Kubeconfig.Digest = "sha256:" + strings.Repeat("0", 64)
			}
			if tc.context != "" {
				o.Context = tc.context
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tc.canceled {
				cancel()
			}
			a, err := admit(ctx, o)
			if a != nil {
				defer a.close()
			}
			if tc.code == "" {
				if err != nil || a == nil || string(a.kubeBytes) != raw {
					t.Fatalf("private kubeconfig admission failed: %v", err)
				}
				return
			}
			requireCode(t, err, tc.code)
			if a != nil {
				t.Fatal("refused kubeconfig returned admission")
			}
			if tc.message != "" && err.Error() != tc.message {
				t.Fatalf("message=%q want=%q", err.Error(), tc.message)
			}
			if tc.canceled && !errors.Is(err, context.Canceled) {
				t.Fatalf("cancellation cause lost: %v", err)
			}
		})
	}
}

func TestKubeconfigHeldReadFailureCodes(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("private kubeconfig admission requires Linux or macOS")
	}
	// TestAdmitHeldFailureClosesFile in kubeprofile owns the stage-tagging assertion.
	// This test checks conformance's mapping of StageRead errors.
	for _, tc := range []struct {
		name     string
		closed   bool
		canceled bool
		code     e.Code
		message  string
	}{
		{"closed file", true, false, e.CodeVerifyFailed, "[NVKR-E-VERIFY-FAILED] reading held kubeconfig: held file is closed"},
		{"canceled read", false, true, e.CodeTimeout, "[NVKR-E-TIMEOUT] reading held kubeconfig: context canceled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, err := heldfile.FromBytesContext(t.Context(), []byte(kubeFixture), heldfile.Options{Label: "private kubeconfig", MaxBytes: kubeprofile.MaxBytes})
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			if tc.closed {
				if err := f.Close(); err != nil {
					t.Fatal(err)
				}
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tc.canceled {
				cancel()
			}
			_, err = f.ReadAllContext(ctx, kubeprofile.MaxBytes)
			if err != nil {
				err = kubeconfigAdmissionFailure(ctx, &kubeprofile.AdmissionError{Stage: kubeprofile.StageRead, Err: err})
			}
			if err == nil {
				t.Fatal("held read succeeded")
			}
			requireCode(t, err, tc.code)
			if err.Error() != tc.message {
				t.Fatalf("message=%q want=%q", err.Error(), tc.message)
			}
			if tc.canceled && !errors.Is(err, context.Canceled) {
				t.Fatalf("cancellation cause lost: %v", err)
			}
		})
	}
}

func TestKubeconfigAdmissionUnknownFailureCodes(t *testing.T) {
	cause := errors.New("unexpected admission failure")
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"unrecognized error", cause},
		{"unrecognized stage", &kubeprofile.AdmissionError{Stage: "future", Err: cause}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := kubeconfigAdmissionFailure(t.Context(), tc.err)
			requireCode(t, err, e.CodeVerifyFailed)
			if !errors.Is(err, cause) {
				t.Fatalf("cause lost: %v", err)
			}
		})
	}
}
