// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cosignrun

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

const conflictDiagnostic = `creating bundle: signing bundle: error signing bundle: [POST /api/v1/log/entries][409] createLogEntryConflict {"code":409}`

func requireCode(t *testing.T, err error, want e.Code) {
	t.Helper()
	if want == "" {
		if err != nil {
			t.Fatal(err)
		}
		return
	}
	var coded *e.Error
	if !errors.As(err, &coded) || coded.Code != want {
		t.Fatalf("error = %v, want code %s", err, want)
	}
}

func TestRekorEntryConflict(t *testing.T) {
	for _, tc := range []struct {
		name, stderr string
		want         bool
	}{
		{name: "exact line", stderr: conflictDiagnostic, want: true},
		{name: "Error prefix", stderr: "Error: " + conflictDiagnostic, want: true},
		{name: "execution prefix", stderr: "error during command execution: " + conflictDiagnostic, want: true},
		{name: "both prefixes and other lines", stderr: "notice\n Error: error during command execution: " + conflictDiagnostic + "\n", want: true},
		{name: "conflicting entry fetch", stderr: "Error: creating bundle: signing bundle: error signing bundle: failed to fetch conflicting entry: [GET /api/v1/log/entries/{entryUUID}][503] getLogEntryByUUIDServiceUnavailable", want: true},
		{name: "unrelated fetch", stderr: "failed to fetch entry: unavailable"},
		{name: "different 409", stderr: "[POST /v2/example/manifests/latest][409] createLogEntryConflict {}"},
		{name: "empty"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := RekorEntryConflict(tc.stderr); got != tc.want {
				t.Fatalf("RekorEntryConflict(%q) = %v, want %v", tc.stderr, got, tc.want)
			}
		})
	}
}

