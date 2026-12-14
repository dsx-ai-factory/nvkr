// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package heldfile

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func sha256Digest(raw []byte) string {
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func skipIfUnadmittedLeaseFS(t *testing.T, err error) {
	t.Helper()
	if runtime.GOOS == "linux" && errors.Is(err, ErrUnsupported) && strings.TrimSpace(os.Getenv("NVKR_REQUIRE_LEASE_FS")) == "" {
		t.Skipf("temp dir does not support Linux read leases: %v", err)
	}
}

func TestLeaseCrossPlatformContractAndOSFileNil(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	dir := t.TempDir()
	payload := bytes.Repeat([]byte("nvkr-lease-payload-"), 128)
	wantDigest := sha256Digest(payload)
	path := filepath.Join(dir, "subject.bin")
	if err := os.WriteFile(path, payload, 0o600); err != nil {
		t.Fatal(err)
	}

	// Ordinary OpenContext preserves OSFile() on both Linux (memfd) and Darwin (snapshot).
	ordinary, err := OpenContext(ctx, path, Options{Label: "ordinary", MaxBytes: int64(len(payload)), ExpectedDigest: wantDigest})
	if err != nil {
		t.Fatal(err)
	}
	defer ordinary.Close()
	if ordinary.OSFile() == nil {
		t.Fatal("ordinary OpenContext must retain OSFile() on Linux and Darwin")
	}
	if runtime.GOOS == "linux" && ordinary.Kind() != HoldKindMemfd {
		t.Fatalf("ordinary Linux hold kind=%q, want %q", ordinary.Kind(), HoldKindMemfd)
	}
	if runtime.GOOS == "darwin" && ordinary.Kind() != HoldKindSnapshot {
		t.Fatalf("ordinary Darwin hold kind=%q, want %q", ordinary.Kind(), HoldKindSnapshot)
	}

	// Leased-mode holds always return nil from OSFile() on both Linux and Darwin.
	leased, err := NewBudget(0).OpenContext(ctx, path, LeaseOptions{
		Options: Options{Label: "leased", MaxBytes: int64(len(payload)), ExpectedDigest: wantDigest},
	})
	if err != nil {
		skipIfUnadmittedLeaseFS(t, err)
		t.Fatalf("Budget.OpenContext failed: %v", err)
	}
	defer leased.Close()
	if leased.OSFile() != nil {
		t.Fatal("leased hold must return nil from OSFile() on every platform")
	}
	if leased.Size() != int64(len(payload)) || leased.Digest() != wantDigest {
		t.Fatalf("leased size=%d digest=%s want size=%d digest=%s", leased.Size(), leased.Digest(), len(payload), wantDigest)
	}
	if runtime.GOOS == "linux" && leased.Kind() != HoldKindLease {
		t.Fatalf("Linux leased hold kind=%q, want %q", leased.Kind(), HoldKindLease)
	}
	if runtime.GOOS == "darwin" && leased.Kind() != HoldKindSnapshot {
		t.Fatalf("Darwin leased hold kind=%q, want %q", leased.Kind(), HoldKindSnapshot)
	}

	// ReadAllContext, WriteToContext, ReadAt, and AssertUnchangedContext all return exact bytes.
	gotAll, err := leased.ReadAllContext(ctx, int64(len(payload)))
	if err != nil || !bytes.Equal(gotAll, payload) {
		t.Fatalf("ReadAllContext err=%v len=%d", err, len(gotAll))
	}
	var out bytes.Buffer
	written, err := leased.WriteToContext(ctx, &out)
	if err != nil || written != int64(len(payload)) || !bytes.Equal(out.Bytes(), payload) {
		t.Fatalf("WriteToContext written=%d err=%v", written, err)
	}
	buf := make([]byte, 32)
	n, err := leased.ReadAt(buf, 17)
	if err != nil || n != 32 || !bytes.Equal(buf, payload[17:49]) {
		t.Fatalf("ReadAt mid n=%d err=%v", n, err)
	}
	tail := make([]byte, 32)
	n, err = leased.ReadAt(tail, int64(len(payload)-10))
	if !errors.Is(err, io.EOF) || n != 10 || !bytes.Equal(tail[:10], payload[len(payload)-10:]) {
		t.Fatalf("ReadAt tail n=%d err=%v", n, err)
	}
	if err := leased.AssertUnchangedContext(ctx); err != nil {
		t.Fatalf("AssertUnchangedContext failed: %v", err)
	}

	// OpenFileContext also returns OSFile() == nil and does not close caller's file.
	src, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	leasedOpen, err := NewBudget(0).OpenFileContext(ctx, src, LeaseOptions{
		Options: Options{Label: "leased-open", MaxBytes: int64(len(payload)), ExpectedDigest: wantDigest},
	})
	if err != nil {
		t.Fatalf("Budget.OpenFileContext failed: %v", err)
	}
	defer leasedOpen.Close()
	if leasedOpen.OSFile() != nil {
		t.Fatal("Budget.OpenFileContext must return nil from OSFile()")
	}
	if _, err := src.Stat(); err != nil {
		t.Fatalf("Budget.OpenFileContext closed caller file: %v", err)
	}
}

func TestLeaseRejectsInvalidInputsAndOptions(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	dir := t.TempDir()
	path := filepath.Join(dir, "data.bin")
	if err := os.WriteFile(path, []byte("hello"), 0o700); err != nil {
		t.Fatal(err)
	}
	linkPath := filepath.Join(dir, "link.bin")
	if err := os.Symlink(path, linkPath); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name string
		run  func() error
	}{
		{
			name: "executable option",
			run: func() error {
				_, err := NewBudget(DefaultMemfdBudget).OpenContext(ctx, path, LeaseOptions{
					Options:          Options{Label: "exec", Executable: true, MaxBytes: 1024},
					FallbackMaxBytes: 1024,
				})
				return err
			},
		},
		{
			name: "non-O_RDONLY O_RDWR",
			run: func() error {
				f, err := os.OpenFile(path, os.O_RDWR, 0)
				if err != nil {
					return err
				}
				defer f.Close()
				_, err = NewBudget(0).OpenFileContext(ctx, f, LeaseOptions{
					Options:          Options{Label: "rdwr", MaxBytes: 1024},
					FallbackMaxBytes: 1024,
				})
				return err
			},
		},
		{
			name: "non-O_RDONLY O_WRONLY",
			run: func() error {
				f, err := os.OpenFile(path, os.O_WRONLY, 0)
				if err != nil {
					return err
				}
				defer f.Close()
				_, err = NewBudget(0).OpenFileContext(ctx, f, LeaseOptions{
					Options:          Options{Label: "wronly", MaxBytes: 1024},
					FallbackMaxBytes: 1024,
				})
				return err
			},
		},
		{
			name: "exceeds MaxBytes",
			run: func() error {
				_, err := NewBudget(0).OpenContext(ctx, path, LeaseOptions{
					Options: Options{Label: "small-bound", MaxBytes: 4},
				})
				return err
			},
		},
		{
			name: "symlink rejected",
			run: func() error {
				_, err := NewBudget(0).OpenContext(ctx, linkPath, LeaseOptions{
					Options: Options{Label: "symlink", MaxBytes: 1024},
				})
				return err
			},
		},
		{
			name: "directory rejected",
			run: func() error {
				_, err := NewBudget(0).OpenContext(ctx, dir, LeaseOptions{
					Options: Options{Label: "dir", MaxBytes: 1024},
				})
				return err
			},
		},
		{
			name: "digest mismatch rejected without fallback",
			run: func() error {
				_, err := NewBudget(0).OpenContext(ctx, path, LeaseOptions{
					Options:          Options{Label: "bad-digest", MaxBytes: 1024, ExpectedDigest: sha256Digest([]byte("other"))},
					FallbackMaxBytes: 1024,
				})
				return err
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.run()
			if err == nil {
				t.Fatalf("%s unexpectedly succeeded", tc.name)
			}
			if !errors.Is(err, ErrVerifyFailed) {
				t.Fatalf("%s err=%v, want ErrVerifyFailed", tc.name, err)
			}
			if errors.Is(err, ErrUnsupported) {
				t.Fatalf("%s must not classify as ErrUnsupported: %v", tc.name, err)
			}
		})
	}
}

