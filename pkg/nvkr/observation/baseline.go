// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package observation

import "github.com/dsx-ai-factory/nvkr/pkg/nvkr/lifecycle"

// Baseline is lifecycle's opaque authenticated selection, never a caller-built
// description. Only lifecycle can populate its private state.
type Baseline = lifecycle.ObservationBaseline

func NewBaselineFromLifecycle(receipt *lifecycle.AuthenticatedRelease) (*Baseline, error) {
	return receipt.ObservationBaseline()
}