func TestCreateBundle(t *testing.T) {
	for _, tc := range []struct {
		name                           string
		failures                       int
		keyed, unchanged, arguments    bool
		oversizeStdout, oversizeStderr bool
		cancelBefore, cancelAfterRun   bool
		nilContext                     bool
		cancelBackoff                  bool
		diagnostic                     string
		wantRuns, wantArguments        int
		wantElapsed                    time.Duration
		code                           e.Code
		message                        string
	}{
		{name: "first success", wantRuns: 1, wantArguments: 1},
		{name: "conflict then success", failures: 1, diagnostic: conflictDiagnostic, wantRuns: 2, wantArguments: 2, wantElapsed: time.Second},
		{name: "conflict fetch then success", failures: 1, diagnostic: "creating bundle: signing bundle: error signing bundle: failed to fetch conflicting entry: temporary lookup failure", wantRuns: 2, wantArguments: 2, wantElapsed: time.Second},
		{name: "third success", failures: 2, diagnostic: conflictDiagnostic, wantRuns: 3, wantArguments: 3, wantElapsed: 3 * time.Second},
		{name: "three conflicts", failures: 3, diagnostic: conflictDiagnostic, wantRuns: 3, wantArguments: 3, wantElapsed: 3 * time.Second, code: e.CodeSignatureInvalid,
			message: "[NVKR-E-SIGNATURE-INVALID] cosign attest-blob failed after 3 attempt(s): " + conflictDiagnostic + ": unexpected EOF"},
		{name: "non conflict", failures: 3, diagnostic: " other failure \n", wantRuns: 1, wantArguments: 1, code: e.CodeSignatureInvalid,
			message: "[NVKR-E-SIGNATURE-INVALID] cosign attest-blob failed after 1 attempt(s): other failure: unexpected EOF"},
		{name: "keyed conflict", keyed: true, failures: 3, diagnostic: conflictDiagnostic, wantRuns: 1, wantArguments: 1, code: e.CodeSignatureInvalid,
			message: "[NVKR-E-SIGNATURE-INVALID] explicit-key SBOM signing failed: unexpected EOF"},
		{name: "unchanged wins over run error and oversized report", unchanged: true, failures: 3, oversizeStdout: true, wantRuns: 1, wantArguments: 1, code: e.CodeVerifyFailed,
			message: "[NVKR-E-VERIFY-FAILED] input changed"},
		{name: "oversized stdout on success", oversizeStdout: true, wantRuns: 1, wantArguments: 1, code: e.CodeSignatureInvalid,
			message: "[NVKR-E-SIGNATURE-INVALID] cosign attest-blob produced an oversized report"},
		{name: "oversized stderr wins over run error", oversizeStderr: true, failures: 3, diagnostic: conflictDiagnostic, wantRuns: 1, wantArguments: 1, code: e.CodeSignatureInvalid,
			message: "[NVKR-E-SIGNATURE-INVALID] cosign attest-blob produced an oversized report"},
		{name: "nil context", nilContext: true, code: e.CodeUsage, message: "[NVKR-E-USAGE] cosign operation requires a context"},
		{name: "cancel before start", cancelBefore: true, code: e.CodeTimeout, message: "[NVKR-E-TIMEOUT] cosign operation canceled: context canceled"},
		{name: "cancel after run wins over unchanged", cancelAfterRun: true, unchanged: true, failures: 3, wantRuns: 1, wantArguments: 1, code: e.CodeTimeout,
			message: "[NVKR-E-TIMEOUT] cosign operation canceled: context canceled"},
		{name: "cancel during backoff", cancelBackoff: true, failures: 3, diagnostic: conflictDiagnostic, wantRuns: 1, wantArguments: 1, wantElapsed: 100 * time.Millisecond, code: e.CodeTimeout,
			message: "[NVKR-E-TIMEOUT] cosign operation canceled: context canceled"},
		{name: "arguments error", arguments: true, wantArguments: 1, code: e.CodeTrustPolicyMissing, message: "[NVKR-E-TRUST-POLICY-MISSING] missing key"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				if tc.cancelBefore {
					cancel()
				}
				if tc.nilContext {
					ctx = nil
				}
				environment := []string{"PATH=/synthetic/bin", "ACTIONS_ID_TOKEN_REQUEST_TOKEN=synthetic"}
				runs, arguments, rechecks := 0, 0, 0
				unchangedErr := e.New(e.CodeVerifyFailed, "input changed")
				argumentsErr := e.New(e.CodeTrustPolicyMissing, "missing key")
				options := BundleOptions{
					Environment:  environment,
					Keyed:        tc.keyed,
					KeyedFailure: "explicit-key SBOM signing failed",
					Arguments: func(attempt int) ([]string, string, error) {
						arguments++
						if attempt != arguments || rechecks != arguments-1 {
							t.Fatal("arguments not rebuilt once per attempt after rechecking input")
						}
						if tc.arguments {
							return nil, "", argumentsErr
						}
						path := fmt.Sprintf("bundle-%d.json", attempt)
						return []string{"attest-blob", "--bundle", path}, path, nil
					},
					Run: func(gotCtx context.Context, args, env []string, stdout, stderr io.Writer) error {
						runs++
						if gotCtx != ctx || !slices.Equal(env, environment) || !slices.Equal(args, []string{"attest-blob", "--bundle", fmt.Sprintf("bundle-%d.json", runs)}) {
							t.Fatal("invocation changed context, argv or environment")
						}
						// Deliberately ignore short writes, as a hostile runner might.
						if tc.oversizeStdout {
							_, _ = stdout.Write(bytes.Repeat([]byte{'x'}, int(MaxOutputBytes)+1))
						}
						if tc.oversizeStderr {
							_, _ = stderr.Write(bytes.Repeat([]byte{'x'}, int(MaxOutputBytes)+1))
						}
						if tc.cancelAfterRun {
							cancel()
						}
						if tc.cancelBackoff {
							time.AfterFunc(100*time.Millisecond, cancel)
						}
						if runs <= tc.failures {
							_, _ = io.WriteString(stderr, tc.diagnostic)
							return io.ErrUnexpectedEOF
						}
						return nil
					},
					Unchanged: func(gotCtx context.Context) error {
						if gotCtx != ctx {
							t.Fatal("recheck context changed")
						}
						rechecks++
						if rechecks != runs {
							t.Fatal("input not rechecked immediately after run")
						}
						if tc.unchanged {
							return unchangedErr
						}
						return nil
					},
				}
				started := time.Now()
				path, err := CreateBundle(ctx, options)
				requireCode(t, err, tc.code)
				if tc.message != "" && err.Error() != tc.message {
					t.Fatalf("error = %q, want %q", err, tc.message)
				}
				if tc.arguments && err != argumentsErr || tc.unchanged && !tc.cancelAfterRun && err != unchangedErr {
					t.Fatal("callback error identity changed")
				}
				if runs != tc.wantRuns || arguments != tc.wantArguments || rechecks != runs-boolInt(tc.cancelAfterRun) || time.Since(started) != tc.wantElapsed {
					t.Fatalf("runs=%d arguments=%d rechecks=%d elapsed=%v; want runs=%d arguments=%d elapsed=%v", runs, arguments, rechecks, time.Since(started), tc.wantRuns, tc.wantArguments, tc.wantElapsed)
				}
				if err != nil && path != "" || err == nil && path != fmt.Sprintf("bundle-%d.json", runs) {
					t.Fatalf("unexpected bundle path %q with error %v", path, err)
				}
			})
		})
	}
}

