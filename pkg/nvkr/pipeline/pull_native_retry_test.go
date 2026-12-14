// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

import (
	"context"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/registryread"
)

func TestAcquireNativeWithRetry(t *testing.T) {
	stalled := e.Wrap(e.CodeUnavailable, io.ErrUnexpectedEOF, "materializing authenticated native image")
	expired := e.Wrap(e.CodeTimeout, context.DeadlineExceeded, "native image membership authentication canceled")
	header := e.Wrap(e.CodeTimeout, &net.DNSError{IsTimeout: true}, "registry read timed out")
	policy := e.Wrap(e.CodeUnavailable, errors.New("size bound exceeded"), "policy rejection")
	mismatch := e.New(e.CodeVerifyFailed, "native image parent does not bind the expected child/platform")
	untyped := errors.New("boom")
	for _, tc := range []struct {
		name     string
		failures []error
		calls    int
		waits    []time.Duration
		wantErr  error
	}{
		{name: "first attempt succeeds", calls: 1},
		{name: "stalled read then success", failures: []error{stalled}, calls: 2, waits: []time.Duration{5 * time.Second}},
		{name: "network timeout then success", failures: []error{header}, calls: 2, waits: []time.Duration{5 * time.Second}},
		{name: "unavailable without transient cause is final", failures: []error{policy}, calls: 1, wantErr: policy},
		{name: "owner expiry is final", failures: []error{expired}, calls: 1, wantErr: expired},
		{name: "three network failures", failures: []error{stalled, stalled, stalled}, calls: 3, waits: []time.Duration{5 * time.Second, 20 * time.Second}, wantErr: stalled},
		{name: "verification failure is final", failures: []error{mismatch}, calls: 1, wantErr: mismatch},
		{name: "untyped failure is final", failures: []error{untyped}, calls: 1, wantErr: untyped},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			var waits []time.Duration
			got, size, err := acquireNativeWithRetry(t.Context(), func(context.Context) (string, int64, error) {
				calls++
				if calls <= len(tc.failures) {
					return "", 0, tc.failures[calls-1]
				}
				return "sha256:ok", 7, nil
			}, func(_ context.Context, delay time.Duration) error {
				waits = append(waits, delay)
				return nil
			})
			if calls != tc.calls || len(waits) != len(tc.waits) {
				t.Fatalf("calls=%d waits=%v, want %d and %v", calls, waits, tc.calls, tc.waits)
			}
			for i := range waits {
				if waits[i] != tc.waits[i] {
					t.Fatalf("waits=%v, want %v", waits, tc.waits)
				}
			}
			if tc.wantErr == nil {
				if err != nil || got != "sha256:ok" || size != 7 {
					t.Fatalf("got %q %d %v", got, size, err)
				}
				return
			}
			if !errors.Is(err, tc.wantErr) || got != "" {
				t.Fatalf("got %q %v, want %v", got, err, tc.wantErr)
			}
		})
	}
}

func TestAcquireNativeRetrySharesOneOwnerBudget(t *testing.T) {
	for _, limit := range []time.Duration{time.Hour, time.Second} {
		t.Run(limit.String(), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), limit)
			defer cancel()
			started := time.Now()
			var deadline time.Time
			calls := 0
			_, _, err := acquireNativeWithRetry(ctx, func(ctx context.Context) (string, int64, error) {
				calls++
				actual, ok := ctx.Deadline()
				if !ok {
					t.Fatal("acquisition has no deadline")
				}
				if calls == 1 {
					deadline = actual
					remaining := actual.Sub(started)
					budget := min(limit, registryread.NativeAcquisitionTimeout)
					if remaining < budget-time.Second || remaining > budget+time.Second {
						t.Fatalf("deadline after %v, want %v", remaining, budget)
					}
					if limit < registryread.NativeAcquisitionTimeout {
						callerDeadline, _ := ctx.Deadline()
						if !actual.Equal(callerDeadline) {
							t.Fatal("earlier caller deadline changed")
						}
					}
				} else if !actual.Equal(deadline) {
					t.Fatalf("retry renewed deadline from %v to %v", deadline, actual)
				}
				return "", 0, e.Wrap(e.CodeUnavailable, io.ErrUnexpectedEOF, "read")
			}, func(ctx context.Context, _ time.Duration) error {
				actual, _ := ctx.Deadline()
				if !actual.Equal(deadline) {
					t.Fatal("wait does not share acquisition deadline")
				}
				return nil
			})
			if calls != 3 || code(err) != e.CodeUnavailable {
				t.Fatalf("calls=%d err=%v", calls, err)
			}
		})
	}
}

func TestAcquireNativeWithRetryStopsWhenCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	calls := 0
	_, _, err := acquireNativeWithRetry(ctx, func(context.Context) (string, int64, error) {
		calls++
		cancel()
		return "", 0, e.New(e.CodeTimeout, "native image acquisition canceled")
	}, func(context.Context, time.Duration) error {
		t.Fatal("waited after cancellation")
		return nil
	})
	if calls != 1 || e.ExitCode(err) != e.ExitCode(e.New(e.CodeTimeout, "")) {
		t.Fatalf("calls=%d err=%v", calls, err)
	}

	calls = 0
	_, _, err = acquireNativeWithRetry(t.Context(), func(context.Context) (string, int64, error) {
		calls++
		return "", 0, e.Wrap(e.CodeUnavailable, io.ErrUnexpectedEOF, "read failed")
	}, func(context.Context, time.Duration) error { return context.Canceled })
	if calls != 1 || e.ExitCode(err) != e.ExitCode(e.New(e.CodeTimeout, "")) {
		t.Fatalf("calls=%d err=%v", calls, err)
	}
}
