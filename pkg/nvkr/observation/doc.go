// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package observation owns NVKR's cluster observation records (ADR-29).
//
// The package owns the bounded live Kubernetes read client and imports
// already-captured AICR snapshots from bounded local files. Both routes
// project only allowlisted workload image facts into NVKR-owned records.
// Imported facts are reporter-asserted: nothing here authenticates the
// imported snapshot, its target or its freshness.
package observation
