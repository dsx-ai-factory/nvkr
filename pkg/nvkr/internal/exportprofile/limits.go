// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package exportprofile holds the transport bounds shared by release-export
// signing, publication and verification. It grants no signing authority.
package exportprofile

// MaxBundleBytes bounds the complete Sigstore bundle, including its certificate
// and transparency-log material, at every release-export boundary.
const MaxBundleBytes = 8 << 20
