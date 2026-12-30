// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package validation

import (
	"strconv"

	"golang.org/x/sys/unix"
)

// ownDescriptor reopens a pipe through /proc as a new non-blocking open file
// description, so a write still blocked on it can be interrupted and joined
// without changing the caller's descriptor. Anything else, or a pipe that
// cannot be reopened, is duplicated.
func ownDescriptor(original int) (int, error) {
	var stat unix.Stat_t
	if unix.Fstat(original, &stat) == nil && stat.Mode&unix.S_IFMT == unix.S_IFIFO {
		fd, err := unix.Open("/proc/self/fd/"+strconv.Itoa(original), unix.O_WRONLY|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
		if err == nil {
			if fd > 2 {
				return fd, nil
			}
			defer func() { _ = unix.Close(fd) }()
			return unix.FcntlInt(uintptr(fd), unix.F_DUPFD_CLOEXEC, 3)
		}
	}
	return unix.FcntlInt(uintptr(original), unix.F_DUPFD_CLOEXEC, 3)
}
