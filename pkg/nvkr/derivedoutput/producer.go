// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package derivedoutput

import "github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/inventoryidentity"

// ProducerInput names one exact package requirement in the pure identity model.
type ProducerInput = inventoryidentity.ProducerInput

// ProducerBinding retains the shared logical model used by identity and evidence.
type ProducerBinding = inventoryidentity.ProducerBinding
