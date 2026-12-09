// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package main

import (
	"context"
	"errors"
	"io"
	"os"
	"time"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"golang.org/x/sys/unix"
)

type observePipeOutput struct {
	ctx  context.Context
	file *os.File
}

func (w observePipeOutput) Write(p []byte) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := w.file.Write(p)
	if cause := w.ctx.Err(); cause != nil {
		return n, cause
	}
	return n, err
}

// observeOutputWriter follows internal/citestshard/output_unix.go. It borrows
// file output exclusively until cleanup. A private,
// pollable pipe descriptor lets cancellation interrupt Write without closing
// the caller's descriptor or leaving a forwarding goroutine behind. Non-file
// writers are in-memory test sinks and must not block.
func observeOutputWriter(ctx context.Context, writer io.Writer) (io.Writer, func() error, error) {
	file, ok := writer.(*os.File)
	if !ok {
		return writer, func() error { return nil }, nil
	}
	info, err := file.Stat()
	if err != nil {
		return nil, nil, err
	}
	if info.Mode()&os.ModeNamedPipe == 0 {
		return writer, func() error { return nil }, nil
	}
	// Fd changes a runtime-managed pipe to blocking mode. Inspect and duplicate
	// through RawConn instead so cleanup can restore the caller's original mode.
	raw, err := file.SyscallConn()
	if err != nil {
		return nil, nil, err
	}
	var flags, duplicate int
	var descriptorErr error
	if err := raw.Control(func(fd uintptr) {
		flags, descriptorErr = unix.FcntlInt(fd, unix.F_GETFL, 0)
		if descriptorErr == nil {
			duplicate, descriptorErr = unix.FcntlInt(fd, unix.F_DUPFD_CLOEXEC, 3)
		}
	}); err != nil {
		return nil, nil, err
	}
	if descriptorErr != nil {
		return nil, nil, descriptorErr
	}
	if err := unix.SetNonblock(duplicate, true); err != nil {
		_ = unix.Close(duplicate)
		return nil, nil, err
	}
	owned := os.NewFile(uintptr(duplicate), "nvkr-observe-output")
	release := func() error {
		// Duplicated descriptors share status flags; restore the borrowed state.
		_, restoreErr := unix.FcntlInt(uintptr(duplicate), unix.F_SETFL, flags)
		return errors.Join(restoreErr, owned.Close())
	}
	if err := owned.SetWriteDeadline(time.Time{}); err != nil {
		return nil, nil, errors.Join(err, release())
	}
	joined := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		_ = owned.SetWriteDeadline(time.Now())
		close(joined)
	})
	return observePipeOutput{ctx, owned}, func() error {
		if !stop() {
			<-joined
		}
		return release()
	}, nil
}

// writeObserveOutput bounds pipe backpressure without a forwarding goroutine.
// Regular files have bounded bytes and context checks around the OS write;
// as with the existing filesystem owners, a kernel filesystem stall is not
// interruptible by a Go context. Non-file writers must be bounded test sinks.
func writeObserveOutput(ctx context.Context, writer io.Writer, raw []byte) error {
	if err := ctx.Err(); err != nil {
		return e.New(e.CodeTimeout, "observe: output interrupted")
	}
	output, release, err := observeOutputWriter(ctx, writer)
	if err != nil {
		return e.New(e.CodeEngineCapability, "observe: bounded stdout is unavailable")
	}
	n, writeErr := output.Write(raw)
	closeErr := release()
	if ctx.Err() != nil {
		return e.New(e.CodeTimeout, "observe: output interrupted")
	}
	if writeErr != nil || n != len(raw) || closeErr != nil {
		return e.New(e.CodeUnavailable, "observe: writing diagnostic output failed")
	}
	return nil
}
