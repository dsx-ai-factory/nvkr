// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build linux

package heldfile

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestHeldLeaseHelper(t *testing.T) {
	if os.Getenv("NVKR_HELDFILE_LEASE_HELPER") != "1" {
		return
	}
	mode := os.Getenv("NVKR_HELDFILE_LEASE_MODE")
	target := os.Getenv("NVKR_HELDFILE_LEASE_TARGET")
	ready := os.Getenv("NVKR_HELDFILE_LEASE_READY")
	release := os.Getenv("NVKR_HELDFILE_LEASE_RELEASE")

	switch mode {
	case "trunc-rdonly":
		fd, err := unix.Open(target, unix.O_RDONLY|unix.O_TRUNC|unix.O_CLOEXEC, 0)
		if err != nil {
			t.Fatalf("open O_RDONLY|O_TRUNC: %v", err)
		}
		_ = unix.Close(fd)

	case "wronly-nonblock":
		fd, err := unix.Open(target, unix.O_WRONLY|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
		if err == nil {
			_ = unix.Close(fd)
			t.Fatal("O_WRONLY|O_NONBLOCK unexpectedly succeeded while lease held")
		}
		if !errors.Is(err, unix.EAGAIN) {
			t.Fatalf("O_WRONLY|O_NONBLOCK err=%v, want EAGAIN", err)
		}

	case "truncate-path":
		if err := os.WriteFile(ready, []byte("ready"), 0o600); err != nil {
			t.Fatal(err)
		}
		// Blocks for lease-break-time while breaking the lease to F_UNLCK.
		_ = unix.Truncate(target, 0)

	case "hold-wronly":
		fd, err := unix.Open(target, unix.O_WRONLY|unix.O_CLOEXEC, 0)
		if err != nil {
			t.Fatalf("open O_WRONLY: %v", err)
		}
		defer unix.Close(fd)
		if err := os.WriteFile(ready, []byte("ready"), 0o600); err != nil {
			t.Fatal(err)
		}
		_ = waitForPath(release, 10*time.Second)

	case "hold-mmap":
		fd, err := unix.Open(target, unix.O_RDWR|unix.O_CLOEXEC, 0)
		if err != nil {
			t.Fatalf("open O_RDWR: %v", err)
		}
		mapping, err := unix.Mmap(fd, 0, 4096, unix.PROT_READ|unix.PROT_WRITE, unix.MAP_SHARED)
		// Close the writable fd while retaining the shared writable mapping.
		_ = unix.Close(fd)
		if err != nil {
			t.Fatalf("mmap MAP_SHARED PROT_WRITE: %v", err)
		}
		defer func() { _ = unix.Munmap(mapping) }()
		if err := os.WriteFile(ready, []byte("ready"), 0o600); err != nil {
			t.Fatal(err)
		}
		_ = waitForPath(release, 10*time.Second)

	case "child-check-ofd":
		// ExtraFiles[0] is executable (fd 3); ExtraFiles[1] is leased input (fd 4).
		lease, err := unix.FcntlInt(4, unix.F_GETLEASE, 0)
		if err != nil {
			t.Fatalf("F_GETLEASE on child fd 4: %v", err)
		}
		if lease != unix.F_UNLCK {
			t.Fatalf("child fd 4 F_GETLEASE=%d, want F_UNLCK (%d)", lease, unix.F_UNLCK)
		}
		raw, err := os.ReadFile(os.Args[len(os.Args)-1])
		if err != nil {
			t.Fatalf("read child input: %v", err)
		}
		_, _ = os.Stdout.Write(raw)

	case "child-break-lease":
		fd, err := unix.Open(target, unix.O_WRONLY|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
		if err == nil {
			_ = unix.Close(fd)
		}

	default:
		t.Fatalf("unknown lease helper mode %q", mode)
	}
}

func runLeaseHelper(ctx context.Context, t *testing.T, mode, target string) {
	t.Helper()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestHeldLeaseHelper$")
	cmd.Env = append(os.Environ(),
		"NVKR_HELDFILE_LEASE_HELPER=1",
		"NVKR_HELDFILE_LEASE_MODE="+mode,
		"NVKR_HELDFILE_LEASE_TARGET="+target,
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("lease helper %s failed: %v\n%s", mode, err, out)
	}
}

func startLeaseHelper(t *testing.T, mode, target, ready, release string) (*exec.Cmd, func()) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestHeldLeaseHelper$")
	cmd.Env = append(os.Environ(),
		"NVKR_HELDFILE_LEASE_HELPER=1",
		"NVKR_HELDFILE_LEASE_MODE="+mode,
		"NVKR_HELDFILE_LEASE_TARGET="+target,
		"NVKR_HELDFILE_LEASE_READY="+ready,
		"NVKR_HELDFILE_LEASE_RELEASE="+release,
	)
	if err := cmd.Start(); err != nil {
		t.Fatalf("start lease helper %s: %v", mode, err)
	}
	cleanup := func() {
		if release != "" {
			_ = os.WriteFile(release, []byte("go"), 0o600)
		}
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
	}
	return cmd, cleanup
}

func assertLeaseActive(t *testing.T, f *File) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.file == nil {
		t.Fatal("leased file unexpectedly closed")
	}
	lease, err := unix.FcntlInt(f.file.Fd(), unix.F_GETLEASE, 0)
	if err != nil || lease != unix.F_RDLCK {
		t.Fatalf("lease state=%d err=%v, want F_RDLCK (%d)", lease, err, unix.F_RDLCK)
	}
}