func TestBudgetSelectionAccounting(t *testing.T) {
	if DefaultMemfdBudget != 256<<20 {
		t.Fatalf("DefaultMemfdBudget=%d, want %d", DefaultMemfdBudget, 256<<20)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	dir := t.TempDir()
	writeFile := func(name string, size int) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, bytes.Repeat([]byte{'a'}, size), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}

	empty := writeFile("0-empty", 0)
	small1 := writeFile("1-small", 40)
	small2 := writeFile("2-small", 50)
	large := writeFile("3-large", 80)
	tiny := writeFile("4-tiny", 10)

	budget := NewBudget(100)

	// 0-byte file always stays non-leased (memfd/snapshot) and consumes 0 budget.
	h0, err := budget.OpenContext(ctx, empty, LeaseOptions{Options: Options{Label: "empty", MaxBytes: 1024}})
	if err != nil {
		t.Fatal(err)
	}
	defer h0.Close()
	if h0.OSFile() == nil || budget.remainingBytes() != 100 {
		t.Fatalf("empty file OSFile=%v remaining=%d", h0.OSFile(), budget.remainingBytes())
	}

	// 40 <= 100 -> memfd/snapshot, remaining 60.
	h1, err := budget.OpenContext(ctx, small1, LeaseOptions{Options: Options{Label: "small1", MaxBytes: 1024}})
	if err != nil {
		t.Fatal(err)
	}
	defer h1.Close()
	if h1.OSFile() == nil || budget.remainingBytes() != 60 {
		t.Fatalf("small1 OSFile=%v remaining=%d", h1.OSFile(), budget.remainingBytes())
	}

	// 50 <= 60 -> memfd/snapshot, remaining 10.
	h2, err := budget.OpenContext(ctx, small2, LeaseOptions{Options: Options{Label: "small2", MaxBytes: 1024}})
	if err != nil {
		t.Fatal(err)
	}
	defer h2.Close()
	if h2.OSFile() == nil || budget.remainingBytes() != 10 {
		t.Fatalf("small2 OSFile=%v remaining=%d", h2.OSFile(), budget.remainingBytes())
	}

	// 80 > 10 -> leased mode (OSFile() == nil), remaining stays 10.
	h3, err := budget.OpenContext(ctx, large, LeaseOptions{Options: Options{Label: "large", MaxBytes: 1024}})
	if err != nil {
		skipIfUnadmittedLeaseFS(t, err)
		t.Fatal(err)
	}
	defer h3.Close()
	if h3.OSFile() != nil || budget.remainingBytes() != 10 {
		t.Fatalf("large OSFile=%v remaining=%d", h3.OSFile(), budget.remainingBytes())
	}

	// 10 <= 10 -> memfd/snapshot, remaining 0.
	h4, err := budget.OpenContext(ctx, tiny, LeaseOptions{Options: Options{Label: "tiny", MaxBytes: 1024}})
	if err != nil {
		t.Fatal(err)
	}
	defer h4.Close()
	if h4.OSFile() == nil || budget.remainingBytes() != 0 {
		t.Fatalf("tiny OSFile=%v remaining=%d", h4.OSFile(), budget.remainingBytes())
	}

	// 0-byte file still succeeds as memfd/snapshot even when remaining == 0.
	h5, err := budget.OpenContext(ctx, empty, LeaseOptions{Options: Options{Label: "empty-at-zero", MaxBytes: 1024}})
	if err != nil {
		t.Fatal(err)
	}
	defer h5.Close()
	if h5.OSFile() == nil || budget.remainingBytes() != 0 {
		t.Fatalf("empty-at-zero OSFile=%v remaining=%d", h5.OSFile(), budget.remainingBytes())
	}
}

