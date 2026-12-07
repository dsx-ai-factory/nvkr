// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package heldfile owns the narrow OS boundary for qualified subprocess inputs.
// It provides three hold kinds:
//   - sealed anonymous memory capabilities (Linux memfd with F_SEAL_*), which
//     prevent mutation and serve executables, control documents, and blobs
//     within the per-owner memory budget;
//   - hardened Linux read leases on NVKR-owned local files (ext4, xfs, tmpfs),
//     which detect tampering before returning any changed byte via per-chunk
//     F_GETLEASE and fstat size checks, pass a separate read-only OFD to child
//     processes, and require a full post-subprocess re-hash under a same-UID
//     non-ptrace threat model;
//   - Darwin private unlinked filesystem snapshots, which copy bytes into a
//     0700 directory (visible to the same UID until unlink, 2x transient disk)
//     and grant no authority.
//
// Executable capabilities are Linux-only (memfd) because Darwin's /dev/fd is
// noexec and leases cannot carry F_SEAL_EXEC; unsupported execution fails closed.
package heldfile

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
)

var (
	ErrUnsupported  = errors.New("anonymous held files are unsupported on this platform")
	ErrVerifyFailed = errors.New("held file verification failed")
)

var beforeBudgetCopy func()

// HoldKind identifies how a held File stores and protects its bytes.
type HoldKind string

const (
	// HoldKindMemfd is a sealed anonymous memory file (Linux memfd).
	HoldKindMemfd HoldKind = "memfd"
	// HoldKindLease is a hardened Linux read lease on an NVKR-owned local file.
	HoldKindLease HoldKind = "lease"
	// HoldKindSnapshot is a private unlinked filesystem snapshot (Darwin).
	HoldKindSnapshot HoldKind = "snapshot"
)

// DefaultMemfdBudget is the per-owner sealed-memfd budget (256 MiB) before
// switching larger blobs to a hardened read lease.
const DefaultMemfdBudget int64 = 256 << 20

const leaseChunkBytes = 1 << 20

// Options fixes the admission policy for one held file. ExpectedDigest is an
// external authority pin; when non-empty it must be exact lowercase SHA-256.
type Options struct {
	Label          string
	Executable     bool
	MaxBytes       int64
	ExpectedDigest string
}

// LeaseOptions configures budget-based selection between a sealed memfd and a
// hardened read lease. FallbackMaxBytes is the maximum file size that may fall
// back to a sealed memfd when leasing is unsupported (filesystem, ownership, or
// kernel configuration). Tampering signals never fall back.
type LeaseOptions struct {
	Options
	FallbackMaxBytes int64
}

// Descriptor is a held regular file that may be inherited by a child.
// Only File and Output from this package implement it.
type Descriptor interface {
	OSFile() *os.File
	heldDescriptor()
	commandIdentity() (uint64, *sync.Mutex)
	openForChild() (*os.File, func(), error)
	rewindAfterChild()
}

// File is a held regular-file capability backed by a sealed memfd, a hardened
// Linux read lease, or a Darwin private unlinked snapshot.
type File struct {
	mu         sync.Mutex
	runMu      sync.Mutex
	id         uint64
	file       *os.File
	size       int64
	digest     string
	label      string
	executable bool
	kind       HoldKind
	leased     bool
}

// Budget tracks the remaining per-owner sealed-memfd byte budget for selecting
// between sealed memfd holds and hardened read leases.
type Budget struct {
	mu        sync.Mutex
	remaining int64
}

// NewBudget returns a per-owner memfd budget initialized to maxBytes (clamped
// to zero if negative). Pass DefaultMemfdBudget for the standard 256 MiB cap.
func NewBudget(maxBytes int64) *Budget {
	if maxBytes < 0 {
		maxBytes = 0
	}
	return &Budget{remaining: maxBytes}
}

