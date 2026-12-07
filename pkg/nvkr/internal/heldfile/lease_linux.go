// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build linux

package heldfile

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"runtime"

	"golang.org/x/sys/unix"
)

const (
	xfsSuperMagic     uint32 = 0x58465342
	btrfsSuperMagic   uint32 = 0x9123683e
	overlaySuperMagic uint32 = 0x794c7630
)

var (
	statfsFunc          = unix.Fstatfs
	setLeaseFunc        = func(fd uintptr, arg int) (int, error) { return unix.FcntlInt(fd, unix.F_SETLEASE, arg) }
	getLeaseFunc        = func(fd uintptr) (int, error) { return unix.FcntlInt(fd, unix.F_GETLEASE, 0) }
	effectiveUIDFunc    = os.Geteuid
	admittedLeaseFSFunc = isAdmittedLeaseFS
)

func platformSnapshotKind() HoldKind { return HoldKindMemfd }

func isAdmittedLeaseFS(fsType uint32) bool {
	return fsType == uint32(unix.EXT4_SUPER_MAGIC) ||
		fsType == xfsSuperMagic ||
		fsType == uint32(unix.TMPFS_MAGIC)
}

func requireReadOnlyDescriptor(source *os.File, label, displayPath string) error {
	flags, err := unix.FcntlInt(source.Fd(), unix.F_GETFL, 0)
	runtime.KeepAlive(source)
	if err != nil {
		return fmt.Errorf("inspect leased %s (%s) access mode: %w", label, displayPath, ErrVerifyFailed)
	}
	if flags&unix.O_ACCMODE != unix.O_RDONLY {
		return fmt.Errorf("leased %s (%s) must be opened read-only: %w", label, displayPath, ErrVerifyFailed)
	}
	return nil
}

// reopenPrivateReadOnly opens a fresh read-only open file description (OFD) for
// the same inode via /proc/self/fd/N. O_NOFOLLOW is deliberately omitted on the
// /proc/self/fd/N magic symlink (Linux returns ELOOP with O_NOFOLLOW); callers
// opening by pathname already enforce O_NOFOLLOW on the initial open.
func reopenPrivateReadOnly(source *os.File, label, displayPath string, nonBlock bool) (*os.File, error) {
	if err := requireReadOnlyDescriptor(source, label, displayPath); err != nil {
		return nil, err
	}
	var srcStat unix.Stat_t
	if err := unix.Fstat(int(source.Fd()), &srcStat); err != nil {
		runtime.KeepAlive(source)
		return nil, fmt.Errorf("stat leased %s (%s): %w", label, displayPath, ErrVerifyFailed)
	}
	flags := unix.O_RDONLY | unix.O_CLOEXEC
	if nonBlock {
		flags |= unix.O_NONBLOCK
	}
	fd, err := unix.Open(fmt.Sprintf("/proc/self/fd/%d", source.Fd()), flags, 0)
	runtime.KeepAlive(source)
	if err != nil {
		return nil, fmt.Errorf("reopen leased %s (%s) via /proc/self/fd: %v: %w", label, displayPath, err, ErrVerifyFailed)
	}
	privateFile := os.NewFile(uintptr(fd), displayPath)
	var reopenedStat unix.Stat_t
	if err := unix.Fstat(int(privateFile.Fd()), &reopenedStat); err != nil {
		runtime.KeepAlive(privateFile)
		_ = privateFile.Close()
		return nil, fmt.Errorf("stat reopened leased %s (%s): %w", label, displayPath, ErrVerifyFailed)
	}
	runtime.KeepAlive(privateFile)
	if reopenedStat.Dev != srcStat.Dev || reopenedStat.Ino != srcStat.Ino {
		_ = privateFile.Close()
		return nil, fmt.Errorf("reopened leased %s (%s) resolved to a different inode: %w", label, displayPath, ErrVerifyFailed)
	}
	return privateFile, nil
}

func classifySetLeaseError(err error, label, displayPath string, fsType uint32, ownerUID uint32) error {
	if errors.Is(err, unix.EINVAL) || errors.Is(err, unix.ENOSYS) || errors.Is(err, unix.EOPNOTSUPP) || errors.Is(err, unix.EACCES) {
		return fmt.Errorf("lease %s (%s): filesystem 0x%x owner uid %d: F_SETLEASE unsupported (%v); requires kernel lease support on an owned local file: %w",
			label, displayPath, fsType, ownerUID, err, ErrUnsupported)
	}
	if errors.Is(err, unix.EAGAIN) || errors.Is(err, unix.EWOULDBLOCK) {
		return fmt.Errorf("lease %s (%s): conflicting writer or shared writable mapping exists (%v): %w",
			label, displayPath, err, ErrVerifyFailed)
	}
	return fmt.Errorf("lease %s (%s): F_SETLEASE failed (%v): %w", label, displayPath, err, ErrVerifyFailed)
}

