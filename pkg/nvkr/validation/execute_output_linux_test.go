// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build linux

package validation

import (
	"os"
	"testing"

	"golang.org/x/sys/unix"
)

// A blocking pipe, as an inherited standard error usually is, is reopened as
// this process's own non-blocking descriptor: once the suite returns, none of
// its output is still being written, and the caller's descriptor stays
// blocking.
func TestExecuteStopsWritingABlockingOutputPipe(t *testing.T) {
	var fds [2]int
	if err := unix.Pipe2(fds[:], unix.O_CLOEXEC); err != nil {
		t.Fatal(err)
	}
	reader, writer := os.NewFile(uintptr(fds[0]), "reader"), os.NewFile(uintptr(fds[1]), "writer")
	requireBlocking := func(when string) {
		t.Helper()
		flags, err := unix.FcntlInt(uintptr(fds[1]), unix.F_GETFL, 0)
		if err != nil || flags&unix.O_NONBLOCK != 0 {
			t.Fatalf("the caller's writer is not blocking %s: %v", when, err)
		}
	}
	// A pipe smaller than one forwarded write shows whether that write
	// continued after the suite returned.
	size, err := unix.FcntlInt(uintptr(fds[1]), unix.F_SETPIPE_SZ, 4096)
	if err != nil {
		t.Fatal(err)
	}
	requireBlocking("before the suite")
	// Checked while the writer is still open, before the helper closes it.
	n := requireSuiteStopsWriting(t, reader, writer, func() { requireBlocking("after the suite") })
	if n > size {
		t.Fatalf("%d bytes of suite output reached a %d-byte pipe after the suite returned", n, size)
	}
}

// fionread asks how many bytes a pipe holds unread; Linux names FIONREAD
// TIOCINQ.
const fionread = unix.TIOCINQ