func assertRequiredLeaseFS(t *testing.T, dir string) {
	t.Helper()
	var st unix.Statfs_t
	if err := unix.Statfs(dir, &st); err != nil {
		t.Fatalf("statfs %s: %v", dir, err)
	}
	got := uint32(st.Type)
	want := strings.TrimSpace(os.Getenv("NVKR_REQUIRE_LEASE_FS"))
	if want == "" {
		if !isAdmittedLeaseFS(got) {
			t.Skipf("temp dir %s uses unadmitted filesystem 0x%x; set NVKR_REQUIRE_LEASE_FS to require a specific filesystem", dir, got)
		}
		return
	}
	var expected uint32
	switch want {
	case "ext4":
		expected = uint32(unix.EXT4_SUPER_MAGIC)
	case "xfs":
		expected = uint32(unix.XFS_SUPER_MAGIC)
	case "tmpfs":
		expected = uint32(unix.TMPFS_MAGIC)
	default:
		t.Fatalf("unknown NVKR_REQUIRE_LEASE_FS=%q", want)
	}
	if got != expected {
		t.Fatalf("temp dir %s statfs=0x%x, want %s (0x%x)", dir, got, want, expected)
	}
}

func TestLeaseNoWriterAndCloseReleasesLease(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	dir := t.TempDir()
	assertRequiredLeaseFS(t, dir)

	payload := bytes.Repeat([]byte("0123456789abcdef"), 1024)
	path := filepath.Join(dir, "clean.bin")
	if err := os.WriteFile(path, payload, 0o600); err != nil {
		t.Fatal(err)
	}

	held, err := leaseContext(ctx, path, Options{
		Label:          "clean",
		MaxBytes:       int64(len(payload)),
		ExpectedDigest: sha256Digest(payload),
	})
	if err != nil {
		t.Fatalf("LeaseContext: %v", err)
	}
	if held.Kind() != HoldKindLease || held.OSFile() != nil {
		t.Fatalf("kind=%q OSFile=%v", held.Kind(), held.OSFile())
	}
	got, err := held.ReadAllContext(ctx, int64(len(payload)))
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("ReadAllContext err=%v", err)
	}
	if err := held.AssertUnchangedContext(ctx); err != nil {
		t.Fatalf("AssertUnchangedContext: %v", err)
	}
	// Stall guard: lease remains F_RDLCK before Close.
	assertLeaseActive(t, held)

	if err := held.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := held.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	// Non-blocking write-open must now succeed because the lease was released.
	fd, err := unix.Open(path, unix.O_WRONLY|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatalf("O_WRONLY|O_NONBLOCK after Close failed (lease leaked): %v", err)
	}
	_ = unix.Close(fd)
}

func TestLeaseDetectsTruncatingReadOnlyOpenBeforeRead(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	dir := t.TempDir()
	assertRequiredLeaseFS(t, dir)

	payload := bytes.Repeat([]byte("truncate-before-read"), 256)
	path := filepath.Join(dir, "trunc.bin")
	if err := os.WriteFile(path, payload, 0o600); err != nil {
		t.Fatal(err)
	}

	held, err := leaseContext(ctx, path, Options{Label: "trunc-before", MaxBytes: int64(len(payload))})
	if err != nil {
		t.Fatalf("LeaseContext: %v", err)
	}
	defer held.Close()

	// Same-UID helper truncates without breaking F_RDLCK (O_RDONLY|O_TRUNC).
	runLeaseHelper(ctx, t, "trunc-rdonly", path)

	buf := make([]byte, 64)
	if n, err := held.ReadAt(buf, 0); !errors.Is(err, ErrVerifyFailed) || n != 0 {
		t.Fatalf("ReadAt after O_RDONLY|O_TRUNC: n=%d err=%v, want 0, ErrVerifyFailed", n, err)
	}
	if n, err := held.ReadAt(buf, held.Size()); !errors.Is(err, ErrVerifyFailed) || errors.Is(err, io.EOF) || n != 0 {
		t.Fatalf("ReadAt at EOF after O_RDONLY|O_TRUNC: n=%d err=%v, want 0, ErrVerifyFailed (not EOF)", n, err)
	}
	if n, err := held.ReadAt(nil, 0); !errors.Is(err, ErrVerifyFailed) || n != 0 {
		t.Fatalf("zero-len ReadAt after O_RDONLY|O_TRUNC: n=%d err=%v, want 0, ErrVerifyFailed", n, err)
	}
	if raw, err := held.ReadAllContext(ctx, int64(len(payload))); !errors.Is(err, ErrVerifyFailed) || len(raw) != 0 {
		t.Fatalf("ReadAllContext after O_RDONLY|O_TRUNC: len=%d err=%v, want 0, ErrVerifyFailed", len(raw), err)
	}
	var out bytes.Buffer
	if n, err := held.WriteToContext(ctx, &out); !errors.Is(err, ErrVerifyFailed) || n != 0 || out.Len() != 0 {
		t.Fatalf("WriteToContext after O_RDONLY|O_TRUNC: n=%d out=%d err=%v", n, out.Len(), err)
	}
	if err := held.AssertUnchangedContext(ctx); !errors.Is(err, ErrVerifyFailed) {
		t.Fatalf("AssertUnchangedContext after O_RDONLY|O_TRUNC: err=%v, want ErrVerifyFailed", err)
	}
}

