// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build nvkrbootmock

package delivery

// Only the existing test-only local publication binary may synthesize a boot
// binding for arbitrary bytes. Release builds require BuildImagerBundle.
const mockBootBinding = true
