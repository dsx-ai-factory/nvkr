// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build darwin

package heldfile

import (
	"context"
	"fmt"
	"io"
	"math"
	"os"
	"runtime"

	"golang.org/x/sys/unix"
)

func platformSnapshotKind() HoldKind { return HoldKindSnapshot }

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

func leaseOpenFile(ctx context.Context, source *os.File, displayPath string, options Options) (*File, error) {
	label := cleanLabel(options.Label)
	if err := validateLeaseOptions(options, displayPath); err != nil {
		return nil, err
	}
	if err := requireReadOnlyDescriptor(source, label, displayPath); err != nil {
		return nil, err
	}
	info, err := source.Stat()
	if err != nil {
		return nil, fmt.Errorf("stat leased %s (%s): %w", label, displayPath, ErrVerifyFailed)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("leased %s (%s) is not a regular file: %w", label, displayPath, ErrVerifyFailed)
	}
	if info.Size() <= 0 || info.Size() > options.MaxBytes {
		return nil, fmt.Errorf("leased %s (%s) size %d outside (0, %d]: %w", label, displayPath, info.Size(), options.MaxBytes, ErrVerifyFailed)
	}
	readLimit := options.MaxBytes
	if readLimit < math.MaxInt64 {
		readLimit++
	}
	held, err := fromReader(ctx, io.NewSectionReader(source, 0, readLimit), options)
	if err != nil {
		if ctx.Err() != nil {
			return nil, err
		}
		return nil, fmt.Errorf("snapshot leased %s (%s): %v: %w", label, displayPath, err, ErrVerifyFailed)
	}
	// Mark leased mode so OSFile() returns nil on Darwin too, while preserving
	// Kind() == HoldKindSnapshot (Darwin grants no authority).
	held.leased = true
	return held, nil
}

func verifyLeaseHeld(file *os.File, expectedSize int64) error {
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() != expectedSize {
		return fmt.Errorf("leased snapshot changed: %w", ErrVerifyFailed)
	}
	return nil
}

func openLeasedChildFD(*File) (*os.File, func(), error) {
	return nil, nil, ErrUnsupported
}