type triggerAfterBytesWriter struct {
	threshold int64
	written   int64
	triggered bool
	onTrigger func()
	buf       bytes.Buffer
}

func (w *triggerAfterBytesWriter) Write(p []byte) (int, error) {
	n, err := w.buf.Write(p)
	w.written += int64(n)
	if !w.triggered && w.written >= w.threshold {
		w.triggered = true
		w.onTrigger()
	}
	return n, err
}

func TestLeaseDetectsTruncatingReadOnlyOpenMidRead(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	dir := t.TempDir()
	assertRequiredLeaseFS(t, dir)

	// > 2 MiB so WriteToContext must read multiple 1 MiB chunks.
	const totalSize = 2*leaseChunkBytes + 512*1024
	payload := bytes.Repeat([]byte{0x5a, 0xa5, 0x3c, 0xc3}, totalSize/4)
	path := filepath.Join(dir, "midread.bin")
	if err := os.WriteFile(path, payload, 0o600); err != nil {
		t.Fatal(err)
	}

	held, err := leaseContext(ctx, path, Options{Label: "midread", MaxBytes: totalSize})
	if err != nil {
		t.Fatalf("LeaseContext: %v", err)
	}
	defer held.Close()

	writer := &triggerAfterBytesWriter{
		threshold: leaseChunkBytes,
		onTrigger: func() {
			runLeaseHelper(ctx, t, "trunc-rdonly", path)
		},
	}
	written, err := held.WriteToContext(ctx, writer)
	if !errors.Is(err, ErrVerifyFailed) {
		t.Fatalf("WriteToContext after mid-read O_RDONLY|O_TRUNC: written=%d err=%v, want ErrVerifyFailed", written, err)
	}
	if written != leaseChunkBytes || writer.buf.Len() != leaseChunkBytes {
		t.Fatalf("WriteToContext wrote %d bytes (buf=%d), want exactly first verified chunk %d", written, writer.buf.Len(), leaseChunkBytes)
	}
	if !bytes.Equal(writer.buf.Bytes(), payload[:leaseChunkBytes]) {
		t.Fatal("first verified chunk bytes did not match original prefix")
	}
}

func TestLeaseDetectsNonBlockingWriteOpen(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	dir := t.TempDir()
	assertRequiredLeaseFS(t, dir)

	payload := bytes.Repeat([]byte("nonblock-write"), 128)
	path := filepath.Join(dir, "wronly.bin")
	if err := os.WriteFile(path, payload, 0o600); err != nil {
		t.Fatal(err)
	}

	held, err := leaseContext(ctx, path, Options{Label: "wronly", MaxBytes: int64(len(payload))})
	if err != nil {
		t.Fatalf("LeaseContext: %v", err)
	}
	defer held.Close()

	runLeaseHelper(ctx, t, "wronly-nonblock", path)

	buf := make([]byte, 32)
	if n, err := held.ReadAt(buf, 0); !errors.Is(err, ErrVerifyFailed) || n != 0 {
		t.Fatalf("ReadAt after O_WRONLY|O_NONBLOCK: n=%d err=%v", n, err)
	}
	var out bytes.Buffer
	if n, err := held.WriteToContext(ctx, &out); !errors.Is(err, ErrVerifyFailed) || n != 0 || out.Len() != 0 {
		t.Fatalf("WriteToContext after O_WRONLY|O_NONBLOCK: n=%d err=%v", n, err)
	}
	if err := held.AssertUnchangedContext(ctx); !errors.Is(err, ErrVerifyFailed) {
		t.Fatalf("AssertUnchangedContext after O_WRONLY|O_NONBLOCK: err=%v", err)
	}
}

