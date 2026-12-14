// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

const ReleaseVerificationResultSchemaVersion = "nvkr.dev/release-verification-result/v1"

// ReleaseVerificationResult describes a completed verification. Serialized
// descriptions cannot restore the live verification or exact-input receipts.
type ReleaseVerificationResult struct {
	SchemaVersion string                 `json:"schemaVersion"`
	Release       Release                `json:"release"`
	ExactInputs   *ExactInputDescription `json:"exactInputs,omitempty"`
}
