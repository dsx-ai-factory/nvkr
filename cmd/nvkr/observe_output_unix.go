// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package main

import (
	"context"
	"errors"
	"io"
	"os"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"golang.org/x/sys/unix"
)

// Both supported kernels report a pipe writable when an atomic write fits.
// 512 is the POSIX minimum PIPE_BUF. The caller must lend the pipe exclusively:
// another concurrent writer could consume readiness before our write.
const observePipeChunk = 512

type observePipeOutput struct {
	ctx context.Context
	fd  int
}

func (w observePipeOutput) Write(p []byte) (int, error) {
	total := 0
	poll := []unix.PollFd{{Fd: int32(w.fd), Events: unix.POLLOUT}}
	for total < len(p) {
		if err := w.ctx.Err(); err != nil {
			return total, err
		}
		// Short polls also bound cancellation without a deadline or helper goroutine.
		ready, err := unix.Poll(poll, 20)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil {
			return total, err
		}
		if ready == 0 {
			continue
		}
		if poll[0].Revents&(unix.POLLERR|unix.POLLHUP|unix.POLLNVAL) != 0 {
			return total, io.ErrClosedPipe
		}
		if poll[0].Revents&unix.POLLOUT == 0 {
			continue
		}
		if err := w.ctx.Err(); err != nil {
			return total, err
		}
		n, err := unix.Write(w.fd, p[total:total+min(observePipeChunk, len(p)-total)])
		if n > 0 {
			total += n
		}
		if errors.Is(err, unix.EINTR) || errors.Is(err, unix.EAGAIN) {
			continue
		}
		if err != nil {
			return total, err
		}
		if n == 0 {
			return total, io.ErrShortWrite
		}
	}
	return total, nil
}

// observeOutputWriter owns a duplicate for the duration of an exclusive pipe
// loan. It never changes shared open-file status flags, even temporarily, so a
// hard kill cannot leave the caller's pipe non-blocking. RawConn avoids Fd's
// implicit conversion of runtime-managed descriptors to blocking mode.
// Non-file writers are in-memory test sinks and must not block.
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
	raw, err := file.SyscallConn()
	if err != nil {
		return nil, nil, err
	}
	var duplicate int
	var descriptorErr error
	if err := raw.Control(func(fd uintptr) {
		duplicate, descriptorErr = unix.FcntlInt(fd, unix.F_DUPFD_CLOEXEC, 3)
	}); err != nil {
		return nil, nil, err
	}
	if descriptorErr != nil {
		return nil, nil, descriptorErr
	}
	return observePipeOutput{ctx, duplicate}, func() error { return unix.Close(duplicate) }, nil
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