func TestLeaseDetectsPathTruncateWithoutWaitingLeaseBreakTime(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	dir := t.TempDir()
	assertRequiredLeaseFS(t, dir)

	payload := bytes.Repeat([]byte("truncate-by-path"), 128)
	path := filepath.Join(dir, "path-trunc.bin")
	if err := os.WriteFile(path, payload, 0o600); err != nil {
		t.Fatal(err)
	}

	held, err := leaseContext(ctx, path, Options{Label: "path-trunc", MaxBytes: int64(len(payload))})
	if err != nil {
		t.Fatalf("LeaseContext: %v", err)
	}
	defer held.Close()

	ready := filepath.Join(dir, "ready")
	cmd, cleanup := startLeaseHelper(t, "truncate-path", path, ready, "")
	defer cleanup()

	if !waitForPath(ready, 5*time.Second) {
		t.Fatal("truncate helper did not become ready")
	}
	started := time.Now()

	// Wait briefly until the helper enters truncate(2) and the kernel downgrades the lease.
	broken := false
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		held.mu.Lock()
		lease, getErr := unix.FcntlInt(held.file.Fd(), unix.F_GETLEASE, 0)
		held.mu.Unlock()
		if getErr == nil && lease == unix.F_UNLCK {
			broken = true
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !broken {
		t.Fatal("truncate(2) did not downgrade lease to F_UNLCK")
	}

	// Bytes on disk remain unchanged while helper is blocked on lease-break-time.
	onDisk, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(onDisk, payload) {
		t.Fatalf("bytes changed while truncate(2) was blocked: len=%d err=%v", len(onDisk), err)
	}
	if err := held.AssertUnchangedContext(ctx); !errors.Is(err, ErrVerifyFailed) {
		t.Fatalf("AssertUnchangedContext while truncate blocked: err=%v, want ErrVerifyFailed", err)
	}

	// Kill the blocked helper immediately (must not wait 45s lease-break-time).
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Fatalf("truncate test waited %s (possible 45s lease-break stall)", elapsed)
	}
}

func TestLeaseRefusesExistingWriterAndSharedWritableMmapWithoutFallback(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	dir := t.TempDir()
	assertRequiredLeaseFS(t, dir)

	for _, mode := range []string{"hold-wronly", "hold-mmap"} {
		t.Run(mode, func(t *testing.T) {
			payload := bytes.Repeat([]byte("conflict"), 1024)
			path := filepath.Join(dir, mode+".bin")
			if err := os.WriteFile(path, payload, 0o600); err != nil {
				t.Fatal(err)
			}
			ready := filepath.Join(dir, mode+".ready")
			release := filepath.Join(dir, mode+".release")
			_, cleanup := startLeaseHelper(t, mode, path, ready, release)
			defer cleanup()

			if !waitForPath(ready, 5*time.Second) {
				t.Fatalf("helper %s did not become ready", mode)
			}

			// Direct lease acquisition must fail with ErrVerifyFailed (EAGAIN).
			if _, err := leaseContext(ctx, path, Options{Label: mode, MaxBytes: int64(len(payload))}); !errors.Is(err, ErrVerifyFailed) || errors.Is(err, ErrUnsupported) {
				t.Fatalf("LeaseContext during %s: err=%v, want ErrVerifyFailed (not ErrUnsupported)", mode, err)
			}

			// Budget selection MUST NOT fall back to memfd even when size <= FallbackMaxBytes.
			_, err := NewBudget(0).OpenContext(ctx, path, LeaseOptions{
				Options:          Options{Label: mode, MaxBytes: int64(len(payload))},
				FallbackMaxBytes: int64(len(payload)) * 2,
			})
			if !errors.Is(err, ErrVerifyFailed) || errors.Is(err, ErrUnsupported) {
				t.Fatalf("Budget.OpenContext during %s fell back or misclassified: err=%v", mode, err)
			}
		})
	}
}

func TestLeaseChmodZeroBeforeReopenFailsVerificationWithoutFallback(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root bypasses chmod 0000 via CAP_DAC_OVERRIDE; covered by non-root CI runner")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	dir := t.TempDir()
	assertRequiredLeaseFS(t, dir)

	payload := []byte("chmod-zero-reopen")
	path := filepath.Join(dir, "chmod0.bin")
	if err := os.WriteFile(path, payload, 0o600); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chmod(path, 0o600) }()

	source, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()

	if err := os.Chmod(path, 0o000); err != nil {
		t.Fatal(err)
	}

	if _, err := leaseOpenFileContext(ctx, source, Options{Label: "chmod0", MaxBytes: 1024}); !errors.Is(err, ErrVerifyFailed) || errors.Is(err, ErrUnsupported) {
		t.Fatalf("LeaseOpenFileContext after chmod 0000: err=%v, want ErrVerifyFailed (not ErrUnsupported)", err)
	}
	if _, err := NewBudget(0).OpenFileContext(ctx, source, LeaseOptions{
		Options:          Options{Label: "chmod0", MaxBytes: 1024},
		FallbackMaxBytes: 1024,
	}); !errors.Is(err, ErrVerifyFailed) || errors.Is(err, ErrUnsupported) {
		t.Fatalf("Budget.OpenFileContext after chmod 0000 fell back or misclassified: err=%v", err)
	}
}