func (b *Budget) remainingBytes() int64 {
	if b == nil {
		return 0
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.remaining
}

func (b *Budget) reserve(size int64) bool {
	if size < 0 {
		return false
	}
	if size == 0 {
		return true
	}
	if b == nil {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if size > b.remaining {
		return false
	}
	b.remaining -= size
	return true
}

func (b *Budget) refund(size int64) {
	if b == nil || size <= 0 {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.remaining += size
}

// leaseContext holds an NVKR-written regular file in place under a hardened
// Linux read lease (or a Darwin private unlinked snapshot with OSFile() == nil).
// Executable capabilities cannot be leased.
func leaseContext(ctx context.Context, path string, options Options) (*File, error) {
	if ctx == nil {
		return nil, errors.New("leased input requires a non-nil context")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := validateLeaseOptions(options, path); err != nil {
		return nil, err
	}
	source, err := platformOpenSource(path)
	if err != nil {
		return nil, fmt.Errorf("open leased input %q: %w (%w)", path, err, ErrVerifyFailed)
	}
	defer source.Close()
	return leaseOpenFile(ctx, source, path, options)
}

// leaseOpenFileContext holds the caller's already-opened read-only regular file
// under a hardened Linux read lease (or a Darwin private unlinked snapshot with
// OSFile() == nil). It does not close source.
func leaseOpenFileContext(ctx context.Context, source *os.File, options Options) (*File, error) {
	if ctx == nil {
		return nil, errors.New("leased input requires a non-nil context")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if source == nil {
		return nil, fmt.Errorf("leased input file is nil: %w", ErrVerifyFailed)
	}
	displayPath := source.Name()
	if err := validateLeaseOptions(options, displayPath); err != nil {
		return nil, err
	}
	return leaseOpenFile(ctx, source, displayPath, options)
}

// OpenContext selects between a sealed memfd (within the owner's remaining
// budget), a hardened read lease, and a bounded memfd fallback when leasing is
// unsupported. Tampering signals (ErrVerifyFailed) never fall back.
func (b *Budget) OpenContext(ctx context.Context, path string, options LeaseOptions) (*File, error) {
	if ctx == nil {
		return nil, errors.New("held input requires a non-nil context")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := validateBudgetLeaseOptions(options, path); err != nil {
		return nil, err
	}
	source, err := platformOpenSource(path)
	if err != nil {
		return nil, fmt.Errorf("open held input %q: %w (%w)", path, err, ErrVerifyFailed)
	}
	defer source.Close()
	return b.openOpenedFile(ctx, source, path, options)
}

// OpenFileContext selects a hold for an already-opened read-only regular file
// using the same budget and fallback rules as Budget.OpenContext. It does not
// close source.
func (b *Budget) OpenFileContext(ctx context.Context, source *os.File, options LeaseOptions) (*File, error) {
	if ctx == nil {
		return nil, errors.New("held input requires a non-nil context")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if source == nil {
		return nil, fmt.Errorf("held input file is nil: %w", ErrVerifyFailed)
	}
	displayPath := source.Name()
	if err := validateBudgetLeaseOptions(options, displayPath); err != nil {
		return nil, err
	}
	if err := requireReadOnlyDescriptor(source, cleanLabel(options.Label), displayPath); err != nil {
		return nil, err
	}
	return b.openOpenedFile(ctx, source, displayPath, options)
}

func validateLeaseOptions(options Options, displayPath string) error {
	label := cleanLabel(options.Label)
	if options.Executable {
		return fmt.Errorf("leased %s (%s) cannot carry executable authority: %w", label, displayPath, ErrVerifyFailed)
	}
	if options.MaxBytes <= 0 {
		return fmt.Errorf("leased %s (%s) has no positive size bound: %w", label, displayPath, ErrVerifyFailed)
	}
	if options.ExpectedDigest != "" && !canonical.IsDigest(options.ExpectedDigest) {
		return fmt.Errorf("leased %s (%s) expected digest is not exact lowercase SHA-256: %w", label, displayPath, ErrVerifyFailed)
	}
	return nil
}

func validateBudgetLeaseOptions(options LeaseOptions, displayPath string) error {
	if err := validateLeaseOptions(options.Options, displayPath); err != nil {
		return err
	}
	if options.FallbackMaxBytes < 0 {
		return fmt.Errorf("held %s (%s) has negative fallback bound %d: %w", cleanLabel(options.Label), displayPath, options.FallbackMaxBytes, ErrVerifyFailed)
	}
	return nil
}

func (b *Budget) openOpenedFile(ctx context.Context, source *os.File, displayPath string, options LeaseOptions) (*File, error) {
	label := cleanLabel(options.Label)
	info, err := source.Stat()
	if err != nil {
		return nil, fmt.Errorf("stat held %s (%s): %w (%w)", label, displayPath, err, ErrVerifyFailed)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("held %s (%s) is not a regular file: %w", label, displayPath, ErrVerifyFailed)
	}
	size := info.Size()
	if size < 0 || size > options.MaxBytes {
		return nil, fmt.Errorf("held %s (%s) size %d exceeds its %d-byte bound: %w", label, displayPath, size, options.MaxBytes, ErrVerifyFailed)
	}
	copyBounded := func() (*File, error) {
		if beforeBudgetCopy != nil {
			beforeBudgetCopy()
		}
		// Bind the memfd copy strictly to the stat'd size so a concurrent appender
		// cannot push bytes beyond the reserved budget or FallbackMaxBytes.
		copyOpts := options.Options
		copyOpts.MaxBytes = max(size, 1)
		readLimit := size
		if readLimit < math.MaxInt64 {
			readLimit++
		}
		held, copyErr := fromReader(ctx, io.NewSectionReader(source, 0, readLimit), copyOpts)
		if copyErr != nil {
			if ctx.Err() != nil {
				return nil, copyErr
			}
			return nil, fmt.Errorf("held %s (%s) changed during bounded memfd copy: %w (%w)", label, displayPath, copyErr, ErrVerifyFailed)
		}
		if held.Size() != size {
			got := held.Size()
			_ = held.Close()
			return nil, fmt.Errorf("held %s (%s) size changed during memfd copy (got %d, want %d): %w", label, displayPath, got, size, ErrVerifyFailed)
		}
		return held, nil
	}
	if b.reserve(size) {
		held, err := copyBounded()
		if err != nil {
			b.refund(size)
			return nil, err
		}
		return held, nil
	}
	held, err := leaseOpenFile(ctx, source, displayPath, options.Options)
	if err == nil {
		return held, nil
	}
	if !errors.Is(err, ErrUnsupported) {
		return nil, err
	}
	if size <= options.FallbackMaxBytes {
		return copyBounded()
	}
	return nil, fmt.Errorf("held %s (%s) size %d exceeds %d-byte fallback bound and lease is unavailable: %w",
		label, displayPath, size, options.FallbackMaxBytes, err)
}

// OpenContext snapshots one opened regular file, validates its bounds and optional
// external digest pin, and returns an anonymous immutable capability. Cancellation
// is observed throughout the snapshot copy.
func OpenContext(ctx context.Context, path string, options Options) (*File, error) {
	if ctx == nil {
		return nil, errors.New("held input requires a non-nil context")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// Reject unsupported executable authority before resolving or opening the
	// caller's path. Authority adapters can use RequireExecutableSupport directly
	// when they must fail before touching any other request input.
	if options.Executable {
		if err := RequireExecutableSupport(); err != nil {
			return nil, err
		}
	}
	if options.MaxBytes <= 0 {
		return nil, fmt.Errorf("held input %q has no positive size bound", path)
	}
	source, err := platformOpenSource(path)
	if err != nil {
		return nil, fmt.Errorf("open held input %q: %w", path, err)
	}
	defer source.Close()
	info, err := source.Stat()
	if err != nil {
		return nil, fmt.Errorf("stat held input %q: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("held input %q is not a regular file", path)
	}
	if options.Executable && info.Mode().Perm()&0o111 == 0 {
		return nil, fmt.Errorf("held executable %q has no execute bit", path)
	}
	if info.Size() < 0 || info.Size() > options.MaxBytes {
		return nil, fmt.Errorf("held input %q exceeds its %d-byte bound", path, options.MaxBytes)
	}
	return fromReader(ctx, source, options)
}

// FromBytesContext creates an immutable capability while observing cancellation
// during the defensive copy and seal.
func FromBytesContext(ctx context.Context, raw []byte, options Options) (*File, error) {
	if options.MaxBytes <= 0 || int64(len(raw)) > options.MaxBytes {
		return nil, fmt.Errorf("held %s exceeds its %d-byte bound", cleanLabel(options.Label), options.MaxBytes)
	}
	return fromReader(ctx, bytes.NewReader(raw), options)
}

// FromReaderContext snapshots the caller's already-opened capability while
// observing cancellation between chunks. It does not close source.
func FromReaderContext(ctx context.Context, source io.Reader, options Options) (*File, error) {
	if ctx == nil {
		return nil, errors.New("held input reader requires a non-nil context")
	}
	if source == nil {
		return nil, errors.New("held input reader is nil")
	}
	return fromReader(ctx, source, options)
}

// RequireExecutableSupport reports whether this platform can execute an exact
// anonymous held capability without publishing a mutable pathname. Linux is the
// only supported executable-authority platform; other platforms fail closed.
func RequireExecutableSupport() error {
	if !platformSupportsExecutable() {
		return ErrUnsupported
	}
	return nil
}

func fromReader(ctx context.Context, source io.Reader, options Options) (*File, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	label := cleanLabel(options.Label)
	if options.Executable {
		if err := RequireExecutableSupport(); err != nil {
			return nil, err
		}
	}
	if options.MaxBytes <= 0 {
		return nil, fmt.Errorf("held %s has no positive size bound", label)
	}
	if options.ExpectedDigest != "" && !canonical.IsDigest(options.ExpectedDigest) {
		return nil, fmt.Errorf("held %s expected digest is not exact lowercase SHA-256", label)
	}
	staging, err := newMutable(label)
	if err != nil {
		return nil, err
	}
	size, digest, err := copySparseHash(ctx, staging, source, options.MaxBytes)
	if err != nil {
		_ = staging.Close()
		return nil, fmt.Errorf("snapshot held %s: %w", label, err)
	}
	if options.ExpectedDigest != "" && digest != options.ExpectedDigest {
		_ = staging.Close()
		return nil, fmt.Errorf("held %s digest %s does not match pinned %s: %w", label, digest, options.ExpectedDigest, ErrVerifyFailed)
	}
	frozen, err := freezeMutable(ctx, staging, label, options.Executable, size)
	if err != nil {
		_ = staging.Close()
		return nil, err
	}
	return &File{id: nextID(), file: frozen, size: size, digest: digest,
		label: label, executable: options.Executable, kind: platformSnapshotKind()}, nil
}

func (f *File) heldDescriptor() {}
func (f *File) commandIdentity() (uint64, *sync.Mutex) {
	if f == nil {
		return 0, nil
	}
	return f.id, &f.runMu
}

func (f *File) openForChild() (*os.File, func(), error) {
	if f == nil {
		return nil, nil, errors.New("held command has a nil descriptor")
	}
	if f.leased {
		return openLeasedChildFD(f)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.file == nil {
		return nil, nil, errors.New("held command has a closed descriptor")
	}
	if _, err := f.file.Seek(0, io.SeekStart); err != nil {
		return nil, nil, fmt.Errorf("rewind held command descriptor: %w", err)
	}
	return f.file, nil, nil
}

func (f *File) rewindAfterChild() {
	if f == nil || f.leased {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.file != nil {
		_, _ = f.file.Seek(0, io.SeekStart)
	}
}

// Kind reports which hold mechanism backs this File.
func (f *File) Kind() HoldKind {
	if f == nil {
		return ""
	}
	return f.kind
}

// OSFile returns the read-only descriptor for inheritance. It returns nil for
// leased-mode holds so callers cannot bypass per-read lease checks. It does not
// transfer ownership; Close remains the caller's responsibility.
func (f *File) OSFile() *os.File {
	if f == nil || f.leased {
		return nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.file
}

func (f *File) Digest() string {
	if f == nil {
		return ""
	}
	return f.digest
}

func (f *File) Size() int64 {
	if f == nil {
		return 0
	}
	return f.size
}

// ReadAllContext returns the exact held bytes within an explicit memory bound,
// observing cancellation while waiting for and reading the capability. Large disk
// callers should use ReadAt or WriteToContext.
func (f *File) ReadAllContext(ctx context.Context, maxBytes int64) ([]byte, error) {
	if ctx == nil {
		return nil, errors.New("reading held file requires a non-nil context")
	}
	if f == nil || maxBytes < 0 || f.size > maxBytes {
		return nil, fmt.Errorf("held file exceeds the %d-byte read bound", maxBytes)
	}
	if err := lockMutexContext(ctx, &f.mu); err != nil {
		return nil, err
	}
	defer f.mu.Unlock()
	if f.file == nil {
		return nil, errors.New("held file is closed")
	}
	var destination bytes.Buffer
	if f.size <= int64(^uint(0)>>1) {
		destination.Grow(int(f.size))
	}
	if f.leased {
		if _, err := writeLeasedToContext(ctx, f.file, f.size, f.label, &destination); err != nil {
			return nil, err
		}
		return destination.Bytes(), nil
	}
	if _, err := copyContext(ctx, &destination, io.NewSectionReader(f.file, 0, f.size)); err != nil {
		return nil, err
	}
	return destination.Bytes(), nil
}

func (f *File) ReadAt(p []byte, offset int64) (int, error) {
	if f == nil {
		return 0, errors.New("nil held file")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.file == nil {
		return 0, errors.New("held file is closed")
	}
	if !f.leased {
		return f.file.ReadAt(p, offset)
	}
	return readAtLeased(f.file, f.size, f.label, p, offset)
}

// WriteToContext writes the exact held bytes and observes cancellation between
// bounded chunks.
func (f *File) WriteToContext(ctx context.Context, destination io.Writer) (int64, error) {
	if ctx == nil {
		return 0, errors.New("writing held file requires a non-nil context")
	}
	if f == nil || destination == nil {
		return 0, errors.New("held file and destination are required")
	}
	if err := lockMutexContext(ctx, &f.mu); err != nil {
		return 0, err
	}
	defer f.mu.Unlock()
	if f.file == nil {
		return 0, errors.New("held file is closed")
	}
	if f.leased {
		return writeLeasedToContext(ctx, f.file, f.size, f.label, destination)
	}
	return copyContext(ctx, destination, io.NewSectionReader(f.file, 0, f.size))
}

// AssertUnchangedContext re-hashes the held inode with bounded cancellation.
func (f *File) AssertUnchangedContext(ctx context.Context) error {
	if ctx == nil {
		return errors.New("verifying held file requires a non-nil context")
	}
	if f == nil {
		return errors.New("nil held file")
	}
	if err := lockMutexContext(ctx, &f.mu); err != nil {
		return err
	}
	defer f.mu.Unlock()
	if f.file == nil {
		return errors.New("held file is closed")
	}
	if f.leased {
		if err := verifyLeaseHeld(f.file, f.size, f.label); err != nil {
			return err
		}
		hash := sha256.New()
		n, err := writeLeasedToContext(ctx, f.file, f.size, f.label, hash)
		if err != nil {
			return err
		}
		if n != f.size || "sha256:"+hex.EncodeToString(hash.Sum(nil)) != f.digest {
			return fmt.Errorf("held %s changed: %w", f.label, ErrVerifyFailed)
		}
		return nil
	}
	info, err := f.file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() != f.size {
		return fmt.Errorf("held %s changed: %w", f.label, ErrVerifyFailed)
	}
	hash := sha256.New()
	if _, err := copyContext(ctx, hash, io.NewSectionReader(f.file, 0, info.Size())); err != nil {
		return err
	}
	if "sha256:"+hex.EncodeToString(hash.Sum(nil)) != f.digest {
		return fmt.Errorf("held %s changed: %w", f.label, ErrVerifyFailed)
	}
	return nil
}

func readAtLeased(file *os.File, size int64, label string, p []byte, offset int64) (int, error) {
	if offset < 0 {
		return 0, fmt.Errorf("held %s negative read offset %d: %w", label, offset, ErrVerifyFailed)
	}
	if offset >= size {
		if err := verifyLeaseHeld(file, size, label); err != nil {
			return 0, err
		}
		if len(p) == 0 {
			return 0, nil
		}
		return 0, io.EOF
	}
	if len(p) == 0 {
		if err := verifyLeaseHeld(file, size, label); err != nil {
			return 0, err
		}
		return 0, nil
	}
	wantTotal := int64(len(p))
	hitEOF := false
	if remaining := size - offset; wantTotal > remaining {
		wantTotal = remaining
		hitEOF = true
	}
	chunk := make([]byte, min(int64(leaseChunkBytes), wantTotal))
	var done int64
	for done < wantTotal {
		want := min(int64(len(chunk)), wantTotal-done)
		n, readErr := file.ReadAt(chunk[:want], offset+done)
		if err := verifyLeaseHeld(file, size, label); err != nil {
			return 0, err
		}
		if readErr != nil || int64(n) != want {
			return 0, fmt.Errorf("held %s short or failed leased read at offset %d (got %d/%d): %w",
				label, offset+done, n, want, ErrVerifyFailed)
		}
		copy(p[done:done+want], chunk[:want])
		done += want
	}
	if hitEOF {
		return int(done), io.EOF
	}
	return int(done), nil
}

func writeLeasedToContext(ctx context.Context, file *os.File, size int64, label string, destination io.Writer) (int64, error) {
	buf := make([]byte, min(int64(leaseChunkBytes), size))
	var written int64
	for offset := int64(0); offset < size; {
		if err := ctx.Err(); err != nil {
			return written, err
		}
		want := min(int64(len(buf)), size-offset)
		n, readErr := file.ReadAt(buf[:want], offset)
		if err := verifyLeaseHeld(file, size, label); err != nil {
			return written, err
		}
		if readErr != nil || int64(n) != want {
			return written, fmt.Errorf("held %s short or failed leased read at offset %d (got %d/%d): %w",
				label, offset, n, want, ErrVerifyFailed)
		}
		if err := ctx.Err(); err != nil {
			return written, err
		}
		w, writeErr := destination.Write(buf[:n])
		written += int64(w)
		if writeErr != nil {
			return written, writeErr
		}
		if w != n {
			return written, io.ErrShortWrite
		}
		offset += int64(n)
	}
	return written, nil
}

func (f *File) Close() error {
	if f == nil {
		return nil
	}
	f.runMu.Lock()
	defer f.runMu.Unlock()
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.file == nil {
		return nil
	}
	err := f.file.Close()
	f.file = nil
	return err
}

// Output is an anonymous mutable child output. SealContext must be called after the child
// exits; it checks the bound and transfers ownership to an immutable File.
type Output struct {
	mu       sync.Mutex
	runMu    sync.Mutex
	id       uint64
	file     *os.File
	label    string
	maxBytes int64
}

func NewOutput(label string, maxBytes int64) (*Output, error) {
	if maxBytes <= 0 {
		return nil, errors.New("held output requires a positive size bound")
	}
	f, err := newMutable(cleanLabel(label))
	if err != nil {
		return nil, err
	}
	return &Output{id: nextID(), file: f, label: cleanLabel(label), maxBytes: maxBytes}, nil
}

func (o *Output) heldDescriptor() {}
func (o *Output) commandIdentity() (uint64, *sync.Mutex) {
	if o == nil {
		return 0, nil
	}
	return o.id, &o.runMu
}

func (o *Output) openForChild() (*os.File, func(), error) {
	if o == nil {
		return nil, nil, errors.New("held command has a nil descriptor")
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.file == nil {
		return nil, nil, errors.New("held command has a closed descriptor")
	}
	if _, err := o.file.Seek(0, io.SeekStart); err != nil {
		return nil, nil, fmt.Errorf("rewind held command descriptor: %w", err)
	}
	return o.file, nil, nil
}

func (o *Output) rewindAfterChild() {
	if o == nil {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.file != nil {
		_, _ = o.file.Seek(0, io.SeekStart)
	}
}

func (o *Output) OSFile() *os.File {
	if o == nil {
		return nil
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.file
}

// SealContext freezes and hashes a held output while observing cancellation.
func (o *Output) SealContext(ctx context.Context) (*File, error) {
	if ctx == nil {
		return nil, errors.New("sealing held output requires a non-nil context")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if o == nil {
		return nil, errors.New("nil held output")
	}
	if err := lockMutexContext(ctx, &o.runMu); err != nil {
		return nil, err
	}
	defer o.runMu.Unlock()
	if err := lockMutexContext(ctx, &o.mu); err != nil {
		return nil, err
	}
	defer o.mu.Unlock()
	if o.file == nil {
		return nil, errors.New("held output is already sealed or closed")
	}
	info, err := o.file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() < 0 || info.Size() > o.maxBytes {
		return nil, fmt.Errorf("held output %s is not a bounded regular file", o.label)
	}
	sealed, err := freezeMutable(ctx, o.file, o.label, false, info.Size())
	if err != nil {
		return nil, err
	}
	o.file = nil
	sealedInfo, err := sealed.Stat()
	if err != nil || !sealedInfo.Mode().IsRegular() || sealedInfo.Size() < 0 || sealedInfo.Size() > o.maxBytes {
		_ = sealed.Close()
		return nil, fmt.Errorf("sealed output %s is not a bounded regular file", o.label)
	}
	size := sealedInfo.Size()
	hash := sha256.New()
	if _, err := copyContext(ctx, hash, io.NewSectionReader(sealed, 0, size)); err != nil {
		_ = sealed.Close()
		return nil, fmt.Errorf("hash sealed output %s: %w", o.label, err)
	}
	return &File{id: nextID(), file: sealed, size: size,
		digest: "sha256:" + hex.EncodeToString(hash.Sum(nil)), label: o.label, kind: platformSnapshotKind()}, nil
}

func (o *Output) Close() error {
	if o == nil {
		return nil
	}
	o.runMu.Lock()
	defer o.runMu.Unlock()
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.file == nil {
		return nil
	}
	err := o.file.Close()
	o.file = nil
	return err
}

// ChildPath returns the path visible in the child for an ExtraFiles slice index.
// Index zero is child descriptor 3.
func ChildPath(extraFilesIndex int) (string, error) {
	if extraFilesIndex < 0 {
		return "", errors.New("negative inherited descriptor index")
	}
	return platformChildPath(3 + extraFilesIndex)
}

// commandContext constructs a held command after RunContext has locked and
// prepared every descriptor. Keeping this private prevents callers from
// bypassing loader environment sanitization or descriptor serialization.
func commandContext(ctx context.Context, args []string, stdin io.Reader, extra []*os.File) (*exec.Cmd, error) {
	if ctx == nil {
		return nil, errors.New("held command requires a non-nil context")
	}
	path, commandArgs, err := platformCommand(args)
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, path, commandArgs...)
	cmd.Stdin = stdin
	cmd.ExtraFiles = extra
	cmd.Env = SanitizedEnvironment(os.Environ())
	return cmd, nil
}

// RunOptions configures held descriptor execution without exposing an opportunity
// to replace the sanitized environment.
type RunOptions struct {
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
	Env    []string
	Dir    string
	// TerminationGrace bounds the interval between SIGTERM and SIGKILL after
	// context cancellation. Zero selects the package default.
	TerminationGrace time.Duration
}

const defaultTerminationGrace = 10 * time.Second

// RunContext serializes every shared input/output descriptor for the duration of
// execution, rewinds it before and after use, and strips loader-injection
// variables. Leased inputs receive a separate read-only OFD so the child never
// inherits the leased descriptor. The executable is serialized only through
// Start, after which the kernel has consumed its capability. This is the
// concurrency-safe execution entrypoint for reusable held capabilities.
func RunContext(ctx context.Context, executable *File, args []string, options RunOptions, inputs ...Descriptor) error {
	if ctx == nil {
		return errors.New("held command requires a non-nil context")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	terminationGrace := options.TerminationGrace
	if terminationGrace == 0 {
		terminationGrace = defaultTerminationGrace
	}
	if terminationGrace < 0 {
		return errors.New("held command termination grace cannot be negative")
	}
	if executable == nil || !executable.executable {
		return errors.New("held command requires an open executable capability")
	}
	descriptors := make([]Descriptor, 0, 1+len(inputs))
	descriptors = append(descriptors, executable)
	descriptors = append(descriptors, inputs...)
	type lockRef struct {
		id uint64
		mu *sync.Mutex
	}
	locks := make([]lockRef, 0, len(descriptors))
	seen := make(map[uint64]bool, len(descriptors))
	inputIDs := make(map[uint64]bool, len(inputs))
	for _, input := range inputs {
		if input != nil {
			id, _ := input.commandIdentity()
			inputIDs[id] = true
		}
	}
	for _, descriptor := range descriptors {
		if descriptor == nil {
			return errors.New("held command has a nil descriptor")
		}
		id, mu := descriptor.commandIdentity()
		if id == 0 || mu == nil || seen[id] {
			continue
		}
		seen[id] = true
		locks = append(locks, lockRef{id: id, mu: mu})
	}
	sort.Slice(locks, func(i, j int) bool { return locks[i].id < locks[j].id })
	for index, lock := range locks {
		if err := lockMutexContext(ctx, lock.mu); err != nil {
			for acquired := index - 1; acquired >= 0; acquired-- {
				locks[acquired].mu.Unlock()
			}
			return err
		}
	}
	locked := make(map[uint64]bool, len(locks))
	for _, lock := range locks {
		locked[lock.id] = true
	}
	defer func() {
		for i := len(locks) - 1; i >= 0; i-- {
			if locked[locks[i].id] {
				locks[i].mu.Unlock()
			}
		}
	}()
	extra := make([]*os.File, 0, len(descriptors))
	cleanups := make([]func(), 0, len(descriptors))
	closeChildFDs := func() {
		for _, cleanup := range cleanups {
			cleanup()
		}
		cleanups = nil
	}
	defer closeChildFDs()
	for _, descriptor := range descriptors {
		file, cleanup, err := descriptor.openForChild()
		if err != nil {
			return err
		}
		if cleanup != nil {
			cleanups = append(cleanups, cleanup)
		}
		extra = append(extra, file)
	}
	cmd, err := commandContext(ctx, args, options.Stdin, extra)
	if err != nil {
		return err
	}
	configureCommandCancellation(cmd, terminationGrace)
	cmd.Stdout = options.Stdout
	cmd.Stderr = options.Stderr
	cmd.Dir = options.Dir
	if options.Env != nil {
		cmd.Env = SanitizedEnvironment(options.Env)
	}
	if err := cmd.Start(); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		return err
	}
	// Release any parent-side temporary child OFDs now that the child inherited them.
	closeChildFDs()
	// The kernel consumed the executable capability during Start. Release that
	// lock while the child runs unless the same File is also an input; this keeps
	// concurrent DAG jobs from serializing for the duration of a long build.
	executableID, _ := executable.commandIdentity()
	if !inputIDs[executableID] {
		for _, lock := range locks {
			if lock.id == executableID && locked[lock.id] {
				lock.mu.Unlock()
				locked[lock.id] = false
				break
			}
		}
	}
	err = cmd.Wait()
	// A held command owns its entire private process group. Descendants must not
	// survive even when the direct child exits successfully after daemonizing.
	cleanupErr := killCommandGroup(cmd)
	for _, descriptor := range inputs {
		descriptor.rewindAfterChild()
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	if err != nil {
		return err
	}
	if cleanupErr != nil && !errors.Is(cleanupErr, os.ErrProcessDone) {
		return cleanupErr
	}
	return nil
}

// SanitizedEnvironment removes dynamic-loader injection controls. It cannot pin a
// platform dynamic loader or shared-library closure; authority callers must use a
// static executable where that stronger property is required.
func SanitizedEnvironment(base []string) []string {
	out := make([]string, 0, len(base))
	for _, entry := range base {
		name := entry
		if i := strings.IndexByte(entry, '='); i >= 0 {
			name = entry[:i]
		}
		upper := strings.ToUpper(name)
		if strings.HasPrefix(upper, "LD_") || strings.HasPrefix(upper, "DYLD_") ||
			upper == "GLIBC_TUNABLES" || upper == "LIBPATH" || upper == "SHLIB_PATH" {
			continue
		}
		out = append(out, entry)
	}
	return out
}

func cleanLabel(label string) string {
	label = strings.TrimSpace(label)
	if label == "" {
		return "input"
	}
	var b strings.Builder
	for _, r := range label {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') ||
			(r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
		if b.Len() >= 48 {
			break
		}
	}
	return b.String()
}

var heldID atomic.Uint64

func nextID() uint64 { return heldID.Add(1) }

const sparseCopyBlock = 1 << 20

// copySparseHash streams through bounded memory and represents all-zero blocks as
// holes while hashing the exact logical byte stream.
func copySparseHash(ctx context.Context, destination *os.File, source io.Reader, maxBytes int64) (int64, string, error) {
	buffer := make([]byte, sparseCopyBlock)
	hash := sha256.New()
	var total int64
	for {
		if err := ctx.Err(); err != nil {
			return 0, "", err
		}
		n, readErr := source.Read(buffer)
		if n > 0 {
			total += int64(n)
			if total > maxBytes {
				return 0, "", fmt.Errorf("input exceeds %d-byte bound", maxBytes)
			}
			chunk := buffer[:n]
			if _, err := hash.Write(chunk); err != nil {
				return 0, "", err
			}
			if allZero(chunk) {
				if _, err := destination.Seek(int64(n), io.SeekCurrent); err != nil {
					return 0, "", err
				}
			} else if _, err := destination.Write(chunk); err != nil {
				return 0, "", err
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return 0, "", readErr
		}
	}
	if err := destination.Truncate(total); err != nil {
		return 0, "", err
	}
	if _, err := destination.Seek(0, io.SeekStart); err != nil {
		return 0, "", err
	}
	return total, "sha256:" + hex.EncodeToString(hash.Sum(nil)), nil
}

func copyContext(ctx context.Context, destination io.Writer, source io.Reader) (int64, error) {
	if ctx == nil {
		return 0, errors.New("copy requires a non-nil context")
	}
	return io.CopyBuffer(destination, contextReader{ctx: ctx, source: source}, make([]byte, sparseCopyBlock))
}

// lockContended is a test-only observation seam: when set, it is called with
// each mutex a lockMutexContext attempt found held. It is always nil in production.
var lockContended atomic.Pointer[func(*sync.Mutex)]

func lockMutexContext(ctx context.Context, mutex *sync.Mutex) error {
	if ctx == nil {
		return errors.New("held operation requires a non-nil context")
	}
	if mutex == nil {
		return errors.New("held operation has no lock")
	}
	for {
		if mutex.TryLock() {
			return nil
		}
		if observe := lockContended.Load(); observe != nil {
			(*observe)(mutex)
		}
		timer := time.NewTimer(5 * time.Millisecond)
		select {
		case <-ctx.Done():
			if !timer.Stop() {
				<-timer.C
			}
			return ctx.Err()
		case <-timer.C:
		}
	}
}

type contextReader struct {
	ctx    context.Context
	source io.Reader
}

func (r contextReader) Read(buffer []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.source.Read(buffer)
}

func allZero(raw []byte) bool {
	for _, value := range raw {
		if value != 0 {
			return false
		}
	}
	return true
}