func leaseOpenFile(ctx context.Context, source *os.File, displayPath string, options Options) (*File, error) {
	label := cleanLabel(options.Label)
	if err := validateLeaseOptions(options, displayPath); err != nil {
		return nil, err
	}
	// Steps 2-3: check O_RDONLY on source and open a private read-only OFD.
	privateFile, err := reopenPrivateReadOnly(source, label, displayPath, true)
	if err != nil {
		return nil, err
	}
	keep := false
	defer func() {
		if !keep {
			_ = privateFile.Close()
		}
	}()

	// Step 4: check regular file, positive size within bound, and ownership.
	var st unix.Stat_t
	if err := unix.Fstat(int(privateFile.Fd()), &st); err != nil {
		runtime.KeepAlive(privateFile)
		return nil, fmt.Errorf("stat leased %s (%s): %w", label, displayPath, ErrVerifyFailed)
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG {
		return nil, fmt.Errorf("leased %s (%s) is not a regular file: %w", label, displayPath, ErrVerifyFailed)
	}
	if st.Size <= 0 || st.Size > options.MaxBytes {
		return nil, fmt.Errorf("leased %s (%s) size %d outside (0, %d]: %w", label, displayPath, st.Size, options.MaxBytes, ErrVerifyFailed)
	}

	// Step 5: inspect filesystem type (before ownership formatting so every
	// ErrUnsupported message includes path, statfs type, owner, and requirement).
	var fsStat unix.Statfs_t
	if err := statfsFunc(int(privateFile.Fd()), &fsStat); err != nil {
		runtime.KeepAlive(privateFile)
		return nil, fmt.Errorf("fstatfs leased %s (%s): %w", label, displayPath, ErrVerifyFailed)
	}
	runtime.KeepAlive(privateFile)
	fsType := uint32(fsStat.Type)

	euid := uint32(effectiveUIDFunc())
	if st.Uid != euid {
		return nil, fmt.Errorf("lease %s (%s): filesystem 0x%x owner uid %d does not match effective uid %d (requires file owned by effective uid %d): %w",
			label, displayPath, fsType, st.Uid, euid, euid, ErrUnsupported)
	}
	if !admittedLeaseFSFunc(fsType) {
		return nil, fmt.Errorf("lease %s (%s): filesystem 0x%x owner uid %d is not admitted (requires ext4 0x%x, xfs 0x%x, or tmpfs 0x%x): %w",
			label, displayPath, fsType, st.Uid, uint32(unix.EXT4_SUPER_MAGIC), xfsSuperMagic, uint32(unix.TMPFS_MAGIC), ErrUnsupported)
	}

	// Step 6: acquire F_RDLCK lease on the private OFD.
	if _, err := setLeaseFunc(privateFile.Fd(), unix.F_RDLCK); err != nil {
		runtime.KeepAlive(privateFile)
		return nil, classifySetLeaseError(err, label, displayPath, fsType, st.Uid)
	}
	runtime.KeepAlive(privateFile)

	// Step 7: hash the entire file under the lease with per-chunk verification.
	hash := sha256.New()
	hashed, err := writeLeasedToContext(ctx, privateFile, st.Size, label, hash)
	if err != nil {
		return nil, err
	}
	if hashed != st.Size {
		return nil, fmt.Errorf("leased %s (%s) hashed %d of %d bytes: %w", label, displayPath, hashed, st.Size, ErrVerifyFailed)
	}
	digest := "sha256:" + hex.EncodeToString(hash.Sum(nil))
	if options.ExpectedDigest != "" && digest != options.ExpectedDigest {
		return nil, fmt.Errorf("held %s digest %s does not match pinned %s: %w", label, digest, options.ExpectedDigest, ErrVerifyFailed)
	}

	keep = true
	return &File{
		id:     nextID(),
		file:   privateFile,
		size:   st.Size,
		digest: digest,
		label:  label,
		kind:   HoldKindLease,
		leased: true,
	}, nil
}

func verifyLeaseHeld(file *os.File, expectedSize int64) error {
	lease, err := getLeaseFunc(file.Fd())
	runtime.KeepAlive(file)
	if err != nil {
		return fmt.Errorf("inspect read lease: %v: %w", err, ErrVerifyFailed)
	}
	if lease != unix.F_RDLCK {
		return fmt.Errorf("read lease broken (state %d, want F_RDLCK): %w", lease, ErrVerifyFailed)
	}
	var st unix.Stat_t
	if err := unix.Fstat(int(file.Fd()), &st); err != nil {
		runtime.KeepAlive(file)
		return fmt.Errorf("stat leased file: %v: %w", err, ErrVerifyFailed)
	}
	runtime.KeepAlive(file)
	if st.Mode&unix.S_IFMT != unix.S_IFREG || st.Size != expectedSize {
		return fmt.Errorf("leased file size %d differs from held size %d: %w", st.Size, expectedSize, ErrVerifyFailed)
	}
	return nil
}

func openLeasedChildFD(f *File) (*os.File, func(), error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.file == nil {
		return nil, nil, errors.New("held command has a closed descriptor")
	}
	if err := verifyLeaseHeld(f.file, f.size); err != nil {
		return nil, nil, err
	}
	childFile, err := reopenPrivateReadOnly(f.file, f.label, f.file.Name(), false)
	if err != nil {
		return nil, nil, err
	}
	if err := verifyLeaseHeld(f.file, f.size); err != nil {
		_ = childFile.Close()
		return nil, nil, err
	}
	return childFile, func() { _ = childFile.Close() }, nil
}
