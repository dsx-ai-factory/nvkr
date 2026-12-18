// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package reuse

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"testing/synctest"
	"time"
	"unsafe"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

var refA = "example.com/a@sha256:" + strings.Repeat("a", 64)
var refB = "example.com/b@sha256:" + strings.Repeat("b", 64)

func sourceOf(refs ...string) discoverySource {
	return func(_ context.Context, emit func(string) error) error {
		for _, ref := range refs {
			if err := emit(ref); err != nil {
				return err
			}
		}
		return nil
	}
}
func limits() discoveryLimits {
	return discoveryLimits{count: 2, bytes: 2 * len(refA), duration: time.Second}
}
func codeIs(err error, code e.Code) bool {
	var coded *e.Error
	return errors.As(err, &coded) && coded.Code == code
}

func TestDiscoveryDisabledDoesNotCallSource(t *testing.T) {
	refs, refusal, err := discover(t.Context(), false, discoveryLimits{}, func(context.Context, func(string) error) error { panic("source called") })
	if err != nil || len(refs) != 0 || refusal == nil || refusal.reason != refusalDisabled {
		t.Fatalf("%v %v %v", refs, refusal, err)
	}
}

func TestDiscoveryBoundsAndOrdering(t *testing.T) {
	for _, tc := range []struct {
		name   string
		refs   []string
		limits discoveryLimits
		want   []string
		reason refusalReason
	}{
		{"empty", nil, limits(), nil, refusalNotFound},
		{"exact", []string{refB, refA}, limits(), []string{refA, refB}, ""},
		{"permuted", []string{refA, refB}, limits(), []string{refA, refB}, ""},
		{"duplicates retained", []string{refA, refA}, limits(), []string{refA, refA}, ""},
		{"local maximum limits", []string{refA}, discoveryLimits{maxDiscoveryCount, maxDiscoveryBytes, maxDiscoveryDuration}, []string{refA}, ""},
		{"count over", []string{refA, refB, refA}, discoveryLimits{2, 3 * len(refA), time.Second}, nil, refusalBounded},
		{"bytes over", []string{refA, refB}, discoveryLimits{2, 2*len(refA) - 1, time.Second}, nil, refusalBounded},
		{"duplicate count over", []string{refA, refA}, discoveryLimits{1, 2 * len(refA), time.Second}, nil, refusalBounded},
		{"duplicate bytes over", []string{refA, refA}, discoveryLimits{2, 2*len(refA) - 1, time.Second}, nil, refusalBounded},
		{"count before locator admission", []string{refA, "tag:latest"}, discoveryLimits{1, 2 * len(refA), time.Second}, nil, refusalBounded},
		{"bytes before locator admission", []string{strings.Repeat("!", len(refA)+1)}, discoveryLimits{1, len(refA), time.Second}, nil, refusalBounded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, refusal, err := discover(t.Context(), true, tc.limits, sourceOf(tc.refs...))
			if err != nil || !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %v, %v", got, err)
			}
			if tc.reason == "" {
				if refusal != nil {
					t.Fatal(refusal)
				}
			} else if refusal == nil || refusal.reason != tc.reason || refusal.step == "" || refusal.check == "" {
				t.Fatalf("refusal: %+v", refusal)
			}
		})
	}
}