func TestLeaseClassifySetLeaseErrno(t *testing.T) {
	cases := []struct {
		name      string
		errno     error
		wantClass error
	}{
		{"EINVAL", unix.EINVAL, ErrUnsupported},
		{"ENOSYS", unix.ENOSYS, ErrUnsupported},
		{"EOPNOTSUPP", unix.EOPNOTSUPP, ErrUnsupported},
		{"EACCES", unix.EACCES, ErrUnsupported},
		{"EAGAIN", unix.EAGAIN, ErrVerifyFailed},
		{"EWOULDBLOCK", unix.EWOULDBLOCK, ErrVerifyFailed},
		{"EIO", unix.EIO, ErrVerifyFailed},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := classifySetLeaseError(tc.errno, "subject", "/tmp/subject", 0x794c7630, 1000)
			if !errors.Is(err, tc.wantClass) {
				t.Fatalf("classifySetLeaseError(%s) = %v, want %v", tc.name, err, tc.wantClass)
			}
			if tc.wantClass == ErrUnsupported {
				for _, wantSubstr := range []string{"/tmp/subject", "0x794c7630", "1000"} {
					if !strings.Contains(err.Error(), wantSubstr) {
						t.Fatalf("ErrUnsupported message %q missing %q", err.Error(), wantSubstr)
					}
				}
			}
		})
	}
}

func TestLeaseUnsupportedFilesystemAndForeignOwnerFallbackAndRefusal(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	dir := t.TempDir()
	payload := bytes.Repeat([]byte("unsupported-fs"), 128)
	path := filepath.Join(dir, "subject.bin")
	if err := os.WriteFile(path, payload, 0o600); err != nil {
		t.Fatal(err)
	}

	t.Run("unadmitted filesystem magic", func(t *testing.T) {
		for _, tc := range []struct {
			name  string
			magic uint32
		}{
			{"overlay", uint32(unix.OVERLAYFS_SUPER_MAGIC)},
			{"btrfs", uint32(unix.BTRFS_SUPER_MAGIC)},
			{"nfs", 0x6969},
		} {
			t.Run(tc.name, func(t *testing.T) {
				orig := statfsFunc
				statfsFunc = func(fd int, buf *unix.Statfs_t) error {
					if err := orig(fd, buf); err != nil {
						return err
					}
					buf.Type = int64(tc.magic)
					return nil
				}
				t.Cleanup(func() { statfsFunc = orig })

				_, err := leaseContext(ctx, path, Options{Label: tc.name, MaxBytes: int64(len(payload))})
				if !errors.Is(err, ErrUnsupported) {
					t.Fatalf("leaseContext(%s) err=%v, want ErrUnsupported", tc.name, err)
				}
				if !strings.Contains(err.Error(), fmt.Sprintf("0x%x", tc.magic)) || !strings.Contains(err.Error(), path) {
					t.Fatalf("ErrUnsupported message missing diagnostics: %v", err)
				}

				// Fallback to memfd when size <= FallbackMaxBytes.
				fb, err := NewBudget(0).OpenContext(ctx, path, LeaseOptions{
					Options:          Options{Label: tc.name, MaxBytes: int64(len(payload))},
					FallbackMaxBytes: int64(len(payload)),
				})
				if err != nil {
					t.Fatalf("fallback within bound failed: %v", err)
				}
				defer fb.Close()
				if fb.Kind() != HoldKindMemfd || fb.OSFile() == nil {
					t.Fatalf("fallback kind=%q OSFile=%v, want memfd", fb.Kind(), fb.OSFile())
				}

				// Refusal above FallbackMaxBytes.
				_, err = NewBudget(0).OpenContext(ctx, path, LeaseOptions{
					Options:          Options{Label: tc.name, MaxBytes: int64(len(payload))},
					FallbackMaxBytes: int64(len(payload)) - 1,
				})
				if !errors.Is(err, ErrUnsupported) {
					t.Fatalf("above fallback bound err=%v, want ErrUnsupported", err)
				}
			})
		}
	})

	t.Run("foreign owner uid", func(t *testing.T) {
		orig := effectiveUIDFunc
		effectiveUIDFunc = func() int { return os.Geteuid() + 1 }
		t.Cleanup(func() { effectiveUIDFunc = orig })

		_, err := leaseContext(ctx, path, Options{Label: "foreign", MaxBytes: int64(len(payload))})
		if !errors.Is(err, ErrUnsupported) {
			t.Fatalf("foreign owner err=%v, want ErrUnsupported", err)
		}
		if !strings.Contains(err.Error(), path) {
			t.Fatalf("foreign owner message missing path: %v", err)
		}

		// Fallback when within FallbackMaxBytes.
		fb, err := NewBudget(0).OpenContext(ctx, path, LeaseOptions{
			Options:          Options{Label: "foreign", MaxBytes: int64(len(payload))},
			FallbackMaxBytes: int64(len(payload)),
		})
		if err != nil {
			t.Fatalf("foreign owner fallback failed: %v", err)
		}
		defer fb.Close()
		if fb.Kind() != HoldKindMemfd {
			t.Fatalf("foreign owner fallback kind=%q, want memfd", fb.Kind())
		}

		// Refusal when above FallbackMaxBytes.
		_, err = NewBudget(0).OpenContext(ctx, path, LeaseOptions{
			Options:          Options{Label: "foreign", MaxBytes: int64(len(payload))},
			FallbackMaxBytes: int64(len(payload)) - 1,
		})
		if !errors.Is(err, ErrUnsupported) {
			t.Fatalf("foreign owner above fallback bound err=%v, want ErrUnsupported", err)
		}
	})

	t.Run("F_SETLEASE returns EINVAL", func(t *testing.T) {
		orig := setLeaseFunc
		setLeaseFunc = func(uintptr, int) (int, error) { return 0, unix.EINVAL }
		t.Cleanup(func() { setLeaseFunc = orig })

		fb, err := NewBudget(0).OpenContext(ctx, path, LeaseOptions{
			Options:          Options{Label: "leases-disabled", MaxBytes: int64(len(payload))},
			FallbackMaxBytes: int64(len(payload)),
		})
		if err != nil {
			t.Fatalf("EINVAL fallback failed: %v", err)
		}
		defer fb.Close()
		if fb.Kind() != HoldKindMemfd {
			t.Fatalf("EINVAL fallback kind=%q, want memfd", fb.Kind())
		}
	})
}