func TestBudgetBindsMemfdCopyToStatedSize(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	t.Run("growth stops at stat copy bound and refunds budget", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "growing.bin")
		if err := os.WriteFile(path, bytes.Repeat([]byte("a"), 64), 0o600); err != nil {
			t.Fatal(err)
		}

		orig := beforeBudgetCopy
		t.Cleanup(func() { beforeBudgetCopy = orig })
		beforeBudgetCopy = func() {
			f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
			if err != nil {
				t.Errorf("append during test: %v", err)
				return
			}
			_, _ = f.Write(bytes.Repeat([]byte("z"), 4096))
			_ = f.Close()
		}

		budget := NewBudget(100)
		_, err := budget.OpenContext(ctx, path, LeaseOptions{
			Options: Options{Label: "growing", MaxBytes: 1 << 20},
		})
		if !errors.Is(err, ErrVerifyFailed) {
			t.Fatalf("growing file under budget: err=%v, want ErrVerifyFailed", err)
		}
		// Must fail on the per-copy stat bound (64 bytes), not after copying into shmem.
		if !strings.Contains(err.Error(), "input size is at least 65 bytes, exceeds 64-byte bound") {
			t.Fatalf("expected copy-bound failure at 64 bytes, got: %v", err)
		}
		if budget.remainingBytes() != 100 {
			t.Fatalf("budget remaining=%d after failed copy, want 100 refunded", budget.remainingBytes())
		}
	})

	t.Run("shrink between stat and copy fails and refunds budget", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "shrinking.bin")
		if err := os.WriteFile(path, bytes.Repeat([]byte("a"), 64), 0o600); err != nil {
			t.Fatal(err)
		}

		orig := beforeBudgetCopy
		t.Cleanup(func() { beforeBudgetCopy = orig })
		beforeBudgetCopy = func() {
			_ = os.Truncate(path, 32)
		}

		budget := NewBudget(100)
		_, err := budget.OpenContext(ctx, path, LeaseOptions{
			Options: Options{Label: "shrinking", MaxBytes: 1 << 20},
		})
		if !errors.Is(err, ErrVerifyFailed) {
			t.Fatalf("shrinking file under budget: err=%v, want ErrVerifyFailed", err)
		}
		if budget.remainingBytes() != 100 {
			t.Fatalf("budget remaining=%d after failed shrink copy, want 100 refunded", budget.remainingBytes())
		}
	})

	t.Run("zero-byte file growing before copy fails closed", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "empty-grows.bin")
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}

		orig := beforeBudgetCopy
		t.Cleanup(func() { beforeBudgetCopy = orig })
		beforeBudgetCopy = func() {
			_ = os.WriteFile(path, []byte("x"), 0o600)
		}

		budget := NewBudget(0)
		_, err := budget.OpenContext(ctx, path, LeaseOptions{
			Options: Options{Label: "empty-grows", MaxBytes: 1024},
		})
		if !errors.Is(err, ErrVerifyFailed) {
			t.Fatalf("zero-byte growing file: err=%v, want ErrVerifyFailed", err)
		}
	})
}