func TestDiscoveryAdmission(t *testing.T) {
	for _, tc := range []struct {
		name string
		ctx  context.Context
		lim  discoveryLimits
		src  discoverySource
		code e.Code
	}{
		{"nil context", nil, limits(), sourceOf(), e.CodeUsage},
		{"nil source", context.Background(), limits(), nil, e.CodeUsage},
		{"zero count", context.Background(), discoveryLimits{0, 1, time.Second}, sourceOf(), e.CodeUsage},
		{"negative count", context.Background(), discoveryLimits{-1, 1, time.Second}, sourceOf(), e.CodeUsage},
		{"zero bytes", context.Background(), discoveryLimits{1, 0, time.Second}, sourceOf(), e.CodeUsage},
		{"negative bytes", context.Background(), discoveryLimits{1, -1, time.Second}, sourceOf(), e.CodeUsage},
		{"zero time", context.Background(), discoveryLimits{1, 1, 0}, sourceOf(), e.CodeUsage},
		{"negative time", context.Background(), discoveryLimits{1, 1, -time.Second}, sourceOf(), e.CodeUsage},
		{"count cap plus one", context.Background(), discoveryLimits{maxDiscoveryCount + 1, 1, time.Second}, sourceOf(), e.CodeUsage},
		{"byte cap plus one", context.Background(), discoveryLimits{1, maxDiscoveryBytes + 1, time.Second}, sourceOf(), e.CodeUsage},
		{"time cap plus one", context.Background(), discoveryLimits{1, 1, maxDiscoveryDuration + time.Nanosecond}, sourceOf(), e.CodeUsage},
		{"count overflow", context.Background(), discoveryLimits{int(^uint(0) >> 1), 1, time.Second}, sourceOf(), e.CodeUsage},
		{"byte overflow", context.Background(), discoveryLimits{1, int(^uint(0) >> 1), time.Second}, sourceOf(), e.CodeUsage},
		{"time overflow", context.Background(), discoveryLimits{1, 1, time.Duration(1<<63 - 1)}, sourceOf(), e.CodeUsage},
		{"tag", context.Background(), limits(), sourceOf("example.com/a:latest"), e.CodeUnverifiedRef},
		{"noncanonical", context.Background(), limits(), sourceOf("https://" + refA), e.CodeUnverifiedRef},
	} {
		t.Run(tc.name, func(t *testing.T) {
			refs, refusal, err := discover(tc.ctx, true, tc.lim, tc.src)
			if len(refs) != 0 || refusal != nil || !codeIs(err, tc.code) {
				t.Fatalf("%v %+v %v", refs, refusal, err)
			}
		})
	}
}

func TestDiscoveryDistinguishesCallerCancellation(t *testing.T) {
	for _, tc := range []struct {
		name             string
		callerTimeout    time.Duration
		already          bool
		cancelInSource   bool
		cancelAfterOwner bool
		wantCause        error
	}{
		{name: "owner timeout"},
		{name: "later caller deadline", callerTimeout: 2 * time.Second},
		{name: "earlier caller deadline", callerTimeout: time.Second / 2, wantCause: context.DeadlineExceeded},
		{name: "equal deadlines", callerTimeout: time.Second, wantCause: context.DeadlineExceeded},
		{name: "caller canceled", cancelInSource: true, wantCause: context.Canceled},
		{name: "already canceled", already: true, wantCause: context.Canceled},
		{name: "both observable", cancelAfterOwner: true, wantCause: context.Canceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx := t.Context()
				if tc.callerTimeout != 0 {
					var cancel context.CancelFunc
					ctx, cancel = context.WithTimeout(ctx, tc.callerTimeout)
					defer cancel()
				}
				ctx, cancel := context.WithCancel(ctx)
				defer cancel()
				if tc.already {
					cancel()
				}
				exited := false
				src := func(inner context.Context, emit func(string) error) error {
					if tc.already {
						t.Fatal("source called for canceled caller")
					}
					defer func() { exited = true }()
					if err := emit(refA); err != nil {
						t.Fatalf("initial emit: %v", err)
					}
					if tc.cancelInSource {
						cancel()
					}
					<-inner.Done()
					if tc.cancelAfterOwner {
						cancel()
					}
					if err := emit(refB); !errors.Is(err, inner.Err()) {
						t.Fatalf("emit after cancellation = %v; want %v", err, inner.Err())
					}
					// Even if transport drops the context error, no partial result survives.
					return nil
				}
				refs, refusal, err := discover(ctx, true, limits(), src)
				if refs != nil || exited == tc.already {
					t.Fatalf("partial result or wrong source lifetime: %v exited=%v", refs, exited)
				}
				if tc.wantCause != nil {
					if refusal != nil || !codeIs(err, e.CodeTimeout) || !errors.Is(err, tc.wantCause) {
						t.Fatalf("refusal=%+v err=%v; want coded timeout wrapping %v", refusal, err, tc.wantCause)
					}
				} else if err != nil || refusal == nil || refusal.reason != refusalBounded || refusal.step == "" || refusal.check == "" {
					t.Fatalf("refusal=%+v err=%v; want bounded time refusal", refusal, err)
				}
			})
		})
	}
}