func TestLeaseRunContextUsesSeparateOFDAndDetectsChildWriteOpen(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	dir := t.TempDir()
	assertRequiredLeaseFS(t, dir)

	executablePath, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(executablePath)
	if err != nil {
		t.Fatal(err)
	}
	executable, err := OpenContext(ctx, executablePath, Options{
		Label:      "lease-run-helper",
		Executable: true,
		MaxBytes:   info.Size() + 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer executable.Close()

	payload := []byte("leased-child-input-payload")
	path := filepath.Join(dir, "input.bin")
	if err := os.WriteFile(path, payload, 0o600); err != nil {
		t.Fatal(err)
	}
	leased, err := leaseContext(ctx, path, Options{
		Label:          "child-input",
		MaxBytes:       int64(len(payload)),
		ExpectedDigest: sha256Digest(payload),
	})
	if err != nil {
		t.Fatalf("LeaseContext: %v", err)
	}
	defer leased.Close()

	inputPath, err := ChildPath(1)
	if err != nil {
		t.Fatal(err)
	}

	// Subcase 1: child's inherited fd 4 has F_GETLEASE == F_UNLCK (separate OFD),
	// reads exact bytes, and owner's lease remains F_RDLCK after RunContext.
	var stdout bytes.Buffer
	env := append(os.Environ(),
		"NVKR_HELDFILE_LEASE_HELPER=1",
		"NVKR_HELDFILE_LEASE_MODE=child-check-ofd",
	)
	if err := RunContext(ctx, executable, []string{"-test.run=^TestHeldLeaseHelper$", "--", inputPath},
		RunOptions{Stdout: &stdout, Env: env}, leased); err != nil {
		t.Fatalf("RunContext child-check-ofd failed: %v\nstdout=%s", err, stdout.String())
	}
	if !strings.Contains(stdout.String(), string(payload)) {
		t.Fatalf("child stdout %q missing payload %q", stdout.String(), payload)
	}
	assertLeaseActive(t, leased)
	if err := leased.AssertUnchangedContext(ctx); err != nil {
		t.Fatalf("AssertUnchangedContext after clean child: %v", err)
	}

	// Subcase 2: child write-opens the underlying path -> owner's post-run
	// AssertUnchangedContext MUST fail with ErrVerifyFailed.
	envBreak := append(os.Environ(),
		"NVKR_HELDFILE_LEASE_HELPER=1",
		"NVKR_HELDFILE_LEASE_MODE=child-break-lease",
		"NVKR_HELDFILE_LEASE_TARGET="+path,
	)
	if err := RunContext(ctx, executable, []string{"-test.run=^TestHeldLeaseHelper$"},
		RunOptions{Env: envBreak}, leased); err != nil {
		t.Fatalf("RunContext child-break-lease failed: %v", err)
	}
	if err := leased.AssertUnchangedContext(ctx); !errors.Is(err, ErrVerifyFailed) {
		t.Fatalf("AssertUnchangedContext after child write-open: err=%v, want ErrVerifyFailed", err)
	}
}

func TestLeaseBtrfsLoopback(t *testing.T) {
	dir := strings.TrimSpace(os.Getenv("NVKR_TEST_LEASE_BTRFS_DIR"))
	if dir == "" {
		t.Skip("set NVKR_TEST_LEASE_BTRFS_DIR to a btrfs mount to exercise real btrfs loopback")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	var st unix.Statfs_t
	if err := unix.Statfs(dir, &st); err != nil {
		t.Fatalf("statfs %s: %v", dir, err)
	}
	if uint32(st.Type) != uint32(unix.BTRFS_SUPER_MAGIC) {
		t.Fatalf("%s statfs=0x%x, want btrfs (0x%x)", dir, uint32(st.Type), uint32(unix.BTRFS_SUPER_MAGIC))
	}

	payload := bytes.Repeat([]byte("btrfs-loopback-payload"), 64*1024)
	path := filepath.Join(dir, "btrfs-subject.bin")
	if err := os.WriteFile(path, payload, 0o600); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Remove(path) }()

	// 1. Default allowlist MUST refuse btrfs with ErrUnsupported.
	if _, err := leaseContext(ctx, path, Options{Label: "btrfs", MaxBytes: int64(len(payload))}); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("btrfs must be refused by launch allowlist, got err=%v", err)
	}

	// 2. Verify real kernel btrfs lease behavior (for deferred allowlist admission).
	orig := admittedLeaseFSFunc
	admittedLeaseFSFunc = func(fsType uint32) bool {
		return orig(fsType) || fsType == uint32(unix.BTRFS_SUPER_MAGIC)
	}
	t.Cleanup(func() { admittedLeaseFSFunc = orig })

	held, err := leaseContext(ctx, path, Options{Label: "btrfs-probe", MaxBytes: int64(len(payload)), ExpectedDigest: sha256Digest(payload)})
	if err != nil {
		t.Fatalf("btrfs LeaseContext with probe allowlist: %v", err)
	}
	assertLeaseActive(t, held)
	runLeaseHelper(ctx, t, "trunc-rdonly", path)
	if err := held.AssertUnchangedContext(ctx); !errors.Is(err, ErrVerifyFailed) {
		t.Fatalf("btrfs O_RDONLY|O_TRUNC not detected: err=%v", err)
	}
	_ = held.Close()

	// Also verify shared writable mmap refusal on real btrfs.
	if err := os.WriteFile(path, payload, 0o600); err != nil {
		t.Fatal(err)
	}
	ready := filepath.Join(dir, "btrfs-mmap.ready")
	release := filepath.Join(dir, "btrfs-mmap.release")
	_, cleanup := startLeaseHelper(t, "hold-mmap", path, ready, release)
	defer cleanup()
	if !waitForPath(ready, 5*time.Second) {
		t.Fatal("btrfs mmap helper did not become ready")
	}
	if _, err := leaseContext(ctx, path, Options{Label: "btrfs-mmap", MaxBytes: int64(len(payload))}); !errors.Is(err, ErrVerifyFailed) {
		t.Fatalf("btrfs shared writable mmap was not refused with ErrVerifyFailed: %v", err)
	}
}

func TestLeaseOverlayRefused(t *testing.T) {
	dir := strings.TrimSpace(os.Getenv("NVKR_TEST_LEASE_OVERLAY_DIR"))
	if dir == "" {
		t.Skip("set NVKR_TEST_LEASE_OVERLAY_DIR to an overlayfs directory to exercise real overlay refusal")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	var st unix.Statfs_t
	if err := unix.Statfs(dir, &st); err != nil {
		t.Fatalf("statfs %s: %v", dir, err)
	}
	if uint32(st.Type) != uint32(unix.OVERLAYFS_SUPER_MAGIC) {
		t.Fatalf("%s statfs=0x%x, want overlay (0x%x)", dir, uint32(st.Type), uint32(unix.OVERLAYFS_SUPER_MAGIC))
	}

	payload := []byte("real-overlay-payload")
	path := filepath.Join(dir, "overlay-subject.bin")
	if err := os.WriteFile(path, payload, 0o600); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Remove(path) }()

	if _, err := leaseContext(ctx, path, Options{Label: "overlay", MaxBytes: int64(len(payload))}); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("real overlay LeaseContext err=%v, want ErrUnsupported", err)
	}
	fb, err := NewBudget(0).OpenContext(ctx, path, LeaseOptions{
		Options:          Options{Label: "overlay", MaxBytes: int64(len(payload))},
		FallbackMaxBytes: int64(len(payload)),
	})
	if err != nil {
		t.Fatalf("real overlay fallback failed: %v", err)
	}
	defer fb.Close()
	if fb.Kind() != HoldKindMemfd {
		t.Fatalf("real overlay fallback kind=%q, want memfd", fb.Kind())
	}
	if _, err := NewBudget(0).OpenContext(ctx, path, LeaseOptions{
		Options:          Options{Label: "overlay", MaxBytes: int64(len(payload))},
		FallbackMaxBytes: int64(len(payload)) - 1,
	}); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("real overlay above fallback bound err=%v, want ErrUnsupported", err)
	}
}

