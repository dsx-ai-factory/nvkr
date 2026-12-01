// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package validationplan

import "syscall"

// openNonblock keeps the open of a named pipe from waiting for a writer.
const openNonblock = syscall.O_NONBLOCK
