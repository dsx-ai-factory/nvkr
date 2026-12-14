// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build nvkrbootmock

package definition

// localBootMockBuild marks the test-only binary that simulates a local disk
// producer so selective boot can run under the local publication profile
// without KVM. Release and maintained builds never set the nvkrbootmock tag.
const localBootMockBuild = true