func TestLeaseForeignOwner(t *testing.T) {
	path := strings.TrimSpace(os.Getenv("NVKR_TEST_LEASE_FOREIGN_FILE"))
	if path == "" {
		t.Skip("set NVKR_TEST_LEASE_FOREIGN_FILE to a readable file owned by another UID")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || st.Uid == uint32(os.Geteuid()) {
		t.Fatalf("%s must be owned by a different UID than euid %d", path, os.Geteuid())
	}

	if _, err := leaseContext(ctx, path, Options{Label: "foreign", MaxBytes: info.Size()}); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("real foreign-owner LeaseContext err=%v, want ErrUnsupported", err)
	}
	fb, err := NewBudget(0).OpenContext(ctx, path, LeaseOptions{
		Options:          Options{Label: "foreign", MaxBytes: info.Size()},
		FallbackMaxBytes: info.Size(),
	})
	if err != nil {
		t.Fatalf("real foreign-owner fallback failed: %v", err)
	}
	defer fb.Close()
	if fb.Kind() != HoldKindMemfd {
		t.Fatalf("real foreign-owner fallback kind=%q, want memfd", fb.Kind())
	}
	if _, err := NewBudget(0).OpenContext(ctx, path, LeaseOptions{
		Options:          Options{Label: "foreign", MaxBytes: info.Size()},
		FallbackMaxBytes: info.Size() - 1,
	}); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("real foreign-owner above fallback bound err=%v, want ErrUnsupported", err)
	}
}

