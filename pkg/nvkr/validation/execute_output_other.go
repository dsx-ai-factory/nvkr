// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build !linux

package validation

import "golang.org/x/sys/unix"

// ownDescriptor duplicates the caller's descriptor. A write still blocked on a
// blocking descriptor cannot then be interrupted; the suite executor runs on
// Linux, where pipes are reopened instead.
func ownDescriptor(original int) (int, error) {
	return unix.FcntlInt(uintptr(original), unix.F_DUPFD_CLOEXEC, 3)
}