func TestOutputBuffer(t *testing.T) {
	for _, size := range []int{0, int(MaxOutputBytes) - 1, int(MaxOutputBytes), int(MaxOutputBytes) + 1} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			var output OutputBuffer
			data := bytes.Repeat([]byte{'x'}, size)
			n, err := output.Write(data)
			want := min(size, int(MaxOutputBytes))
			if n != want || !bytes.Equal(output.Bytes(), data[:want]) || output.String() != string(data[:want]) || output.Exceeded() != (size > want) {
				t.Fatal("output bound or captured bytes changed")
			}
			if size > want {
				if !errors.Is(err, io.ErrShortWrite) {
					t.Fatalf("overflow error = %v", err)
				}
				if n, err := io.WriteString(&output, strings.Repeat("y", 32)); n != 0 || !errors.Is(err, io.ErrShortWrite) || len(output.Bytes()) != want {
					t.Fatal("subsequent write escaped output bound")
				}
			} else if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestCreateBundlePreserveToolCodes(t *testing.T) {
	for _, tc := range []struct {
		name     string
		preserve bool
		runErr   error
		want     e.Code
	}{
		{"default wraps unpinned input", false, e.New(e.CodeUnpinnedInput, "digest mismatch"), e.CodeSignatureInvalid},
		{"preserved unpinned input", true, e.New(e.CodeUnpinnedInput, "digest mismatch"), e.CodeUnpinnedInput},
		{"preserved capability", true, e.New(e.CodeEngineCapability, "no descriptor exec"), e.CodeEngineCapability},
		{"preserved signature failure stays signature", true, e.New(e.CodeSignatureInvalid, "rejected"), e.CodeSignatureInvalid},
		{"preserved plain error is a signature failure", true, errors.New("exit status 1"), e.CodeSignatureInvalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := CreateBundle(t.Context(), BundleOptions{
				Run:               func(context.Context, []string, []string, io.Writer, io.Writer) error { return tc.runErr },
				Arguments:         func(int) ([]string, string, error) { return []string{"attest-blob"}, "out.json", nil },
				Unchanged:         func(context.Context) error { return nil },
				PreserveToolCodes: tc.preserve,
			})
			requireCode(t, err, tc.want)
		})
	}
}

func boolInt(value bool) int {
	if value {
		return 1
	}
	return 0
}