func TestLeaseAssertUnchangedContextDetectsSameSizeRewriteEvenIfLeaseReportsHeld(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	dir := t.TempDir()
	assertRequiredLeaseFS(t, dir)

	original := bytes.Repeat([]byte("A"), 4096)
	tampered := bytes.Repeat([]byte("B"), 4096)
	path := filepath.Join(dir, "same-size-rewrite.bin")
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}

	held, err := leaseContext(ctx, path, Options{
		Label:          "rehash-backstop",
		MaxBytes:       int64(len(original)),
		ExpectedDigest: sha256Digest(original),
	})
	if err != nil {
		t.Fatalf("leaseContext: %v", err)
	}
	defer held.Close()

	// Override getLeaseFunc to continue reporting F_RDLCK even after the real
	// kernel lease is released and the file is rewritten in place with the same
	// length. AssertUnchangedContext must still fail via its full re-hash.
	origGetLease := getLeaseFunc
	getLeaseFunc = func(uintptr) (int, error) { return unix.F_RDLCK, nil }
	t.Cleanup(func() { getLeaseFunc = origGetLease })

	held.mu.Lock()
	_, unlockErr := unix.FcntlInt(held.file.Fd(), unix.F_SETLEASE, unix.F_UNLCK)
	held.mu.Unlock()
	if unlockErr != nil {
		t.Fatalf("F_SETLEASE F_UNLCK: %v", unlockErr)
	}

	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		t.Fatalf("open for in-place rewrite: %v", err)
	}
	if _, err := f.WriteAt(tampered, 0); err != nil {
		_ = f.Close()
		t.Fatalf("in-place same-size rewrite: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("close rewritten file: %v", err)
	}

	if err := held.AssertUnchangedContext(ctx); !errors.Is(err, ErrVerifyFailed) {
		t.Fatalf("AssertUnchangedContext after same-size rewrite with F_RDLCK: err=%v, want ErrVerifyFailed", err)
	}
}

func TestBudgetFallbackBindsMemfdCopyToStatedSize(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	dir := t.TempDir()
	path := filepath.Join(dir, "fallback-growing.bin")
	if err := os.WriteFile(path, bytes.Repeat([]byte("a"), 64), 0o600); err != nil {
		t.Fatal(err)
	}

	// Force the ErrUnsupported -> FallbackMaxBytes memfd path regardless of host FS.
	origAdmitted := admittedLeaseFSFunc
	admittedLeaseFSFunc = func(uint32) bool { return false }
	t.Cleanup(func() { admittedLeaseFSFunc = origAdmitted })

	origBefore := beforeBudgetCopy
	t.Cleanup(func() { beforeBudgetCopy = origBefore })
	beforeBudgetCopy = func() {
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
		if err != nil {
			t.Errorf("append during fallback copy test: %v", err)
			return
		}
		_, _ = f.Write(bytes.Repeat([]byte("z"), 4096))
		_ = f.Close()
	}

	_, err := NewBudget(0).OpenContext(ctx, path, LeaseOptions{
		Options:          Options{Label: "fallback-growing", MaxBytes: 1 << 20},
		FallbackMaxBytes: 64,
	})
	if !errors.Is(err, ErrVerifyFailed) {
		t.Fatalf("growing file on fallback path: err=%v, want ErrVerifyFailed", err)
	}
}
