// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package observation owns NVKR's cluster observation records (ADR-29).
//
// This slice imports an already-captured AICR snapshot from a bounded local
// file and projects only its workload image facts into NVKR-owned records. It
// performs no live cluster read, takes no kubeconfig, and uses no network.
// Imported facts are reporter-asserted: nothing here authenticates the
// snapshot, its target or its freshness.
package observation
