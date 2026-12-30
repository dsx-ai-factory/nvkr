// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package testutil

import "context"

// NilContext returns nil for tests that verify a caller must supply a context.
func NilContext() context.Context { return nil }
