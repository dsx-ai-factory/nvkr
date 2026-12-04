// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package validationplan

import "syscall"

// openNonblock keeps the open of a named pipe from waiting for a writer.
const openNonblock = syscall.O_NONBLOCK

// openDirectory makes an open fail at once for anything that is not a directory,
// so a pipe put in the place of a directory is refused and not waited on.
const openDirectory = syscall.O_DIRECTORY | syscall.O_NONBLOCK
