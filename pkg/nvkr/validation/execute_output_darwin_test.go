// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package validation

// fionread asks how many bytes a pipe holds unread: FIONREAD from
// <sys/filio.h>, which golang.org/x/sys/unix does not define for darwin.
const fionread = 0x4004667f
