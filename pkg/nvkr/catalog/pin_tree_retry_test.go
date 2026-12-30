// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package catalog

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestPinTreeGitEnvUsesDeterministicDiagnostics(t *testing.T) {
	t.Setenv("LC_ALL", "fr_FR.UTF-8")
	t.Setenv("LANG", "de_DE.UTF-8")
	var locales []string
	for _, entry := range pinTreeGitEnv() {
		if strings.HasPrefix(entry, "LC_ALL=") {
			locales = append(locales, entry)
		}
	}
	if len(locales) != 1 || locales[0] != "LC_ALL=C" {
		t.Fatalf("git locale = %v, want only LC_ALL=C", locales)
	}
}

func TestPinTreeFetchTransient(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want bool
	}{
		{e.Wrap(e.CodeTimeout, context.DeadlineExceeded, "pin-set git %s canceled", "fetch"), true},
		{e.New(e.CodeFetchFailed, "pin-set git fetch: fatal: unable to access 'https://github.com/o/r/': Could not resolve host: github.com: exit status 128"), true},
		{e.New(e.CodeFetchFailed, "pin-set git fetch: fatal: unable to access 'https://github.com/o/r/': Failed to connect to github.com port 443 after 133 ms: Couldn't connect to server: exit status 128"), true},
		{e.New(e.CodeFetchFailed, "pin-set git fetch: error: RPC failed; curl 56 Recv failure: Connection reset by peer\nfatal: early EOF: exit status 128"), true},
		{e.Wrap(e.CodeTimeout, context.DeadlineExceeded, "pin-set git %s canceled", "init"), false},
		{e.New(e.CodeFetchFailed, "pin-set git fetch: fatal: remote error: upload-pack: not our ref 0123: exit status 128"), false},
		{e.New(e.CodeFetchFailed, "pin-set git fetch: fatal: unable to access 'https://github.com/o/r/': The requested URL returned error: 404: exit status 128"), false},
		{e.New(e.CodeFetchFailed, "pin-set git fetch exceeded its output limit"), false},
		{e.New(e.CodeInvalidCatalog, "pin-set commit 0123 is not a commit object"), false},
		{errors.New("could not resolve host"), false},
	} {
		if got := pinTreeFetchTransient(tc.err); got != tc.want {
			t.Errorf("pinTreeFetchTransient(%v) = %v, want %v", tc.err, got, tc.want)
		}
	}
}

func TestOpenPinnedTreeWithRetry(t *testing.T) {
	expired := e.Wrap(e.CodeTimeout, context.DeadlineExceeded, "pin-set git %s canceled", "fetch")
	final := e.New(e.CodeInvalidCatalog, "pin-set commit 0123 is not a commit object")
	for _, tc := range []struct {
		name     string
		failures []error
		calls    int
		waits    []time.Duration
		wantErr  error
	}{
		{name: "first attempt succeeds", calls: 1},
		{name: "expired fetch then success", failures: []error{expired}, calls: 2, waits: []time.Duration{5 * time.Second}},
		{name: "three expired fetches", failures: []error{expired, expired, expired}, calls: 3, waits: []time.Duration{5 * time.Second, 20 * time.Second}, wantErr: expired},
		{name: "final failure", failures: []error{final}, calls: 1, wantErr: final},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			var waits []time.Duration
			tree, err := openPinnedTreeWithRetry(t.Context(), func(context.Context) (pinnedTree, error) {
				calls++
				if calls <= len(tc.failures) {
					return nil, tc.failures[calls-1]
				}
				return &gitPinnedTree{}, nil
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
				if err != nil || tree == nil {
					t.Fatalf("tree=%v err=%v", tree, err)
				}
				return
			}
			if !errors.Is(err, tc.wantErr) || tree != nil {
				t.Fatalf("tree=%v err=%v, want %v", tree, err, tc.wantErr)
			}
		})
	}
}

func TestOpenPinnedTreeWithRetryStopsWhenCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	calls := 0
	_, err := openPinnedTreeWithRetry(ctx, func(context.Context) (pinnedTree, error) {
		calls++
		cancel()
		return nil, e.Wrap(e.CodeTimeout, context.Canceled, "pin-set git %s canceled", "fetch")
	}, func(context.Context, time.Duration) error {
		t.Fatal("waited after cancellation")
		return nil
	})
	if calls != 1 || err == nil {
		t.Fatalf("calls=%d err=%v", calls, err)
	}
	calls = 0
	_, err = openPinnedTreeWithRetry(t.Context(), func(context.Context) (pinnedTree, error) {
		calls++
		return nil, e.Wrap(e.CodeTimeout, context.DeadlineExceeded, "pin-set git %s canceled", "fetch")
	}, func(context.Context, time.Duration) error { return context.Canceled })
	var failure *e.Error
	if calls != 1 || !errors.As(err, &failure) || failure.Code != e.CodeTimeout || failure.Msg != "pin-set git fetch retry canceled" {
		t.Fatalf("calls=%d err=%v", calls, err)
	}
}