func TestDiscoveryOwnsRetainedReferenceBytes(t *testing.T) {
	for _, tc := range []struct {
		name    string
		padding int
	}{
		{"exact source allocation", 0},
		{"substring of larger transport buffer", 1 << 20},
	} {
		t.Run(tc.name, func(t *testing.T) {
			buffer := strings.Repeat("x", tc.padding) + refA
			ref := buffer[tc.padding:]
			refs, refusal, err := discover(t.Context(), true, discoveryLimits{1, len(ref), time.Second}, sourceOf(ref))
			if err != nil || refusal != nil || !reflect.DeepEqual(refs, []string{ref}) {
				t.Fatalf("refs=%v refusal=%+v err=%v", refs, refusal, err)
			}
			// Compare data pointers without dereferencing or modifying them. A
			// shared substring would retain the uncharged transport allocation.
			if unsafe.StringData(refs[0]) == unsafe.StringData(ref) {
				t.Fatal("retained reference aliases the source allocation")
			}
		})
	}
}

func TestDiscoveryStopsSourceAtBudget(t *testing.T) {
	for _, tc := range []struct {
		name string
		lim  discoveryLimits
	}{
		{"count", discoveryLimits{1, 2 * len(refA), time.Second}},
		{"bytes", discoveryLimits{2, len(refA), time.Second}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			emitted := 0
			src := func(_ context.Context, emit func(string) error) error {
				for _, ref := range []string{refA, refB, refA} {
					emitted++
					if err := emit(ref); err != nil {
						return err
					}
				}
				return nil
			}
			refs, refusal, err := discover(t.Context(), true, tc.lim, src)
			if emitted != 2 || refs != nil || err != nil || refusal == nil || refusal.reason != refusalBounded {
				t.Fatalf("emitted=%d refs=%v refusal=%+v err=%v", emitted, refs, refusal, err)
			}
		})
	}
}

func TestDiscoveryDiscardsPartialResults(t *testing.T) {
	transportErr := e.New(e.CodeUnavailable, "synthetic source failure")
	for _, tc := range []struct {
		name      string
		last      string
		sourceErr error
		reason    refusalReason
		code      e.Code
	}{
		{"locator error dropped by source", "example.com/a:latest", nil, "", e.CodeUnverifiedRef},
		{"budget error dropped by source", refB, nil, refusalBounded, ""},
		{"source failure after valid record", "", transportErr, "", e.CodeUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := func(_ context.Context, emit func(string) error) error {
				if err := emit(refA); err != nil {
					t.Fatalf("initial emit: %v", err)
				}
				if tc.last != "" {
					_ = emit(tc.last) // Deliberately broken adapter drops the error.
				}
				return tc.sourceErr
			}
			lim := discoveryLimits{2, 2 * len(refA), time.Second}
			if tc.reason == refusalBounded {
				lim.count = 1
			}
			refs, refusal, err := discover(t.Context(), true, lim, src)
			if refs != nil {
				t.Fatalf("partial references returned: %v", refs)
			}
			if tc.reason != "" {
				if err != nil || refusal == nil || refusal.reason != tc.reason {
					t.Fatalf("refusal=%+v err=%v", refusal, err)
				}
			} else if refusal != nil || !codeIs(err, tc.code) {
				t.Fatalf("refusal=%+v err=%v; want code %s", refusal, err, tc.code)
			}
			if tc.sourceErr != nil && err != tc.sourceErr {
				t.Fatalf("source error remapped: got %v; want %v", err, tc.sourceErr)
			}
		})
	}
}

func TestDiscoveryReleasesSourceContext(t *testing.T) {
	for _, tc := range []struct {
		name string
		fail bool
	}{
		{"success", false},
		{"source error", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var sourceCtx context.Context
			var sourceErr error
			if tc.fail {
				sourceErr = e.New(e.CodeUnavailable, "synthetic source failure")
			}
			src := func(ctx context.Context, emit func(string) error) error {
				sourceCtx = ctx
				if err := emit(refA); err != nil {
					return err
				}
				return sourceErr
			}
			_, refusal, err := discover(t.Context(), true, limits(), src)
			if refusal != nil || err != sourceErr {
				t.Fatalf("refusal=%+v err=%v; want source error %v", refusal, err, sourceErr)
			}
			if sourceCtx == nil || !errors.Is(sourceCtx.Err(), context.Canceled) || t.Context().Err() != nil {
				t.Fatalf("source context not released or caller canceled: %v", sourceCtx)
			}
		})
	}
}
